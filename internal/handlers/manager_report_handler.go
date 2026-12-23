package handlers

import (
	"errors"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/repositories"
)

// ManagerReportHandler — личные отчёты сотрудников: редактируемые таблицы
// внутри CRM вместо Excel на Яндекс.Диске (ТЗ 04.07.2026, п.3).
// У сотрудника может быть несколько именованных отчётов; руководитель/КК
// выбирают, какой именно отчёт сотрудника открыть.
type ManagerReportHandler struct {
	repo *repositories.ManagerReportRepository
}

func NewManagerReportHandler(repo *repositories.ManagerReportRepository) *ManagerReportHandler {
	return &ManagerReportHandler{repo: repo}
}

// defaultReportContent — стартовая структура таблицы: те же колонки, что
// менеджеры вели в Excel (дата, имя, телефон, комментарий, тип визы).
var defaultReportContent = json.RawMessage(`{
	"columns": ["Дата", "Имя", "Телефон", "Тип визы", "Комментарий"],
	"rows": []
}`)

const (
	maxReportContentBytes = 2 << 20
	maxReportTitleLen     = 120
	defaultReportTitle    = "Новый отчёт"
)

// normalizeTitle приводит имя отчёта к безопасному виду: без пустых строк и
// без «простыни» вместо названия.
func normalizeTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if title == "" {
		return defaultReportTitle
	}
	if len([]rune(title)) > maxReportTitleLen {
		title = string([]rune(title)[:maxReportTitleLen])
	}
	return title
}

// validateContent проверяет размер и валидность JSON таблицы.
func validateContent(c *gin.Context, content json.RawMessage) bool {
	if len(content) > maxReportContentBytes {
		badRequest(c, "Report is too large")
		return false
	}
	if !json.Valid(content) {
		badRequest(c, "Invalid content JSON")
		return false
	}
	return true
}

// ListMy — GET /reports/table/my: мои отчёты (без содержимого).
func (h *ManagerReportHandler) ListMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reports, err := h.repo.ListByUser(c.Request.Context(), userID)
	if err != nil {
		internalError(c, "Failed to load reports")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": reports, "count": len(reports)})
}

type createReportRequest struct {
	Title   string          `json:"title"`
	Content json.RawMessage `json:"content"`
}

// CreateMy — POST /reports/table/my: завести новый отчёт с названием.
func (h *ManagerReportHandler) CreateMy(c *gin.Context) {
	// свои отчёты ведут все бизнес-роли, включая контроль качества (read-only
	// роль в остальной системе) — ТЗ п.3
	userID, _ := getUserAndRole(c)
	var req createReportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	content := req.Content
	if len(content) == 0 {
		content = defaultReportContent
	}
	if !validateContent(c, content) {
		return
	}
	rep, err := h.repo.Create(c.Request.Context(), userID, normalizeTitle(req.Title), content)
	if err != nil {
		internalError(c, "Failed to create report")
		return
	}
	c.JSON(http.StatusCreated, rep)
}

// GetMy — GET /reports/table/my/:id: один мой отчёт с содержимым.
//
// Открытие отчёта поднимает его в начало списка: «что последним открыто, то и
// становится первым» (обратная связь заказчика 17.09.2026). Порядок применяется
// при следующей загрузке списка, чтобы вкладки не прыгали под курсором прямо
// во время переключения между отчётами.
func (h *ManagerReportHandler) GetMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	rep, ok := h.loadOwned(c, userID)
	if !ok {
		return
	}
	if _, err := h.repo.MoveToFront(c.Request.Context(), rep.ID, userID); err != nil {
		// Порядок вкладок — не повод не отдать отчёт.
		log.Printf("[reports][my][open] failed to move report to front: report_id=%d user_id=%d err=%v", rep.ID, userID, err)
	}
	c.JSON(http.StatusOK, rep)
}

type reorderReportsRequest struct {
	IDs []int `json:"ids"`
}

