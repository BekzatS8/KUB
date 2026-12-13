package handlers

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/services"
)

// ClientTemplatesHandler — «Настройки → Шаблоны документов»: шаблоны
// документов клиентов загружает и правит администратор, без программиста
// (замечания 13.12.2026).
type ClientTemplatesHandler struct {
	lib        *services.ClientTemplateLibrary
	deptRepo   services.TemplateDeptRepo
	builtinDir string
}

func NewClientTemplatesHandler(lib *services.ClientTemplateLibrary, deptRepo services.TemplateDeptRepo, builtinDir string) *ClientTemplatesHandler {
	return &ClientTemplatesHandler{lib: lib, deptRepo: deptRepo, builtinDir: builtinDir}
}

func (h *ClientTemplatesHandler) adminOnly(c *gin.Context) bool {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Шаблоны настраивает администратор")
		return false
	}
	return true
}

func writeTemplateError(c *gin.Context, err error, fallback string) {
	var ve *services.TemplateValidationError
	switch {
	case errors.As(err, &ve):
		badRequestWithCode(c, "template_invalid", ve.Msg)
	case errors.Is(err, services.ErrTemplateNotFound):
		notFound(c, "template_not_found", "Шаблон не найден")
	default:
		log.Printf("[templates] %s %s: %v", c.Request.Method, c.FullPath(), err)
		internalError(c, fallback)
	}
}

// GET /documents/templates — все шаблоны, включая скрытые.
func (h *ClientTemplatesHandler) List(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin && roleID != authz.RoleManagement {
		forbidden(c, "Нет доступа")
		return
	}
	items, err := h.lib.List(c.Request.Context(), h.deptRepo)
	if err != nil {
		writeTemplateError(c, err, "Не удалось загрузить шаблоны")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "known_keys": services.KnownClientPlaceholderKeys()})
}

// POST /documents/templates (multipart: file, title, code — код существующего
// шаблона, если загружается его новая редакция; scopes — отделы нового шаблона)
func (h *ClientTemplatesHandler) Upload(c *gin.Context) {
	if !h.adminOnly(c) {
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
	content, err := io.ReadAll(io.LimitReader(f, 20<<20+1))
	if err != nil {
		badRequest(c, "Не удалось прочитать файл")
		return
	}
	userID, _ := getUserAndRole(c)
	existing := c.PostForm("code")
	code, err := h.lib.Upload(c.Request.Context(), existing, c.PostForm("title"), fh.Filename, content, userID)
	if err != nil {
		writeTemplateError(c, err, "Не удалось загрузить шаблон")
		return
	}
	if existing == "" && h.deptRepo != nil {
		if scopes := c.PostFormArray("scopes"); len(scopes) > 0 {
			if err := h.deptRepo.SetForDocType(c.Request.Context(), code, scopes); err != nil {
				log.Printf("[templates] set departments %s: %v", code, err)
			}
		}
	}
	c.JSON(http.StatusCreated, gin.H{"code": code})
}

type templateUpdateRequest struct {
	Title  *string `json:"title"`
	Hidden *bool   `json:"hidden"`
}

// PUT /documents/templates/:code — название и «скрыт».
func (h *ClientTemplatesHandler) Update(c *gin.Context) {
	if !h.adminOnly(c) {
		return
	}
	var body templateUpdateRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if err := h.lib.Update(c.Request.Context(), c.Param("code"), body.Title, body.Hidden); err != nil {
		writeTemplateError(c, err, "Не удалось сохранить шаблон")
		return
	}
	c.Status(http.StatusNoContent)
}

// DELETE /documents/templates/:code/file — вернуть исходный бланк из программы.
func (h *ClientTemplatesHandler) ResetFile(c *gin.Context) {
	if !h.adminOnly(c) {
		return
	}
	if err := h.lib.ResetFile(c.Request.Context(), c.Param("code")); err != nil {
		writeTemplateError(c, err, "Не удалось вернуть исходный бланк")
		return
	}
	c.Status(http.StatusNoContent)
}

// GET /documents/templates/:code/file — скачать текущий бланк (Word).
func (h *ClientTemplatesHandler) Download(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin && roleID != authz.RoleManagement {
		forbidden(c, "Нет доступа")
		return
	}
	path, name, err := h.lib.TemplateFilePath(c.Param("code"), h.builtinDir)
	if err != nil {
		writeTemplateError(c, err, "Не удалось открыть шаблон")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		notFound(c, "template_not_found", "Файл шаблона не найден")
		return
	}
	defer f.Close()
	c.Header("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	c.DataFromReader(http.StatusOK, -1, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", f, nil)
}
