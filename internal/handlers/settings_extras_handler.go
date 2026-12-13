package handlers

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/services"
	"turcompany/internal/storage"
)

// SettingsExtrasHandler — доработки по замечаниям 13.12.2026:
//   - логотип организации файлом (просмотр, замена, удаление);
//   - соцсети и интересы в профиле пользователя.
type SettingsExtrasHandler struct {
	db    *sql.DB
	store storage.Storage
	org   services.OrganizationService
}

func NewSettingsExtrasHandler(db *sql.DB, store storage.Storage, org services.OrganizationService) *SettingsExtrasHandler {
	return &SettingsExtrasHandler{db: db, store: store, org: org}
}

// ─── Логотип организации ────────────────────────────────────────────────────

const orgLogoMaxBytes = 5 << 20

func imageExt(content []byte) (string, string) {
	switch {
	case bytes.HasPrefix(content, []byte{0xFF, 0xD8, 0xFF}):
		return ".jpg", "image/jpeg"
	case bytes.HasPrefix(content, []byte{0x89, 'P', 'N', 'G'}):
		return ".png", "image/png"
	case len(content) > 12 && string(content[:4]) == "RIFF" && string(content[8:12]) == "WEBP":
		return ".webp", "image/webp"
	}
	trimmed := bytes.TrimSpace(content)
	if bytes.HasPrefix(trimmed, []byte("<svg")) || bytes.HasPrefix(trimmed, []byte("<?xml")) {
		return ".svg", "image/svg+xml"
	}
	return "", ""
}

// GET /api/v1/organization/logo
func (h *SettingsExtrasHandler) OrgLogo(c *gin.Context) {
	org, err := h.org.Get()
	if err != nil {
		internalError(c, "Failed to load organization")
		return
	}
	if org.LogoKey == "" {
		notFound(c, "logo_not_found", "Логотип не загружен")
		return
	}
	r, _, err := h.store.Open(c.Request.Context(), org.LogoKey)
	if err != nil {
		notFound(c, "logo_not_found", "Логотип не найден")
		return
	}
	defer r.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(r, head)
	_, ct := imageExt(head[:n])
	if ct == "" {
		ct = "application/octet-stream"
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		internalError(c, "Failed to read logo")
		return
	}
	c.Header("Cache-Control", "private, max-age=300")
	// SVG может содержать скрипты — отдаём как вложение-картинку без выполнения.
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	c.DataFromReader(http.StatusOK, -1, ct, r, nil)
}

// POST /api/v1/organization/logo (multipart, поле file) — только админ.
func (h *SettingsExtrasHandler) UploadOrgLogo(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Логотип меняет только администратор")
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		badRequest(c, "Файл не передан")
		return
	}
	f, err := fh.Open()
	if err != nil {
		badRequest(c, "Не удалось прочитать файл")
		return
	}
	defer f.Close()
	content, err := io.ReadAll(io.LimitReader(f, orgLogoMaxBytes+1))
	if err != nil {
		badRequest(c, "Не удалось прочитать файл")
		return
	}
	if len(content) > orgLogoMaxBytes {
		badRequestWithCode(c, "logo_invalid", "Логотип — не больше 5 МБ")
		return
	}
	ext, _ := imageExt(content)
	if ext == "" {
		badRequestWithCode(c, "logo_invalid", "Логотип — JPG, PNG, WEBP или SVG")
		return
	}
	org, err := h.org.Get()
	if err != nil {
		internalError(c, "Failed to load organization")
		return
	}
	key := fmt.Sprintf("organization/logo_%d%s", time.Now().UnixNano(), ext)
	if err := h.store.Save(c.Request.Context(), bytes.NewReader(content), key); err != nil {
		log.Printf("[org] save logo: %v", err)
		internalError(c, "Не удалось сохранить логотип")
		return
	}
	if err := h.org.SetLogoKey(key); err != nil {
		_ = h.store.Delete(c.Request.Context(), key)
		internalError(c, "Не удалось сохранить логотип")
		return
	}
	if org.LogoKey != "" {
		_ = h.store.Delete(c.Request.Context(), org.LogoKey)
	}
	updated, _ := h.org.Get()
	c.JSON(http.StatusOK, updated)
}

