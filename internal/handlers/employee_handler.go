package handlers

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"turcompany/internal/models"
	"turcompany/internal/services"
)

// EmployeeHandler — раздел «Сотрудники» и кадровые документы (ТЗ «доработки
// CRM КУБ», п.1–2).
type EmployeeHandler struct {
	svc *services.EmployeeService
}

func NewEmployeeHandler(svc *services.EmployeeService) *EmployeeHandler {
	return &EmployeeHandler{svc: svc}
}

func writeEmployeeError(c *gin.Context, err error, fallback string) {
	if msg, ok := services.IsEmployeeValidation(err); ok {
		badRequestWithCode(c, "employee_invalid", msg)
		return
	}
	switch {
	case errors.Is(err, services.ErrForbidden):
		forbidden(c, "Нет доступа")
	case errors.Is(err, services.ErrNotFound):
		notFound(c, "employee_not_found", "Не найдено")
	default:
		log.Printf("[employees] %s %s: %v", c.Request.Method, c.FullPath(), err)
		internalError(c, fallback)
	}
}

func employeeID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Invalid id")
		return 0, false
	}
	return id, true
}

func employeeDocID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("docId"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(c, "Invalid document id")
		return 0, false
	}
	return id, true
}

// GET /employees?q=&type=&position=&include_fired=&sort_by=&order=&page=&size=
func (h *EmployeeHandler) List(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	page, size := normalizedPageAndSize(c)
	items, total, err := h.svc.List(c.Request.Context(), models.EmployeeFilter{
		Query:        c.Query("q"),
		Type:         strings.TrimSpace(c.Query("type")),
		Position:     c.Query("position"),
		IncludeFired: c.Query("include_fired") == "true" || c.Query("include_fired") == "1",
		Trash:        c.Query("trash") == "true" || c.Query("trash") == "1",
		SortBy:       c.Query("sort_by"),
		Order:        c.Query("order"),
		Limit:        size,
		Offset:       offsetFromPage(page, size),
	}, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to list employees")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total, "page": page, "size": size})
}

// DELETE /employees/:id — в корзину.
func (h *EmployeeHandler) Delete(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.Delete(c.Request.Context(), id, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to delete employee")
		return
	}
	c.Status(http.StatusNoContent)
}

// POST /employees/:id/restore — из корзины.
func (h *EmployeeHandler) Restore(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.Restore(c.Request.Context(), id, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to restore employee")
		return
	}
	c.Status(http.StatusNoContent)
}

// DELETE /employees/:id/purge — удалить из корзины навсегда.
func (h *EmployeeHandler) Purge(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.Purge(c.Request.Context(), id, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to purge employee")
		return
	}
	c.Status(http.StatusNoContent)
}

// DELETE /employees/trash — очистить корзину.
func (h *EmployeeHandler) EmptyTrash(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	n, err := h.svc.EmptyTrash(c.Request.Context(), roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to empty trash")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": n})
}

