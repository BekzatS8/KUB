package handlers

import (
	"database/sql"
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/services"
)

// Массовые действия с лидами — только администратор (ТЗ «Доработки Ziperion»
// п.2, 23.12.2026): перенести на этап или в воронку, в отказ, в корзину,
// передать менеджеру, забрать себе; отказники и корзина — вернуть в общий
// список на этап «Новые»; корзина — удалить окончательно, очистить. Архив
// завершённых дел и оформленные в сделку лиды эти действия не затрагивают.
//
// Каждое действие идёт через те же методы, что и для одного лида: права,
// история и уведомления остаются прежними.

type leadBulkRequest struct {
	IDs      []int  `json:"ids"`
	Action   string `json:"action"` // move_funnel, move_stage, reject, delete, restore, purge, take, assign
	FunnelID int    `json:"funnel_id"`
	StageID  int    `json:"stage_id"`
	UserID   int    `json:"user_id"`
}

type leadBulkFailure struct {
	ID     int    `json:"id"`
	Reason string `json:"reason"`
}

const leadBulkMax = 500

type LeadBulkHandler struct {
	leads   *services.LeadService
	funnels *services.FunnelService
	db      *sql.DB
}

func NewLeadBulkHandler(lh *LeadHandler, fh *FunnelHandler, db *sql.DB) *LeadBulkHandler {
	h := &LeadBulkHandler{db: db}
	if lh != nil {
		h.leads, _ = lh.Service.(*services.LeadService)
	}
	if fh != nil {
		h.funnels = fh.service
	}
	return h
}

func leadBulkReason(err error) string {
	switch {
	case errors.Is(err, services.ErrForbidden):
		return "нет прав на этот лид"
	case errors.Is(err, services.ErrReadOnly):
		return "лид только для просмотра"
	case errors.Is(err, services.ErrLeadClosed):
		return "оформлен в сделку или в архиве"
	case errors.Is(err, services.ErrLeadNotFound), errors.Is(err, services.ErrNotFound):
		return "лид не найден"
	}
	return "не удалось"
}

// Bulk — POST /leads/bulk.
func (h *LeadBulkHandler) Bulk(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if h.leads == nil {
		internalError(c, "Массовые действия недоступны")
		return
	}
	var req leadBulkRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		badRequest(c, "Не выбрано ни одного лида")
		return
	}
	if len(req.IDs) > leadBulkMax {
		badRequest(c, "За раз можно обработать не больше 500 лидов")
		return
	}
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Массовые действия доступны только администратору")
		return
	}

	var do func(id int) error
	switch req.Action {
	case "move_funnel":
		if req.FunnelID <= 0 || h.funnels == nil {
			badRequest(c, "Выберите воронку")
			return
		}
		do = func(id int) error {
			// Лид уже в этой воронке — только этап, без захода на первый.
			if req.StageID <= 0 || !h.leads.InFunnel(id, req.FunnelID) {
				if err := h.funnels.MoveLeadToFunnel(id, req.FunnelID, userID); err != nil {
					return err
				}
			}
			if req.StageID > 0 {
				return h.leads.MoveToStage(id, req.StageID, userID, roleID)
			}
			return nil
		}
	case "move_stage":
		if req.StageID <= 0 {
			badRequest(c, "Выберите этап")
			return
		}
		do = func(id int) error { return h.leads.MoveToStage(id, req.StageID, userID, roleID) }
	case "reject":
		do = func(id int) error { return h.leads.RejectLead(id, userID, roleID) }
	case "delete":
		do = func(id int) error { return h.leads.Delete(id, userID, roleID) }
	case "restore":
		do = func(id int) error { return h.leads.RestoreLead(id, userID, roleID) }
	case "purge":
		do = func(id int) error { return h.leads.PurgeLead(id, userID, roleID) }
	case "take":
		// «Забрать у других»: ничейный лид — как кнопка «Взять», с ответственным —
		// переназначить на себя.
		do = func(id int) error {
			err := h.leads.TakeLead(id, userID, roleID)
			if errors.Is(err, services.ErrLeadTaken) {
				return h.leads.AssignOwner(id, userID, userID, roleID)
			}
			return err
		}
	case "assign":
		if req.UserID <= 0 {
			badRequest(c, "Выберите менеджера")
			return
		}
		do = func(id int) error { return h.leads.AssignOwner(id, req.UserID, userID, roleID) }
	default:
		badRequest(c, "Неизвестное действие")
		return
	}

	// Лиды в работе и отказники; корзина — отдельно (restore, purge).
	openOnly := req.Action != "restore" && req.Action != "purge"
	done := 0
	failed := []leadBulkFailure{}
	seen := map[int]bool{}
	for _, id := range req.IDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		var err error
		if openOnly {
			err = h.leads.EnsureOpenLead(id)
		}
		if err == nil {
			err = do(id)
		}
		if err != nil {
			log.Printf("[leads-bulk] %s lead=%d: %v", req.Action, id, err)
			failed = append(failed, leadBulkFailure{ID: id, Reason: leadBulkReason(err)})
			continue
		}
		done++
	}
	c.JSON(http.StatusOK, gin.H{"done": done, "failed": failed})
}

// IDs — GET /leads/ids: номера всех лидов по фильтрам списка — «выбрать все
// результаты», включая другие страницы (только админ).
func (h *LeadBulkHandler) IDs(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin || h.leads == nil {
		forbidden(c, "Массовые действия доступны только администратору")
		return
	}
	scope, ok := archiveScopeFromQuery(c)
	if !ok {
		badRequest(c, "Invalid archive filter")
		return
	}
	filter, err := leadListFilterFromQuery(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	ids, err := h.leads.ListIDs(roleID, filter, scope)
	if err != nil {
		log.Printf("[leads-ids] %v", err)
		internalError(c, "Не удалось выбрать лиды")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ids": ids, "count": len(ids)})
}

// EmptyTrash — DELETE /leads/trash: удалить навсегда все лиды из корзины
// (только админ).
func (h *LeadBulkHandler) EmptyTrash(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin || h.leads == nil || h.db == nil {
		forbidden(c, "Очистить корзину может только администратор")
		return
	}
	rows, err := h.db.QueryContext(c.Request.Context(), `SELECT id FROM leads WHERE deleted_at IS NOT NULL AND merged_into_id IS NULL ORDER BY id`)
	if err != nil {
		internalError(c, "Не удалось очистить корзину")
		return
	}
	var ids []int
	for rows.Next() {
		var id int
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	done, failed := 0, 0
	for _, id := range ids {
		if err := h.leads.PurgeLead(id, userID, roleID); err != nil {
			log.Printf("[leads-trash] purge lead=%d: %v", id, err)
			failed++
			continue
		}
		done++
	}
	c.JSON(http.StatusOK, gin.H{"deleted": done, "failed": failed})
}
