package handlers

import (
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"turcompany/internal/mailclient"
	"turcompany/internal/services"
)

// MailHandler — модуль «Почта» (04.12.2026): у каждого сотрудника только свой
// ящик; чужие письма недоступны никому, включая администратора.
type MailHandler struct {
	svc *services.MailService
}

func NewMailHandler(svc *services.MailService) *MailHandler { return &MailHandler{svc: svc} }

func writeMailError(c *gin.Context, err error) {
	var me *services.MailError
	switch {
	case errors.As(err, &me):
		badRequest(c, me.Msg)
	case errors.Is(err, services.ErrNotFound):
		notFound(c, NotFoundCode, "Не найдено: ящик не подключён или письмо уже удалено")
	default:
		log.Printf("[mail][err] %v", err)
		internalError(c, "Ошибка модуля почты")
	}
}

func mailID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID письма")
		return 0, false
	}
	return id, true
}

// mailAccountID — ящик из ?account_id= (0 — первый ящик сотрудника). У одного
// сотрудника может быть несколько ящиков (10.12.2026).
func mailAccountID(c *gin.Context) int {
	id, _ := strconv.Atoi(c.Query("account_id"))
	if id < 0 {
		return 0
	}
	return id
}

// GET /mail/accounts — все ящики сотрудника.
func (h *MailHandler) Accounts(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	list, err := h.svc.Accounts(c.Request.Context(), userID)
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": list})
}

// GET /mail/presets
func (h *MailHandler) Presets(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"items": h.svc.Presets()})
}

// GET /mail/account
func (h *MailHandler) GetAccount(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	acc, err := h.svc.Account(c.Request.Context(), userID, mailAccountID(c))
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": acc})
}

// PUT /mail/account[?account_id=] — подключить новый ящик или изменить этот
// (с проверкой входа).
func (h *MailHandler) SaveAccount(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	var in services.MailAccountInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	acc, err := h.svc.SaveAccount(c.Request.Context(), userID, mailAccountID(c), in)
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": acc})
}

// PATCH /mail/account — подпись и имя отправителя.
func (h *MailHandler) UpdateSignature(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	var in struct {
		Signature   string `json:"signature"`
		DisplayName string `json:"display_name"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	if err := h.svc.UpdateSignature(c.Request.Context(), userID, mailAccountID(c), in.Signature, in.DisplayName); err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DELETE /mail/account — отключить ящик (на почтовом сервере ничего не удаляется).
func (h *MailHandler) DeleteAccount(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	if err := h.svc.DeleteAccount(c.Request.Context(), userID, mailAccountID(c)); err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GET /mail/folders
func (h *MailHandler) Folders(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	fs, err := h.svc.Folders(c.Request.Context(), userID, mailAccountID(c))
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": fs})
}

// POST /mail/sync {folder_id} — проверить почту.
func (h *MailHandler) Sync(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	var in struct {
		FolderID int `json:"folder_id"`
	}
	_ = c.ShouldBindJSON(&in)
	if err := h.svc.Sync(c.Request.Context(), userID, mailAccountID(c), in.FolderID); err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GET /mail/messages?folder_id=&page=&size=&q=
func (h *MailHandler) Messages(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	folderID, err := strconv.Atoi(c.Query("folder_id"))
	if err != nil || folderID <= 0 {
		badRequest(c, "Укажите папку")
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("size"))
	res, err := h.svc.Messages(c.Request.Context(), userID, mailAccountID(c), folderID, c.Query("q"), page, size)
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// GET /mail/messages/:id
func (h *MailHandler) Message(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	id, ok := mailID(c)
	if !ok {
		return
	}
	m, err := h.svc.Message(c.Request.Context(), userID, id)
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, m)
}

// PATCH /mail/messages/:id {seen, flagged}
func (h *MailHandler) UpdateFlags(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	id, ok := mailID(c)
	if !ok {
		return
	}
	var in struct {
		Seen    *bool `json:"seen"`
		Flagged *bool `json:"flagged"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	m, err := h.svc.SetFlags(c.Request.Context(), userID, id, in.Seen, in.Flagged)
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, m)
}

// POST /mail/messages/:id/move {folder_id}
func (h *MailHandler) Move(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	id, ok := mailID(c)
	if !ok {
		return
	}
	var in struct {
		FolderID int `json:"folder_id"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || in.FolderID <= 0 {
		badRequest(c, "Укажите папку")
		return
	}
	if err := h.svc.Move(c.Request.Context(), userID, id, in.FolderID); err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DELETE /mail/messages/:id — в корзину, из корзины — окончательно.
func (h *MailHandler) Delete(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	id, ok := mailID(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), userID, id); err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GET /mail/messages/:id/attachments/:idx
func (h *MailHandler) Attachment(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	id, ok := mailID(c)
	if !ok {
		return
	}
	idx, err := strconv.Atoi(c.Param("idx"))
	if err != nil || idx < 0 {
		badRequest(c, "Некорректный номер вложения")
		return
	}
	att, data, err := h.svc.Attachment(c.Request.Context(), userID, id, idx)
	if err != nil {
		writeMailError(c, err)
		return
	}
	ct := att.ContentType
	if ct == "" || strings.HasPrefix(ct, "text/html") {
		ct = "application/octet-stream" // HTML из письма не открываем на нашем домене
	}
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": att.Filename})
	if disp == "" {
		disp = fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(att.Filename))
	}
	c.Header("Content-Disposition", disp)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, ct, data)
}

// GET /mail/unread-count
func (h *MailHandler) UnreadCount(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	n, err := h.svc.UnreadCount(c.Request.Context(), userID)
	if err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"count": n})
}

const mailMaxUpload = 26 << 20

// POST /mail/send — multipart: to, cc, bcc, subject, text, reply_to, forward_of, files[].
func (h *MailHandler) Send(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, mailMaxUpload+(1<<20))
	if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
		badRequest(c, "Письмо слишком большое: вложения — не больше 25 МБ")
		return
	}
	in := services.MailSendInput{
		To: c.PostForm("to"), Cc: c.PostForm("cc"), Bcc: c.PostForm("bcc"),
		Subject: c.PostForm("subject"), Text: c.PostForm("text"), HTML: c.PostForm("html"),
	}
	in.AccountID, _ = strconv.Atoi(c.PostForm("account_id"))
	in.ReplyToID, _ = strconv.ParseInt(c.PostForm("reply_to"), 10, 64)
	in.ForwardOfID, _ = strconv.ParseInt(c.PostForm("forward_of"), 10, 64)
	if c.Request.MultipartForm != nil {
		for _, fh := range c.Request.MultipartForm.File["files"] {
			f, err := fh.Open()
			if err != nil {
				badRequest(c, "Не удалось прочитать вложение")
				return
			}
			data, err := io.ReadAll(f)
			f.Close()
			if err != nil {
				badRequest(c, "Не удалось прочитать вложение")
				return
			}
			in.Attachments = append(in.Attachments, mailclient.OutAttachment{
				Filename: fh.Filename, ContentType: fh.Header.Get("Content-Type"), Data: data,
			})
		}
	}
	if err := h.svc.Send(c.Request.Context(), userID, in); err != nil {
		writeMailError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
