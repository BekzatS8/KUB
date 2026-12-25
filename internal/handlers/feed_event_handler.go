package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/services"
)

type FeedEventHandler struct {
	svc *services.FeedEventService
}

func NewFeedEventHandler(svc *services.FeedEventService) *FeedEventHandler {
	return &FeedEventHandler{svc: svc}
}

type createFeedEventRequest struct {
	Type       string          `json:"type"`
	Payload    json.RawMessage `json:"payload"`
	ResourceID *int            `json:"resource_id,omitempty"`
	// BasedOn — номер ожидающей заявки, с данными которой открылась форма.
	BasedOn *int `json:"based_on,omitempty"`
}

// submitFeedEventResponse — заявка и чем закончилась отправка
// (created / updated / exists / unchanged / withdrawn).
type submitFeedEventResponse struct {
	*models.FeedEvent
	Result string `json:"result"`
}

type approveFeedEventRequest struct {
	Rev   *int `json:"rev"`
	Force bool `json:"force"`
}

type rejectFeedEventRequest struct {
	Reason string `json:"reason"`
	Rev    *int   `json:"rev"`
}

// canReviewFeedEvents — кто может одобрять/отклонять заявки в Ленте: админ и
// руководство (обратная связь заказчика 09.09.2026 — «дать доступ всем админам
// и руководству»). Действие применяется правами администратора внутри сервиса.
func canReviewFeedEvents(roleID int) bool {
	return roleID == authz.RoleSystemAdmin || roleID == authz.RoleManagement
}

const feedStaleMessage = "Сотрудник только что изменил эту заявку — проверьте её ещё раз"

// POST /api/v1/feed-events
func (h *FeedEventHandler) Create(c *gin.Context) {
	userID, roleID := getUserAndRole(c)

	// Only roles with approvals.create can submit events for review.
	if !authz.HasPermission(authz.RoleCodeByID(roleID), "approvals.create") {
		forbidden(c, "У вас нет прав на отправку запросов")
		return
	}

	var req createFeedEventRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные запроса")
		return
	}

	validTypes := map[string]bool{
		models.FeedEventTypePendingCreateLead:   true,
		models.FeedEventTypePendingEditLead:     true,
		models.FeedEventTypePendingDeleteLead:   true,
		models.FeedEventTypePendingCreateDeal:   true,
		models.FeedEventTypePendingEditDeal:     true,
		models.FeedEventTypePendingDeleteDeal:   true,
		models.FeedEventTypePendingCreateClient:   true,
		models.FeedEventTypePendingEditClient:     true,
		models.FeedEventTypePendingDeleteClient:   true,
		models.FeedEventTypePendingCreateDocument: true,
		models.FeedEventTypePendingEditDocument:   true,
		models.FeedEventTypePendingDeleteDocument: true,
		models.FeedEventTypePendingSendDocument:   true,
		models.FeedEventTypePendingReviewDocument: true,
	}
	if !validTypes[req.Type] {
		badRequest(c, "Некорректный тип события")
		return
	}

	if len(req.Payload) == 0 {
		req.Payload = json.RawMessage("{}")
	}

	event, result, err := h.svc.Submit(c.Request.Context(), userID, roleID, req.Type, req.Payload, req.ResourceID, req.BasedOn)
	if err != nil {
		if errors.Is(err, services.ErrFeedResourceRequired) {
			badRequest(c, "Не указано, к какой записи относится запрос")
			return
		}
		if writeFeedResourceError(c, err) {
			return
		}
		log.Printf("[feed][submit][error] user_id=%d type=%s err=%v", userID, req.Type, err)
		internalError(c, "Не удалось создать запрос на подтверждение")
		return
	}
	status := http.StatusOK
	if result == services.FeedResultCreated {
		status = http.StatusCreated
	}
	c.JSON(status, submitFeedEventResponse{FeedEvent: event, Result: result})
}

// writeFeedResourceError — запись заявки удалена или недоступна сотруднику.
func writeFeedResourceError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, services.ErrForbidden):
		forbidden(c, "У вас нет доступа к этой записи")
	case errors.Is(err, services.ErrClientNotFound), errors.Is(err, services.ErrLeadNotFound),
		errors.Is(err, services.ErrDealNotFound), errors.Is(err, sql.ErrNoRows):
		notFound(c, NotFoundCode, "Запись не найдена — возможно, она удалена или в архиве")
	default:
		return false
	}
	return true
}

