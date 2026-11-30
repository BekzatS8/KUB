package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"turcompany/internal/repositories"
	"turcompany/internal/services"
)

// clientNotesService — сервисы, хранящие примечание клиента.
type clientNotesService interface {
	GetNotes(ctx context.Context, clientID, userID, roleID int) (*repositories.ClientNotes, error)
	SaveNotes(ctx context.Context, clientID int, notes string, userID, roleID int) (*repositories.ClientNotes, error)
}

type saveClientNotesRequest struct {
	Notes string `json:"notes"`
}

func (h *ClientHandler) notesService(c *gin.Context) (clientNotesService, int, bool) {
	svc, ok := h.Service.(clientNotesService)
	if !ok {
		internalError(c, "Примечания недоступны")
		return nil, 0, false
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID клиента")
		return nil, 0, false
	}
	return svc, id, true
}

func writeClientNotesError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrClientNotFound):
		notFound(c, ClientNotFoundCode, "Клиент не найден")
	case errors.Is(err, services.ErrForbidden), errors.Is(err, services.ErrReadOnly):
		forbidden(c, "У вас нет права менять примечание этого клиента")
	default:
		internalError(c, "Не удалось обработать примечание")
	}
}

// GetNotes — GET /clients/:id/notes: примечание в карточке клиента.
func (h *ClientHandler) GetNotes(c *gin.Context) {
	svc, id, ok := h.notesService(c)
	if !ok {
		return
	}
	userID, roleID := getUserAndRole(c)
	notes, err := svc.GetNotes(c.Request.Context(), id, userID, roleID)
	if err != nil {
		writeClientNotesError(c, err)
		return
	}
	c.JSON(http.StatusOK, notes)
}

// SaveNotes — PUT /clients/:id/notes: сохранить примечание (сразу, без
// подтверждения администратора).
func (h *ClientHandler) SaveNotes(c *gin.Context) {
	svc, id, ok := h.notesService(c)
	if !ok {
		return
	}
	var req saveClientNotesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	userID, roleID := getUserAndRole(c)
	notes, err := svc.SaveNotes(c.Request.Context(), id, req.Notes, userID, roleID)
	if err != nil {
		writeClientNotesError(c, err)
		return
	}
	c.JSON(http.StatusOK, notes)
}
