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

// clientNotesService — сервисы, хранящие ленту примечаний клиента.
type clientNotesService interface {
	ListNotes(ctx context.Context, clientID, userID, roleID int) ([]*repositories.ClientNote, error)
	AddNote(ctx context.Context, clientID int, text string, userID, roleID int) (*repositories.ClientNote, error)
	UpdateNote(ctx context.Context, clientID, noteID int, text string, userID, roleID int) (*repositories.ClientNote, error)
	DeleteNote(ctx context.Context, clientID, noteID, userID, roleID int) error
}

type clientNoteRequest struct {
	Text string `json:"text"`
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
	case errors.Is(err, services.ErrClientNoteNotFound):
		notFound(c, NotFoundCode, "Примечание не найдено")
	case errors.Is(err, services.ErrClientNoteEmpty):
		badRequest(c, "Примечание пустое")
	case errors.Is(err, services.ErrForbidden), errors.Is(err, services.ErrReadOnly):
		forbidden(c, "У вас нет права менять это примечание")
	default:
		internalError(c, "Не удалось обработать примечание")
	}
}

// ListNotes — GET /clients/:id/notes: лента примечаний клиента.
func (h *ClientHandler) ListNotes(c *gin.Context) {
	svc, id, ok := h.notesService(c)
	if !ok {
		return
	}
	userID, roleID := getUserAndRole(c)
	items, err := svc.ListNotes(c.Request.Context(), id, userID, roleID)
	if err != nil {
		writeClientNotesError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// AddNote — POST /clients/:id/notes: новая запись.
func (h *ClientHandler) AddNote(c *gin.Context) {
	svc, id, ok := h.notesService(c)
	if !ok {
		return
	}
	var req clientNoteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	userID, roleID := getUserAndRole(c)
	n, err := svc.AddNote(c.Request.Context(), id, req.Text, userID, roleID)
	if err != nil {
		writeClientNotesError(c, err)
		return
	}
	c.JSON(http.StatusCreated, n)
}

// UpdateNote — PUT /clients/:id/notes/:noteId: правка записи.
func (h *ClientHandler) UpdateNote(c *gin.Context) {
	svc, id, ok := h.notesService(c)
	if !ok {
		return
	}
	noteID, err := strconv.Atoi(c.Param("noteId"))
	if err != nil || noteID <= 0 {
		badRequest(c, "Некорректный ID примечания")
		return
	}
	var req clientNoteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	userID, roleID := getUserAndRole(c)
	n, err := svc.UpdateNote(c.Request.Context(), id, noteID, req.Text, userID, roleID)
	if err != nil {
		writeClientNotesError(c, err)
		return
	}
	c.JSON(http.StatusOK, n)
}

// DeleteNote — DELETE /clients/:id/notes/:noteId: удалить запись целиком
// (только администратор).
func (h *ClientHandler) DeleteNote(c *gin.Context) {
	svc, id, ok := h.notesService(c)
	if !ok {
		return
	}
	noteID, err := strconv.Atoi(c.Param("noteId"))
	if err != nil || noteID <= 0 {
		badRequest(c, "Некорректный ID примечания")
		return
	}
	userID, roleID := getUserAndRole(c)
	if err := svc.DeleteNote(c.Request.Context(), id, noteID, userID, roleID); err != nil {
		writeClientNotesError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
