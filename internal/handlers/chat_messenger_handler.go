package handlers

// Ручки мессенджера внутреннего чата (замечание 02.12.2026): реакции,
// аватар и название группы.

import (
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/services"
)

type reactionRequest struct {
	Emoji string `json:"emoji"`
}

type renameChatRequest struct {
	Name string `json:"name"`
}

func chatAndMessageIDs(c *gin.Context) (int, int, bool) {
	chatID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid chat id")
		return 0, 0, false
	}
	messageID, err := strconv.Atoi(c.Param("message_id"))
	if err != nil {
		badRequest(c, "Invalid message id")
		return 0, 0, false
	}
	return chatID, messageID, true
}

func (h *ChatHandler) broadcastReactions(chatID, messageID int, reactions interface{}) {
	h.hub.NotifyChatEvent(chatID, gin.H{"type": "message:reactions", "chat_id": chatID, "message_id": messageID, "reactions": reactions})
}

// ReactMessage — POST /chats/:id/messages/:message_id/reactions {emoji}.
func (h *ChatHandler) ReactMessage(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !ensureCanUseChat(c, roleID) {
		return
	}
	chatID, messageID, ok := chatAndMessageIDs(c)
	if !ok {
		return
	}
	var req reactionRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Emoji == "" {
		badRequest(c, "Invalid payload")
		return
	}
	reactions, err := h.service.ReactToMessage(chatID, messageID, userID, req.Emoji)
	if err != nil {
		writeChatError(c, err, "Failed to react")
		return
	}
	h.broadcastReactions(chatID, messageID, reactions)
	c.JSON(http.StatusOK, gin.H{"message_id": messageID, "reactions": reactions})
}

// UnreactMessage — DELETE /chats/:id/messages/:message_id/reactions.
func (h *ChatHandler) UnreactMessage(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !ensureCanUseChat(c, roleID) {
		return
	}
	chatID, messageID, ok := chatAndMessageIDs(c)
	if !ok {
		return
	}
	reactions, err := h.service.ReactToMessage(chatID, messageID, userID, "")
	if err != nil {
		writeChatError(c, err, "Failed to remove reaction")
		return
	}
	h.broadcastReactions(chatID, messageID, reactions)
	c.JSON(http.StatusOK, gin.H{"message_id": messageID, "reactions": reactions})
}

// UploadChatAvatar — POST /chats/:id/avatar (multipart "file").
func (h *ChatHandler) UploadChatAvatar(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !ensureCanUseChat(c, roleID) {
		return
	}
	chatID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid chat id")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, services.MaxChatAvatarBytes+(1<<20))
	file, err := c.FormFile("file")
	if err != nil {
		badRequest(c, "Файл не получен или больше 5 МБ")
		return
	}
	url, err := h.service.SetChatAvatar(chatID, userID, roleID == authz.RoleSystemAdmin, file)
	if err != nil {
		if err.Error() == "file type not allowed" || err.Error() == "file is too large" {
			badRequest(c, "Нужна картинка PNG, JPG, WEBP или GIF до 5 МБ")
			return
		}
		writeChatError(c, err, "Failed to update group photo")
		return
	}
	h.hub.NotifyChatEvent(chatID, gin.H{"type": "chat:updated", "chat_id": chatID, "avatar_url": url})
	c.JSON(http.StatusOK, gin.H{"avatar_url": url})
}

// DeleteChatAvatar — DELETE /chats/:id/avatar.
func (h *ChatHandler) DeleteChatAvatar(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !ensureCanUseChat(c, roleID) {
		return
	}
	chatID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid chat id")
		return
	}
	if err := h.service.DeleteChatAvatar(chatID, userID, roleID == authz.RoleSystemAdmin); err != nil {
		writeChatError(c, err, "Failed to remove group photo")
		return
	}
	h.hub.NotifyChatEvent(chatID, gin.H{"type": "chat:updated", "chat_id": chatID, "avatar_url": ""})
	c.Status(http.StatusNoContent)
}

// GetChatAvatar — GET /chats/:id/avatar: картинка группы (только участникам).
func (h *ChatHandler) GetChatAvatar(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !ensureCanUseChat(c, roleID) {
		return
	}
	chatID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid chat id")
		return
	}
	rc, size, mimeType, err := h.service.OpenChatAvatar(chatID, userID)
	if err != nil {
		writeChatError(c, err, "Group photo not found")
		return
	}
	defer rc.Close()
	c.Header("Content-Type", mimeType)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, max-age=86400")
	if size > 0 {
		c.Header("Content-Length", strconv.FormatInt(size, 10))
	}
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}

// RenameChat — PATCH /chats/:id {name}: новое название группы.
func (h *ChatHandler) RenameChat(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !ensureCanUseChat(c, roleID) {
		return
	}
	chatID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid chat id")
		return
	}
	var req renameChatRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if err := h.service.RenameChat(chatID, userID, roleID == authz.RoleSystemAdmin, req.Name); err != nil {
		writeChatError(c, err, "Failed to rename group")
		return
	}
	h.hub.NotifyChatEvent(chatID, gin.H{"type": "chat:updated", "chat_id": chatID, "name": req.Name})
	c.JSON(http.StatusOK, gin.H{"name": req.Name})
}