// GET /employees/positions
func (h *EmployeeHandler) Positions(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	items, err := h.svc.Positions(c.Request.Context(), roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to list positions")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// GET /employees/:id
func (h *EmployeeHandler) Get(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	e, err := h.svc.Get(c.Request.Context(), id, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to get employee")
		return
	}
	c.JSON(http.StatusOK, e)
}

// POST /employees
func (h *EmployeeHandler) Create(c *gin.Context) {
	var body models.Employee
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	userID, roleID := getUserAndRole(c)
	e, err := h.svc.Create(c.Request.Context(), &body, userID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to create employee")
		return
	}
	c.JSON(http.StatusCreated, e)
}

// PUT /employees/:id
func (h *EmployeeHandler) Update(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	var body models.Employee
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	body.ID = id
	_, roleID := getUserAndRole(c)
	e, err := h.svc.Update(c.Request.Context(), &body, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to update employee")
		return
	}
	c.JSON(http.StatusOK, e)
}

// POST /employees/:id/photo (multipart, поле file)
func (h *EmployeeHandler) UploadPhoto(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		badRequest(c, "Файл не передан")
		return
	}
	if fh.Size > 5<<20 {
		badRequestWithCode(c, "employee_invalid", "Фото — не больше 5 МБ")
		return
	}
	f, err := fh.Open()
	if err != nil {
		badRequest(c, "Не удалось прочитать файл")
		return
	}
	defer f.Close()
	content, err := io.ReadAll(io.LimitReader(f, 5<<20+1))
	if err != nil {
		badRequest(c, "Не удалось прочитать файл")
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.SetPhoto(c.Request.Context(), id, content, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to save photo")
		return
	}
	e, _ := h.svc.Get(c.Request.Context(), id, roleID)
	c.JSON(http.StatusOK, e)
}

// GET /employees/:id/photo
func (h *EmployeeHandler) Photo(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	r, ct, err := h.svc.OpenPhoto(c.Request.Context(), id, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to open photo")
		return
	}
	defer r.Close()
	c.Header("Cache-Control", "private, max-age=300")
	c.DataFromReader(http.StatusOK, -1, ct, r, nil)
}

// GET /employees/templates
func (h *EmployeeHandler) ListTemplates(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	items, err := h.svc.ListTemplates(c.Request.Context(), roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to list templates")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// POST /employees/templates (multipart: file, name, kind)
func (h *EmployeeHandler) UploadTemplate(c *gin.Context) {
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
	userID, roleID := getUserAndRole(c)
	t, err := h.svc.UploadTemplate(c.Request.Context(), c.PostForm("name"), c.PostForm("kind"), fh.Filename, content, userID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to upload template")
		return
	}
	c.JSON(http.StatusCreated, t)
}

// GET /employees/templates/:id/file
func (h *EmployeeHandler) TemplateFile(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	r, name, err := h.svc.OpenTemplate(c.Request.Context(), id, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to open template")
		return
	}
	defer r.Close()
	c.DataFromReader(http.StatusOK, -1, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", r,
		map[string]string{"Content-Disposition": contentDisposition("attachment", name)})
}

// DELETE /employees/templates/:id
func (h *EmployeeHandler) DeleteTemplate(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.DeleteTemplate(c.Request.Context(), id, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to delete template")
		return
	}
	c.Status(http.StatusNoContent)
}

// GET /employees/:id/documents
func (h *EmployeeHandler) ListDocuments(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	items, err := h.svc.ListDocuments(c.Request.Context(), id, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to list documents")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// POST /employees/:id/documents {template_ids: [...]} — «Выписать документ».
func (h *EmployeeHandler) IssueDocuments(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	var body struct {
		TemplateIDs []int `json:"template_ids"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	userID, roleID := getUserAndRole(c)
	items, err := h.svc.IssueDocuments(c.Request.Context(), id, body.TemplateIDs, userID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to issue documents")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"items": items})
}

// POST /employees/:id/documents/:docId/send {channel: sms|email}
func (h *EmployeeHandler) SendDocument(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	docID, ok := employeeDocID(c)
	if !ok {
		return
	}
	var body struct {
		Channel string `json:"channel"`
		Phone   string `json:"phone"`
		Email   string `json:"email"`
	}
	_ = c.ShouldBindJSON(&body)
	userID, roleID := getUserAndRole(c)
	d, err := h.svc.SendDocument(c.Request.Context(), id, docID, body.Channel, body.Phone, body.Email, userID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to send document")
		return
	}
	c.JSON(http.StatusOK, d)
}

// POST /employees/:id/documents/:docId/revoke
func (h *EmployeeHandler) RevokeDocument(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	docID, ok := employeeDocID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	d, err := h.svc.RevokeDocument(c.Request.Context(), id, docID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to revoke document")
		return
	}
	c.JSON(http.StatusOK, d)
}

// GET /employees/:id/documents/:docId/file?variant=pdf|signed|docx&download=1
func (h *EmployeeHandler) DocumentFile(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	docID, ok := employeeDocID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	r, ct, name, err := h.svc.OpenDocumentFile(c.Request.Context(), id, docID, c.Query("variant"), roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to open document")
		return
	}
	defer r.Close()
	disp := "inline"
	if c.Query("download") == "1" {
		disp = "attachment"
	}
	c.DataFromReader(http.StatusOK, -1, ct, r, map[string]string{"Content-Disposition": contentDisposition(disp, name)})
}

// contentDisposition — заголовок с именем файла, в том числе кириллическим
// (RFC 5987: filename* в UTF-8 и ASCII-запасной вариант).
func contentDisposition(disposition, name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return disposition + `; filename="` + ascii + `"; filename*=UTF-8''` + url.PathEscape(name)
}

// DELETE /employees/:id/photo
func (h *EmployeeHandler) DeletePhoto(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.DeletePhoto(c.Request.Context(), id, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to delete photo")
		return
	}
	e, _ := h.svc.Get(c.Request.Context(), id, roleID)
	c.JSON(http.StatusOK, e)
}

func employeeFileID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("fileId"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(c, "Invalid file id")
		return 0, false
	}
	return id, true
}

// GET /employees/:id/files
func (h *EmployeeHandler) ListFiles(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	items, err := h.svc.ListFiles(c.Request.Context(), id, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to list files")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// POST /employees/:id/files (multipart: file, category, title)
func (h *EmployeeHandler) UploadFile(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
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
	content, err := io.ReadAll(io.LimitReader(f, 25<<20+1))
	if err != nil {
		badRequest(c, "Не удалось прочитать файл")
		return
	}
	userID, roleID := getUserAndRole(c)
	item, err := h.svc.UploadFile(c.Request.Context(), id, c.PostForm("category"), c.PostForm("title"), fh.Filename,
		fh.Header.Get("Content-Type"), content, userID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to upload file")
		return
	}
	c.JSON(http.StatusCreated, item)
}

// GET /employees/:id/files/:fileId?download=1
func (h *EmployeeHandler) FileContent(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	fileID, ok := employeeFileID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	f, r, err := h.svc.OpenFile(c.Request.Context(), id, fileID, roleID)
	if err != nil {
		writeEmployeeError(c, err, "Failed to open file")
		return
	}
	defer r.Close()
	ct := f.MimeType
	if ct == "" {
		ct = "application/octet-stream"
	}
	disposition := "inline"
	if c.Query("download") == "1" {
		disposition = "attachment"
	}
	c.Header("Content-Disposition", disposition+"; filename*=UTF-8''"+url.PathEscape(f.OriginalName))
	c.DataFromReader(http.StatusOK, -1, ct, r, nil)
}

// DELETE /employees/:id/files/:fileId
func (h *EmployeeHandler) DeleteFile(c *gin.Context) {
	id, ok := employeeID(c)
	if !ok {
		return
	}
	fileID, ok := employeeFileID(c)
	if !ok {
		return
	}
	_, roleID := getUserAndRole(c)
	if err := h.svc.DeleteFile(c.Request.Context(), id, fileID, roleID); err != nil {
		writeEmployeeError(c, err, "Failed to delete file")
		return
	}
	c.Status(http.StatusNoContent)
}