// ReorderMy — PUT /reports/table/my/order: порядок вкладок «Мои отчёты».
// Тело — массив id в нужном порядке. Чужие отчёты в запросе игнорируются.
func (h *ManagerReportHandler) ReorderMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	var req reorderReportsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if len(req.IDs) == 0 {
		badRequest(c, "Пустой список отчётов")
		return
	}
	seen := make(map[int]struct{}, len(req.IDs))
	for _, id := range req.IDs {
		if id <= 0 {
			badRequest(c, "Некорректный ID отчёта")
			return
		}
		if _, dup := seen[id]; dup {
			badRequest(c, "Повторяющийся ID отчёта")
			return
		}
		seen[id] = struct{}{}
	}
	if err := h.repo.Reorder(c.Request.Context(), userID, req.IDs); err != nil {
		internalError(c, "Failed to reorder reports")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type saveReportRequest struct {
	Title   string          `json:"title"`
	Content json.RawMessage `json:"content" binding:"required"`
}

// SaveMy — PUT /reports/table/my/:id: сохранить свой отчёт (таблицу и название).
func (h *ManagerReportHandler) SaveMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	var req saveReportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if !validateContent(c, req.Content) {
		return
	}
	// пустое title в запросе не должно затирать название: берём текущее
	title := strings.TrimSpace(req.Title)
	if title == "" {
		existing, err := h.repo.GetByID(c.Request.Context(), reportID)
		if err != nil {
			internalError(c, "Failed to save report")
			return
		}
		if existing == nil || existing.UserID != userID {
			notFound(c, NotFoundCode, "Отчёт не найден")
			return
		}
		title = existing.Title
	}
	updated, err := h.repo.Update(c.Request.Context(), reportID, userID, normalizeTitle(title), req.Content)
	if err != nil {
		internalError(c, "Failed to save report")
		return
	}
	if !updated {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type appendRowsRequest struct {
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// AppendRowsMy — POST /reports/table/my/:id/append-rows: дописать строки в
// конец своего листа (перенос/копирование выделенных строк на другой лист,
// например «Отмена»). Столбцы сопоставляются по названию.
func (h *ManagerReportHandler) AppendRowsMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	var req appendRowsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if len(req.Rows) == 0 {
		badRequest(c, "Не выбраны строки")
		return
	}
	if len(req.Rows) > 5000 || len(req.Columns) > 200 {
		badRequest(c, "Слишком много строк за раз")
		return
	}
	updated, err := h.repo.AppendRows(c.Request.Context(), reportID, userID, req.Columns, req.Rows)
	switch {
	case errors.Is(err, repositories.ErrReportNotTable):
		badRequest(c, "Этот лист — блокнот, строки можно переносить только в таблицу")
		return
	case errors.Is(err, repositories.ErrReportTooLarge):
		badRequest(c, "Лист получится слишком большим — перенесите строки в другой лист")
		return
	case err != nil:
		internalError(c, "Failed to append rows")
		return
	case !updated:
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "appended": len(req.Rows)})
}

// DeleteMy — DELETE /reports/table/my/:id: удалить свой отчёт.
func (h *ManagerReportHandler) DeleteMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	deleted, err := h.repo.Delete(c.Request.Context(), reportID, userID)
	if err != nil {
		internalError(c, "Failed to delete report")
		return
	}
	if !deleted {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// ListMyTrash — GET /reports/table/my/trash: мои отчёты в корзине.
func (h *ManagerReportHandler) ListMyTrash(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reports, err := h.repo.ListDeletedByUser(c.Request.Context(), userID)
	if err != nil {
		internalError(c, "Failed to load trash")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": reports, "count": len(reports)})
}

// RestoreMy — POST /reports/table/my/:id/restore: восстановить свой отчёт.
func (h *ManagerReportHandler) RestoreMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	restored, err := h.repo.Restore(c.Request.Context(), reportID, userID)
	if err != nil {
		internalError(c, "Failed to restore report")
		return
	}
	if !restored {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// PurgeMy — DELETE /reports/table/my/:id/purge: удалить свой отчёт из корзины навсегда.
func (h *ManagerReportHandler) PurgeMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	purged, err := h.repo.Purge(c.Request.Context(), reportID, userID)
	if err != nil {
		internalError(c, "Failed to purge report")
		return
	}
	if !purged {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// team — чьи отчёты видит сотрудник на «Отчётах сотрудников»: админ и ОКК —
// всех; руководство — сотрудников своего филиала, без других руководителей (ТЗ
// «Доработки Ziperion» п.7); визовый отдел — коллег своего отдела, с правом
// редактировать (замечание 30.11.2026). ok=false — никого.
func (h *ManagerReportHandler) team(c *gin.Context) (repositories.ManagerReportScope, bool) {
	userID, roleID := getUserAndRole(c)
	none := repositories.ManagerReportScope{}
	switch {
	case roleID == authz.RoleManagement:
		_, branch, _, err := h.repo.UserReportInfo(c.Request.Context(), userID)
		if err != nil || branch == 0 {
			return none, false
		}
		return repositories.ManagerReportScope{BranchID: branch, HideManagers: true}, true
	case authz.CanViewAllBusinessData(roleID):
		return none, true
	case roleID == authz.RoleVisa:
		dept, _, _, err := h.repo.UserReportInfo(c.Request.Context(), userID)
		if err != nil || dept == 0 {
			return none, false
		}
		return repositories.ManagerReportScope{DepartmentID: dept}, true
	}
	return none, false
}

// inTeam — отчёты сотрудника ownerID входят в область team.
func (h *ManagerReportHandler) inTeam(c *gin.Context, team repositories.ManagerReportScope, ownerID int) bool {
	if team == (repositories.ManagerReportScope{}) {
		return true
	}
	if userID, _ := getUserAndRole(c); userID == ownerID {
		return true
	}
	dept, branch, role, err := h.repo.UserReportInfo(c.Request.Context(), ownerID)
	if err != nil || role == 0 {
		return false
	}
	if team.DepartmentID != 0 && dept != team.DepartmentID {
		return false
	}
	if team.BranchID != 0 && branch != team.BranchID {
		return false
	}
	return !team.HideManagers || !authz.IsFullAccess(role)
}

// List — GET /reports/table: сотрудники, которые ведут отчёты
// (руководство/админ/КК: кто, сколько отчётов, когда обновлял; визовый
// отдел — только коллеги по отделу).
func (h *ManagerReportHandler) List(c *gin.Context) {
	team, ok := h.team(c)
	if !ok {
		forbidden(c, "Forbidden")
		return
	}
	owners, err := h.repo.ListOwnersInScope(c.Request.Context(), team)
	if err != nil {
		internalError(c, "Failed to list reports")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": owners, "count": len(owners)})
}

// ListByUser — GET /reports/table/user/:id: отчёты сотрудника без содержимого
// (руководство/админ/КК выбирают, какой открыть).
func (h *ManagerReportHandler) ListByUser(c *gin.Context) {
	team, ok := h.team(c)
	if !ok {
		forbidden(c, "Forbidden")
		return
	}
	targetID, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetID <= 0 {
		badRequest(c, "Invalid user id")
		return
	}
	if !h.inTeam(c, team, targetID) {
		forbidden(c, "Forbidden")
		return
	}
	reports, err := h.repo.ListByUser(c.Request.Context(), targetID)
	if err != nil {
		internalError(c, "Failed to load reports")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": reports, "count": len(reports)})
}

// GetReport — GET /reports/table/report/:id: любой отчёт с содержимым
// (руководство/админ/КК, только просмотр).
func (h *ManagerReportHandler) GetReport(c *gin.Context) {
	team, ok := h.team(c)
	if !ok {
		forbidden(c, "Forbidden")
		return
	}
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	rep, err := h.loadReport(c, reportID)
	if err != nil {
		internalError(c, "Failed to load report")
		return
	}
	if rep == nil || !h.inTeam(c, team, rep.UserID) {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, rep)
}

// SaveReport — PUT /reports/table/report/:id: админ правит ЛЮБОЙ отчёт
// сотрудника (обратная связь 20.07.2026), визовый отдел — отчёты коллег по
// отделу (замечание 30.11.2026).
func (h *ManagerReportHandler) SaveReport(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	if !authz.CanManageSystem(roleID) {
		team, ok := h.team(c)
		if !ok || team.DepartmentID == 0 {
			forbidden(c, "Forbidden")
			return
		}
		existing, err := h.repo.GetByID(c.Request.Context(), reportID)
		if err != nil {
			internalError(c, "Failed to save report")
			return
		}
		if existing == nil || !h.inTeam(c, team, existing.UserID) {
			notFound(c, NotFoundCode, "Отчёт не найден")
			return
		}
	}
	var req saveReportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if !validateContent(c, req.Content) {
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		existing, err := h.repo.GetByID(c.Request.Context(), reportID)
		if err != nil {
			internalError(c, "Failed to save report")
			return
		}
		if existing == nil {
			notFound(c, NotFoundCode, "Отчёт не найден")
			return
		}
		title = existing.Title
	}
	updated, err := h.repo.UpdateByID(c.Request.Context(), reportID, normalizeTitle(title), req.Content)
	if err != nil {
		internalError(c, "Failed to save report")
		return
	}
	if !updated {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// DeleteReport — DELETE /reports/table/report/:id: админ удаляет любой отчёт.
func (h *ManagerReportHandler) DeleteReport(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !authz.CanManageSystem(roleID) {
		forbidden(c, "Forbidden")
		return
	}
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	adminID, _ := getUserAndRole(c)
	deleted, err := h.repo.DeleteByID(c.Request.Context(), reportID, adminID)
	if err != nil {
		internalError(c, "Failed to delete report")
		return
	}
	if !deleted {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// ListTrash — GET /reports/table/trash: корзина для админа (все удалённые отчёты).
func (h *ManagerReportHandler) ListTrash(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !authz.CanManageSystem(roleID) {
		forbidden(c, "Forbidden")
		return
	}
	reports, err := h.repo.ListAllDeleted(c.Request.Context())
	if err != nil {
		internalError(c, "Failed to load trash")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": reports, "count": len(reports)})
}

// RestoreReport — POST /reports/table/report/:id/restore: админ восстанавливает любой отчёт.
func (h *ManagerReportHandler) RestoreReport(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !authz.CanManageSystem(roleID) {
		forbidden(c, "Forbidden")
		return
	}
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	restored, err := h.repo.RestoreByID(c.Request.Context(), reportID)
	if err != nil {
		internalError(c, "Failed to restore report")
		return
	}
	if !restored {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// PurgeReport — DELETE /reports/table/report/:id/purge: админ удаляет любой отчёт из корзины навсегда.
func (h *ManagerReportHandler) PurgeReport(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !authz.CanManageSystem(roleID) {
		forbidden(c, "Forbidden")
		return
	}
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	purged, err := h.repo.PurgeByID(c.Request.Context(), reportID)
	if err != nil {
		internalError(c, "Failed to purge report")
		return
	}
	if !purged {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// ExportReport — GET /reports/table/report/:id/export: выгрузка отчёта в xlsx.
// Доступно тем, кто видит чужие отчёты (админ/руководство/КК).
func (h *ManagerReportHandler) ExportReport(c *gin.Context) {
	team, ok := h.team(c)
	if !ok {
		forbidden(c, "Forbidden")
		return
	}
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	rep, err := h.loadReport(c, reportID)
	if err != nil {
		internalError(c, "Failed to load report")
		return
	}
	if rep == nil || !h.inTeam(c, team, rep.UserID) {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	writeReportXLSX(c, rep)
}

// ExportMy — GET /reports/table/my/:id/export: свой отчёт в Excel (и из своей
// корзины с ?trash=1).
func (h *ManagerReportHandler) ExportMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	rep, ok := h.loadOwned(c, userID)
	if !ok {
		return
	}
	writeReportXLSX(c, rep)
}

func writeReportXLSX(c *gin.Context, rep *repositories.ManagerReport) {
	var content struct {
		Columns []string   `json:"columns"`
		Rows    [][]string `json:"rows"`
	}
	if len(rep.Content) > 0 {
		_ = json.Unmarshal(rep.Content, &content)
	}
	data, err := buildSimpleXLSX(rep.Title, content.Columns, content.Rows)
	if err != nil {
		internalError(c, "Failed to build xlsx")
		return
	}

	fileName := sanitizeReportFileName(rep.Title) + ".xlsx"
	c.Header("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	c.Header("Content-Disposition", "attachment; filename=\""+fileName+"\"")
	c.Data(http.StatusOK, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data)
}

// sanitizeReportFileName приводит название отчёта к безопасному имени файла.
func sanitizeReportFileName(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "report"
	}
	title = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		if r < 0x20 {
			return '_'
		}
		return r
	}, title)
	runes := []rune(title)
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return string(runes)
}

// loadReport — отчёт по id; ?trash=1 — отчёт из корзины (открыть/скачать, не
// восстанавливая; замечания 13.11.2026).
func (h *ManagerReportHandler) loadReport(c *gin.Context, id int) (*repositories.ManagerReport, error) {
	if c.Query("trash") == "1" {
		return h.repo.GetByIDInTrash(c.Request.Context(), id)
	}
	return h.repo.GetByID(c.Request.Context(), id)
}

func parseReportID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Invalid report id")
		return 0, false
	}
	return id, true
}

// loadOwned читает отчёт и убеждается, что он принадлежит userID: чужой отчёт
// на своём эндпоинте неотличим от несуществующего.
func (h *ManagerReportHandler) loadOwned(c *gin.Context, userID int) (*repositories.ManagerReport, bool) {
	reportID, ok := parseReportID(c)
	if !ok {
		return nil, false
	}
	rep, err := h.loadReport(c, reportID)
	if err != nil {
		internalError(c, "Failed to load report")
		return nil, false
	}
	if rep == nil || rep.UserID != userID {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return nil, false
	}
	return rep, true
}

// Search — GET /reports/table/search?q= : поиск по названию отчётов сотрудников
// и тексту внутри (ТЗ «доработки CRM КУБ», п.12). Тем же, кто видит отчёты
// всех сотрудников: руководство, админ, ОКК.
func (h *ManagerReportHandler) Search(c *gin.Context) {
	team, ok := h.team(c)
	if !ok {
		forbidden(c, "Forbidden")
		return
	}
	items, err := h.repo.SearchInScope(c.Request.Context(), c.Query("q"), 100, team)
	if err != nil {
		internalError(c, "Failed to search reports")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "count": len(items)})
}

// ShareReport — POST /reports/table/report/:id/share {user_id, mode}: админ
// копирует (mode=copy) или передаёт (mode=move) отчёт любого сотрудника
// другому сотруднику (обмен отчётами, 21.12.2026).
func (h *ManagerReportHandler) ShareReport(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if !authz.CanManageSystem(roleID) {
		forbidden(c, "Копировать и передавать отчёты может только администратор")
		return
	}
	reportID, ok := parseReportID(c)
	if !ok {
		return
	}
	var req struct {
		UserID int    `json:"user_id"`
		Mode   string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.UserID <= 0 || (req.Mode != "copy" && req.Mode != "move") {
		badRequest(c, "Укажите сотрудника и действие")
		return
	}
	ctx := c.Request.Context()
	rep, err := h.repo.GetByID(ctx, reportID)
	if err != nil {
		internalError(c, "Не удалось загрузить отчёт")
		return
	}
	if rep == nil {
		notFound(c, NotFoundCode, "Отчёт не найден")
		return
	}
	name, err := h.repo.ActiveUserName(ctx, req.UserID)
	if err != nil {
		internalError(c, "Не удалось найти сотрудника")
		return
	}
	if name == "" {
		badRequest(c, "Сотрудник не найден или заблокирован")
		return
	}
	if req.Mode == "move" {
		if rep.UserID == req.UserID {
			badRequest(c, "Отчёт уже у этого сотрудника")
			return
		}
		moved, err := h.repo.TransferTo(ctx, reportID, req.UserID)
		if err != nil {
			internalError(c, "Не удалось передать отчёт")
			return
		}
		if !moved {
			notFound(c, NotFoundCode, "Отчёт не найден")
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "report_id": reportID, "user_name": name})
		return
	}
	title := rep.Title
	if rep.UserID == req.UserID {
		title = normalizeTitle(title + " (копия)")
	}
	created, err := h.repo.Create(ctx, req.UserID, title, rep.Content)
	if err != nil {
		internalError(c, "Не удалось скопировать отчёт")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "report_id": created.ID, "user_name": name})
}