// DELETE /api/v1/organization/logo — только админ.
func (h *SettingsExtrasHandler) DeleteOrgLogo(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Логотип меняет только администратор")
		return
	}
	org, err := h.org.Get()
	if err != nil {
		internalError(c, "Failed to load organization")
		return
	}
	if err := h.org.SetLogoKey(""); err != nil {
		internalError(c, "Не удалось удалить логотип")
		return
	}
	if org.LogoKey != "" {
		_ = h.store.Delete(c.Request.Context(), org.LogoKey)
	}
	updated, _ := h.org.Get()
	c.JSON(http.StatusOK, updated)
}

// ─── Соцсети и интересы в профиле ───────────────────────────────────────────

type profileExtras struct {
	SocialLinks []models.SocialLink `json:"social_links"`
	Interests   string              `json:"interests"`
}

func (h *SettingsExtrasHandler) loadProfileExtras(c *gin.Context, userID int) (*profileExtras, error) {
	out := &profileExtras{SocialLinks: []models.SocialLink{}}
	var raw []byte
	err := h.db.QueryRowContext(c.Request.Context(),
		`SELECT social_links, interests FROM user_profile_extras WHERE user_id = $1`, userID).Scan(&raw, &out.Interests)
	if err == sql.ErrNoRows {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &out.SocialLinks)
	if out.SocialLinks == nil {
		out.SocialLinks = []models.SocialLink{}
	}
	return out, nil
}

// GET /profile/extras
func (h *SettingsExtrasHandler) GetProfileExtras(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	if userID == 0 {
		unauthorized(c, "Unauthorized")
		return
	}
	out, err := h.loadProfileExtras(c, userID)
	if err != nil {
		log.Printf("[profile] extras: %v", err)
		internalError(c, "Не удалось загрузить профиль")
		return
	}
	c.JSON(http.StatusOK, out)
}

// PUT /profile/extras
func (h *SettingsExtrasHandler) SaveProfileExtras(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	if userID == 0 {
		unauthorized(c, "Unauthorized")
		return
	}
	var body profileExtras
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	links := []models.SocialLink{}
	for _, l := range body.SocialLinks {
		l.Network = strings.TrimSpace(l.Network)
		l.Value = strings.TrimSpace(l.Value)
		if l.Value == "" {
			continue
		}
		if len([]rune(l.Value)) > 300 || len([]rune(l.Network)) > 40 {
			badRequestWithCode(c, "profile_invalid", "Слишком длинная ссылка")
			return
		}
		links = append(links, l)
	}
	if len(links) > 20 {
		badRequestWithCode(c, "profile_invalid", "Не больше 20 ссылок")
		return
	}
	interests := strings.TrimSpace(body.Interests)
	if len([]rune(interests)) > 1000 {
		badRequestWithCode(c, "profile_invalid", "Интересы — не длиннее 1000 символов")
		return
	}
	raw, _ := json.Marshal(links)
	if _, err := h.db.ExecContext(c.Request.Context(), `
		INSERT INTO user_profile_extras (user_id, social_links, interests, updated_at)
		VALUES ($1, $2::jsonb, $3, NOW())
		ON CONFLICT (user_id) DO UPDATE SET social_links = EXCLUDED.social_links, interests = EXCLUDED.interests, updated_at = NOW()`,
		userID, string(raw), interests); err != nil {
		log.Printf("[profile] save extras: %v", err)
		internalError(c, "Не удалось сохранить")
		return
	}
	c.JSON(http.StatusOK, profileExtras{SocialLinks: links, Interests: interests})
}

// GET /branches/options — id и названия филиалов для фильтров (замечания
// 13.12.2026: фильтр по филиалам в документах клиентов). Полный список
// филиалов (/branches) открыт только админу и руководству.
func (h *SettingsExtrasHandler) BranchOptions(c *gin.Context) {
	rows, err := h.db.QueryContext(c.Request.Context(),
		`SELECT id, name FROM branches WHERE COALESCE(is_active, TRUE) ORDER BY id`)
	if err != nil {
		internalError(c, "Не удалось загрузить филиалы")
		return
	}
	defer rows.Close()
	type opt struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	out := []opt{}
	for rows.Next() {
		var o opt
		if rows.Scan(&o.ID, &o.Name) == nil {
			out = append(out, o)
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}