// GET /api/v1/feed-events/pending?type=&resource_id= — собственная правка
// сотрудника, которая ещё ждёт решения: с ней открывается форма.
func (h *FeedEventHandler) OwnPending(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	id, err := strconv.Atoi(c.Query("resource_id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный номер записи")
		return
	}
	event, changes, err := h.svc.OwnPendingEdit(c.Request.Context(), userID, roleID, c.Query("type"), id)
	if err != nil {
		if !writeFeedResourceError(c, err) {
			internalError(c, "Не удалось проверить отправленные правки")
		}
		return
	}
	if event == nil {
		c.JSON(http.StatusOK, gin.H{"event": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"event": gin.H{"id": event.ID, "created_at": event.CreatedAt, "changes": changes}})
}

// GET /api/v1/feed-events/:id/changes — «было → стало» для окна «Детали».
func (h *FeedEventHandler) Changes(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID события")
		return
	}
	changes, err := h.svc.EventChanges(c.Request.Context(), id, userID, roleID)
	if err != nil {
		if errors.Is(err, services.ErrFeedEventNotFound) {
			notFound(c, NotFoundCode, "Событие не найдено")
		} else if !writeFeedResourceError(c, err) {
			internalError(c, "Не удалось загрузить изменения")
		}
		return
	}
	if changes == nil {
		changes = []services.FeedChange{}
	}
	c.JSON(http.StatusOK, gin.H{"changes": changes})
}

// GET /api/v1/feed-events
func (h *FeedEventHandler) List(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	page, size := normalizedPageAndSize(c)
	limit, offset := size, offsetFromPage(page, size)

	status := c.DefaultQuery("status", "")

	events, err := h.svc.List(c.Request.Context(), userID, roleID, status, limit, offset)
	if err != nil {
		internalError(c, "Не удалось загрузить события")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": events, "total": len(events)})
}

// POST /api/v1/feed-events/:id/approve
func (h *FeedEventHandler) Approve(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !canReviewFeedEvents(roleID) {
		forbidden(c, "Недостаточно прав для одобрения запросов")
		return
	}

	reviewerID, _ := getUserAndRole(c)
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID события")
		return
	}

	var req approveFeedEventRequest
	_ = c.ShouldBindJSON(&req) // тело необязательно

	event, err := h.svc.ApproveWith(c.Request.Context(), id, reviewerID, services.FeedReviewOptions{Rev: req.Rev, Force: req.Force})
	if err != nil {
		var conflictErr *services.FeedConflictError
		switch {
		case errors.As(err, &conflictErr):
			writeErrorWithDetails(c, http.StatusConflict, "FEED_FIELDS_CHANGED", "Не одобрено: "+conflictErr.Error(), conflictErr.Fields)
		case errors.Is(err, services.ErrFeedEventStale):
			conflict(c, "FEED_EVENT_STALE", feedStaleMessage)
		case errors.Is(err, services.ErrFeedEventNotFound):
			notFound(c, NotFoundCode, "Событие не найдено")
		case errors.Is(err, services.ErrFeedEventAlreadyResolved):
			conflict(c, ConflictCode, "Запрос уже обработан")
		default:
			// Текст ошибки уже человекочитаемый (см. translateFeedApplyError) —
			// отдаём его админу, иначе в Ленте видно только «с ошибкой».
			internalError(c, "Не удалось одобрить запрос — "+err.Error())
		}
		return
	}
	c.JSON(http.StatusOK, event)
}

// POST /api/v1/feed-events/:id/reject
func (h *FeedEventHandler) Reject(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !canReviewFeedEvents(roleID) {
		forbidden(c, "Недостаточно прав для отклонения запросов")
		return
	}

	reviewerID, _ := getUserAndRole(c)
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID события")
		return
	}

	var req rejectFeedEventRequest
	_ = c.ShouldBindJSON(&req)

	event, err := h.svc.RejectWith(c.Request.Context(), id, reviewerID, req.Reason, services.FeedReviewOptions{Rev: req.Rev})
	if err != nil {
		switch {
		case errors.Is(err, services.ErrFeedEventStale):
			conflict(c, "FEED_EVENT_STALE", feedStaleMessage)
		case errors.Is(err, services.ErrFeedEventNotFound):
			notFound(c, NotFoundCode, "Событие не найдено")
		case errors.Is(err, services.ErrFeedEventAlreadyResolved):
			conflict(c, ConflictCode, "Запрос уже обработан")
		default:
			internalError(c, "Не удалось отклонить запрос: "+err.Error())
		}
		return
	}
	c.JSON(http.StatusOK, event)
}
