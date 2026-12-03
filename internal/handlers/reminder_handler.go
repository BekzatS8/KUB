package handlers

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"turcompany/internal/services"
)

// ReminderHandler — всплывающие напоминания о встречах и задачах
// (замечание 03.12.2026).
type ReminderHandler struct {
	svc *services.ReminderService
}

func NewReminderHandler(svc *services.ReminderService) *ReminderHandler {
	return &ReminderHandler{svc: svc}
}

type reminderActionRequest struct {
	TriggerAt string `json:"trigger_at"` // RFC3339 — из ответа /reminders/due
	Minutes   int    `json:"minutes"`    // snooze
	At        string `json:"at"`         // reschedule, RFC3339
}

func parseReminderTime(v string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
	return t, err == nil
}

func (h *ReminderHandler) target(c *gin.Context) (kind string, id int64, req reminderActionRequest, trigger time.Time, ok bool) {
	kind = c.Param("kind")
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID")
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные")
		return
	}
	trigger, ok = parseReminderTime(req.TriggerAt)
	if !ok {
		badRequest(c, "Некорректное время напоминания")
	}
	return
}

func writeReminderError(c *gin.Context, err error) {
	var v *services.ReminderValidationError
	switch {
	case errors.As(err, &v):
		badRequest(c, v.Msg)
	case errors.Is(err, services.ErrNotFound):
		notFound(c, NotFoundCode, "Встреча не найдена — возможно, её удалили")
	case errors.Is(err, services.ErrForbidden):
		forbidden(c, "Перенести эту встречу может только её ответственный или тот, кто её назначил")
	default:
		log.Printf("[reminders][err] %v", err)
		internalError(c, "Не удалось обработать напоминание")
	}
}

// Due — GET /reminders/due: что показать сейчас.
func (h *ReminderHandler) Due(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	items, err := h.svc.Due(c.Request.Context(), userID)
	if err != nil {
		writeReminderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// Snooze — POST /reminders/:kind/:id/snooze {trigger_at, minutes}.
func (h *ReminderHandler) Snooze(c *gin.Context) {
	kind, id, req, trigger, ok := h.target(c)
	if !ok {
		return
	}
	userID, _ := getUserAndRole(c)
	if err := h.svc.Snooze(c.Request.Context(), userID, kind, id, trigger, req.Minutes); err != nil {
		writeReminderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Dismiss — POST /reminders/:kind/:id/dismiss {trigger_at}.
func (h *ReminderHandler) Dismiss(c *gin.Context) {
	kind, id, _, trigger, ok := h.target(c)
	if !ok {
		return
	}
	userID, _ := getUserAndRole(c)
	if err := h.svc.Dismiss(c.Request.Context(), userID, kind, id, trigger); err != nil {
		writeReminderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Reschedule — POST /reminders/:kind/:id/reschedule {trigger_at, at}.
func (h *ReminderHandler) Reschedule(c *gin.Context) {
	kind, id, req, trigger, ok := h.target(c)
	if !ok {
		return
	}
	at, okAt := parseReminderTime(req.At)
	if !okAt {
		badRequest(c, "Укажите новую дату и время")
		return
	}
	userID, roleID := getUserAndRole(c)
	if err := h.svc.Reschedule(c.Request.Context(), userID, roleID, kind, id, trigger, at); err != nil {
		writeReminderError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
