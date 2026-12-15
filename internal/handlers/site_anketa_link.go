package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"turcompany/internal/repositories"
)

// Анкета по ссылке из CRM (15.12.2026). Сотрудник просит у сайта kubvisa.kz
// личную ссылку на анкету и отправляет её клиенту. Клиент заполняет анкету на
// сайте, и сайт присылает заявку обычным POST /site/v1/leads (с анкетой —
// через проверку в Ленте). Ключ к API анкет выдаёт сайт; он хранится в
// настройках интеграции и наружу не отдаётся.

var siteAnketaHTTP = &http.Client{Timeout: 15 * time.Second}

func siteAnketaAPI(s *repositories.SiteSettings) string {
	if u := strings.TrimSpace(s.AnketaAPIURL); u != "" {
		return u
	}
	return repositories.SiteAnketaAPIDefault
}

type siteAnketaLinkRequest struct {
	ClientID  int    `json:"client_id"`
	Phone     string `json:"phone"`
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
	BranchID  int    `json:"branch_id"`
	Country   string `json:"country"`
	Comment   string `json:"comment"`
}

// siteAnketaLink — ответ сайта (лишнее не пропускаем).
type siteAnketaLink struct {
	ID          string  `json:"id"`
	URL         string  `json:"url"`
	Status      string  `json:"status"`
	ContactID   *int    `json:"contact_id"`
	CreatedAt   string  `json:"created_at"`
	OpenedAt    *string `json:"opened_at"`
	SubmittedAt *string `json:"submitted_at"`
	LeadID      *int    `json:"lead_id"`
	Reused      bool    `json:"reused"`
}

// POST /site-anketa/links — ссылка на анкету для клиента.
func (h *SiteIntegrationHandler) CreateAnketaLink(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	var req siteAnketaLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	ctx := c.Request.Context()
	settings, err := h.repo.LoadSettings(ctx)
	if err != nil {
		internalError(c, "failed to load site settings")
		return
	}
	if settings.AnketaKey == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "anketa_not_configured",
			"message": "Не задан ключ анкет сайта: администратор вносит его в Настройки → Сайт"})
		return
	}

	body := map[string]any{}
	branchID := req.BranchID
	if req.ClientID > 0 {
		userID, roleID := getUserAndRole(c)
		client, cErr := h.clients.GetByIDWithArchiveScope(req.ClientID, userID, roleID, repositories.ArchiveScopeAll)
		if cErr != nil || client == nil {
			if !h.canSeeClient(c, req.ClientID) {
				return
			}
			notFound(c, ClientNotFoundCode, "Клиент не найден")
			return
		}
		body["contact_id"] = client.ID
		if req.Phone == "" {
			req.Phone = firstNonEmpty(client.Phone, client.PrimaryPhone)
		}
		if req.LastName == "" && req.FirstName == "" {
			req.LastName, req.FirstName = client.LastName, client.FirstName
		}
		if req.Country == "" {
			req.Country = client.Country
		}
		if branchID <= 0 && client.BranchID != nil {
			branchID = *client.BranchID
		}
	}
	if branchID <= 0 {
		if b := h.repo.StaffBranch(ctx, userID); b != nil {
			branchID = *b
		}
	}

	fields := map[string]string{}
	if p := strings.TrimSpace(req.Phone); p != "" {
		norm, ok := sitePhone(p)
		if !ok {
			fields["phone"] = "Телефон в формате +7XXXXXXXXXX"
		} else {
			body["phone"] = norm
		}
	}
	for key, v := range map[string]string{"last_name": req.LastName, "first_name": req.FirstName, "country": req.Country} {
		if v = strings.TrimSpace(v); v != "" {
			if utf8.RuneCountInString(v) > 100 {
				fields[key] = "Не длиннее 100 символов"
				continue
			}
			body[key] = v
		}
	}
	if v := strings.TrimSpace(req.Comment); v != "" {
		if utf8.RuneCountInString(v) > 300 {
			fields["comment"] = "Заметка — до 300 символов"
		} else {
			body["comment"] = v
		}
	}
	if len(fields) > 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "validation_failed", "fields": fields})
		return
	}
	if branchID > 0 {
		body["branch"] = branchID
	}
	if name := h.repo.StaffName(ctx, userID); name != "" {
		body["manager"] = name
	}

	link, status, err := h.callAnketaAPI(ctx, settings, http.MethodPost, "", body)
	if err != nil {
		log.Printf("[site][anketa_link] user=%d client=%d: %v", userID, req.ClientID, err)
		msg := "Сайт не ответил, попробуйте ещё раз через минуту"
		switch status {
		case http.StatusUnauthorized:
			msg = "Сайт не принял ключ анкет — проверьте его в Настройки → Сайт"
		case http.StatusUnprocessableEntity:
			msg = "Сайт отклонил данные: " + err.Error()
		case http.StatusServiceUnavailable:
			msg = "На сайте не настроены анкеты"
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "site_error", "message": msg})
		return
	}
	c.JSON(http.StatusOK, link)
}

// GET /site-anketa/links/:id — статус анкеты (new/opened/filling/submitted).
func (h *SiteIntegrationHandler) GetAnketaLink(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" || len(id) > 64 || strings.ContainsAny(id, "/?#%") {
		badRequest(c, "invalid id")
		return
	}
	settings, err := h.repo.LoadSettings(c.Request.Context())
	if err != nil || settings.AnketaKey == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "anketa_not_configured"})
		return
	}
	link, status, err := h.callAnketaAPI(c.Request.Context(), settings, http.MethodGet, "/"+id, nil)
	if err != nil {
		if status == http.StatusNotFound {
			notFound(c, "not_found", "Анкета не найдена на сайте")
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "site_error", "message": "Сайт не ответил"})
		return
	}
	c.JSON(http.StatusOK, link)
}

func (h *SiteIntegrationHandler) callAnketaAPI(ctx context.Context, s *repositories.SiteSettings, method, suffix string, body any) (*siteAnketaLink, int, error) {
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, siteAnketaAPI(s)+suffix, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.AnketaKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := siteAnketaHTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error  string            `json:"error"`
			Fields map[string]string `json:"fields"`
		}
		_ = json.Unmarshal(raw, &e)
		parts := []string{}
		for k, v := range e.Fields {
			parts = append(parts, k+": "+v)
		}
		if len(parts) == 0 {
			parts = append(parts, firstNonEmpty(e.Error, resp.Status))
		}
		return nil, resp.StatusCode, fmt.Errorf("%s", strings.Join(parts, "; "))
	}
	var link siteAnketaLink
	if err := json.Unmarshal(raw, &link); err != nil || link.URL == "" {
		return nil, resp.StatusCode, fmt.Errorf("unexpected site response (%d)", resp.StatusCode)
	}
	return &link, resp.StatusCode, nil
}
