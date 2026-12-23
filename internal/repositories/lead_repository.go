package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"turcompany/internal/models"
)

// resolveAutoLeadOwner returns the preferred owner_id for an auto-created lead.
// Returns 0 (no owner) when no preferred owner is provided; the caller is
// responsible for using NULLIF($n, 0) in the INSERT so the column stays NULL.
func resolveAutoLeadOwner(_ context.Context, _ *sql.DB, preferred int) (int, error) {
	return preferred, nil
}

type LeadRepository struct {
	db *sql.DB
}

type LeadListFilter struct {
	Query        string
	Status       string
	StatusGroup  string
	SortBy       string
	Order        string
	BranchID     *int
	DepartmentID *int
	Source       string
	// ScopeUserID, when set alongside DepartmentID, widens the department filter so
	// the owner still sees their own NULL-department leads (fail-closed for peers).
	ScopeUserID *int
	// IncludeNullBranch, when true alongside BranchID, also matches leads with no
	// branch (branch_id IS NULL) — «общий пул» (напр. Instagram-канал без филиала),
	// который виден всем филиалам (обратная связь заказчика 22.08.2026).
	IncludeNullBranch bool
	// HidePrivateDepartments прячет лиды закрытых отделов (departments.is_private):
	// выделенная линия жалоб и претензий ОКК не должна попадать в общий пул
	// филиалов. ViewerDepartmentID — отдел смотрящего: свой закрытый отдел он
	// видит (обратная связь заказчика 18.09.2026).
	HidePrivateDepartments bool
	ViewerDepartmentID     *int
	// OperatorUserID — список для оператора колл-центра (ТЗ «доработки CRM
	// КУБ», п.5): новые нераспределённые лиды (ещё не переданные в продажи),
	// свои и переданные им самим (только просмотр).
	OperatorUserID *int
	// NoDeal — только лиды без сделки: разовая услуга без договора; в архиве
	// «Лидов» их показываем отдельным блоком (замечание 21.12.2026).
	NoDeal bool
	// FunnelID — лиды одной воронки (список лидов у админа, 21.12.2026).
	FunnelID int
	// StageID — лиды одного этапа.
	StageID int
	// Sources — каналы лида, как на доске (ТЗ «Доработки Ziperion» п.1): список
	// показывает ту же выборку, что канбан.
	Sources []string
	// OwnerScope — область «Мои лиды / Новые»: mine — свои и ничьи, own — только
	// свои, new — ничьи; ViewerID — кто смотрит. OwnerID — лиды сотрудника.
	OwnerScope string
	ViewerID   int
	OwnerID    int
}

// privateDepartmentWhere собирает условие «лид не принадлежит чужому закрытому
// отделу». Общая формулировка для списка лидов и для канбана, чтобы правило не
// разъехалось между экранами.
// idx — номер следующего плейсхолдера ($idx); возвращается сдвинутым, потому
// что нумерация у вызывающих начинается не всегда с единицы.
func privateDepartmentWhere(alias string, viewerDepartmentID *int, args *[]any, idx int) (string, int) {
	col := "department_id"
	if alias != "" {
		col = alias + ".department_id"
	}
	parts := []string{col + " IS NULL"}
	if viewerDepartmentID != nil {
		*args = append(*args, *viewerDepartmentID)
		parts = append(parts, fmt.Sprintf("%s = $%d", col, idx))
		idx++
	}
	parts = append(parts, fmt.Sprintf(
		"NOT EXISTS (SELECT 1 FROM departments pd WHERE pd.id = %s AND COALESCE(pd.is_private, FALSE))", col))
	return "(" + strings.Join(parts, " OR ") + ")", idx
}

type ArchiveScope string

const (
	ArchiveScopeActiveOnly   ArchiveScope = "active"
	ArchiveScopeArchivedOnly ArchiveScope = "archived"
	ArchiveScopeAll          ArchiveScope = "all"
	// ArchiveScopeDeleted — корзина (ТЗ 04.07.2026, п.7.1): мягко удалённые
	// записи; во всех остальных scope удалённые скрыты.
	ArchiveScopeDeleted ArchiveScope = "deleted"
)

type leadRowScanner interface {
	Scan(dest ...any) error
}

func NewLeadRepository(db *sql.DB) *LeadRepository {
	if db == nil {
		log.Fatalf("received nil database connection")
	}
	return &LeadRepository{db: db}
}

func normalizeLeadStatus(status sql.NullString) string {
	if status.Valid && status.String != "" {
		return status.String
	}
	return "new"
}

func scanLead(scanner leadRowScanner) (*models.Leads, error) {
	lead := &models.Leads{}
	var description sql.NullString
	var phone sql.NullString
	var source sql.NullString
	var ownerID sql.NullInt64
	var branchID sql.NullInt64
	var branchName sql.NullString
	var departmentID sql.NullInt64
	var funnelID sql.NullInt64
	var stageID sql.NullInt64
	var status sql.NullString
	var isArchived bool
	var archivedAt sql.NullTime
	var archivedBy sql.NullInt64
	var archiveReason sql.NullString

	if err := scanner.Scan(
		&lead.ID,
		&lead.Title,
		&description,
		&phone,
		&source,
		&lead.CreatedAt,
		&ownerID,
		&branchID,
		&branchName,
		&departmentID,
		&funnelID,
		&stageID,
		&status,
		&isArchived,
		&archivedAt,
		&archivedBy,
		&archiveReason,
	); err != nil {
		return nil, err
	}

	lead.Description = stringFromNull(description)
	lead.Phone = stringFromNull(phone)
	lead.Source = stringFromNull(source)
	if ownerID.Valid {
		lead.OwnerID = int(ownerID.Int64)
	}
	if branchID.Valid {
		v := int(branchID.Int64)
		lead.BranchID = &v
	}
	if branchName.Valid {
		lead.BranchName = branchName.String
	}
	if departmentID.Valid {
		v := int(departmentID.Int64)
		lead.DepartmentID = &v
	}
	if funnelID.Valid {
		v := int(funnelID.Int64)
		lead.FunnelID = &v
	}
	if stageID.Valid {
		v := int(stageID.Int64)
		lead.StageID = &v
	}
	lead.Status = normalizeLeadStatus(status)
	lead.IsArchived = isArchived
	if archivedAt.Valid {
		archived := archivedAt.Time
		lead.ArchivedAt = &archived
	}
	if archivedBy.Valid {
		by := int(archivedBy.Int64)
		lead.ArchivedBy = &by
	}
	lead.ArchiveReason = stringFromNull(archiveReason)
	return lead, nil
}

func leadArchiveWhere(scope ArchiveScope) string {
	switch scope {
	case ArchiveScopeArchivedOnly:
		return "is_archived = TRUE AND deleted_at IS NULL"
	case ArchiveScopeAll:
		return "deleted_at IS NULL"
	case ArchiveScopeDeleted:
		// Влитый в другой лид — не удалённый: его карточка живёт в основном лиде,
		// и восстанавливать дубль из корзины нельзя.
		return "deleted_at IS NOT NULL AND merged_into_id IS NULL"
	default:
		return "is_archived = FALSE AND deleted_at IS NULL"
	}
}

// Создание лида с возвратом ID + created_at из БД
func (r *LeadRepository) Create(lead *models.Leads) (int64, error) {
	const query = `
		INSERT INTO leads (title, description, phone, source, owner_id, branch_id, funnel_id, stage_id, status, department_id)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7,
			COALESCE($9,
				(SELECT fs.id FROM funnel_stages fs
				 WHERE fs.funnel_id = $7 AND fs.is_active = TRUE
				 ORDER BY fs.position ASC, fs.id ASC LIMIT 1)
			),
			$8,
			COALESCE(
				(SELECT f.department_id FROM funnels f WHERE f.id = $7),
				(SELECT u.department_id FROM users u WHERE u.id = $5)
			)
		)
		RETURNING id, created_at
	`

	var id int64
	err := r.db.QueryRow(
		query,
		lead.Title,
		lead.Description,
		lead.Phone,
		lead.Source,
		lead.OwnerID,
		lead.BranchID,
		lead.FunnelID,
		lead.Status,
		lead.StageID,
	).Scan(&id, &lead.CreatedAt)
	if err != nil {
		return 0, fmt.Errorf("create lead: %w", err)
	}
	return id, nil
}

// Обновление лида БЕЗ изменения created_at
func (r *LeadRepository) Update(lead *models.Leads) error {
	const query = `
		UPDATE leads
		SET title = $1,
		    description = $2,
		    phone = NULLIF($3, ''),
		    source = NULLIF($4, ''),
		    owner_id = $5,
		    branch_id = $6,
		    status = $7
		WHERE id = $8
	`
	_, err := r.db.Exec(
		query,
		lead.Title,
		lead.Description,
		lead.Phone,
		lead.Source,
		lead.OwnerID,
		lead.BranchID,
		lead.Status,
		lead.ID,
	)
	if err != nil {
		return fmt.Errorf("update lead: %w", err)
	}
	return nil
}

// GetByID: корректно обрабатывает отсутствие строки
func (r *LeadRepository) GetByID(id int) (*models.Leads, error) {
	return r.GetByIDWithArchiveScope(id, ArchiveScopeActiveOnly)
}

// leadBranchNameSQL — филиал лида для карточки. Лид канала мессенджера,
// который обслуживают несколько филиалов (основной + дополнительные), пока
// его никто не взял — «Общий: Алматы, Шымкент»: иначе менеджеры видели один
// филиал и не брали лид, считая его чужим (замечание 24.11.2026). Взятый лид
// переходит в филиал сотрудника — тогда его филиал.
const leadBranchNameSQL = `COALESCE((
		SELECT 'Общий: ' || string_agg(DISTINCT lbb.name, ', ' ORDER BY lbb.name)
		FROM chats lbc
		JOIN wazzup_channels lbw ON lbw.external_channel_id = lbc.external_channel_id
		JOIN wazzup_channel_branches lbx ON lbx.channel_id = lbw.id
		JOIN branches lbb ON lbb.id = lbw.branch_id OR lbb.id = lbx.branch_id
		WHERE lbc.lead_ref_id = l.id AND l.owner_id IS NULL
	), b.name, '')`

func (r *LeadRepository) GetByIDWithArchiveScope(id int, scope ArchiveScope) (*models.Leads, error) {
	const query = `
		SELECT l.id, l.title, l.description, l.phone, l.source, l.created_at, l.owner_id, l.branch_id, ` + leadBranchNameSQL + `, l.department_id, l.funnel_id, l.stage_id, l.status, l.is_archived, l.archived_at, l.archived_by, l.archive_reason FROM leads l LEFT JOIN branches b ON b.id=l.branch_id
		WHERE l.id = $1 AND %s
	`
	row := r.db.QueryRow(fmt.Sprintf(query, leadArchiveWhere(scope)), id)
	lead, err := scanLead(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get lead by id: %w", err)
	}
	// Мессенджер-диалог лида (Telegram/Instagram): даём фронту external_chat_id,
	// чтобы кнопка «Переписка» открывала переписку без телефона. Отдельным
	// запросом, а не в общий scanLead — он используется и списками.
	if lead != nil {
		lead.MessengerChats = r.leadMessengerChats(id)
		if len(lead.MessengerChats) > 0 {
			lead.MessengerTransport = lead.MessengerChats[0].Transport
			lead.MessengerChatID = lead.MessengerChats[0].ChatID
		}
		// Краткая информация, передача в продажи, воронка/этап (ТЗ п.3).
		r.loadLeadCardExtras(lead)
	}
	return lead, nil
}

// leadMessengerChats — все переписки лида в Wazzup, первая — самая старая.
func (r *LeadRepository) leadMessengerChats(leadID int) []models.LeadMessengerChat {
	rows, err := r.db.Query(`
		SELECT external_transport, external_chat_id FROM (
			SELECT DISTINCT ON (external_transport, external_chat_id)
			       id, COALESCE(external_transport, '') AS external_transport, external_chat_id
			FROM chats
			WHERE lead_ref_id = $1 AND external_provider = 'wazzup'
			  AND COALESCE(external_chat_id, '') <> ''
			ORDER BY external_transport, external_chat_id, id
		) x ORDER BY id`, leadID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []models.LeadMessengerChat
	for rows.Next() {
		var c models.LeadMessengerChat
		if rows.Scan(&c.Transport, &c.ChatID) == nil {
			c.Transport, c.ChatID = strings.TrimSpace(c.Transport), strings.TrimSpace(c.ChatID)
			out = append(out, c)
		}
	}
	return out
}

// MergedInto — куда влит объединённый лид (по цепочке объединений); 0 — лид
// не объединялся. Старые ссылки на него ведут на основной лид.
func (r *LeadRepository) MergedInto(id int) int {
	cur := id
	for i := 0; i < 5; i++ {
		var next sql.NullInt64
		err := r.db.QueryRow(`SELECT merged_into_id FROM leads WHERE id = $1 AND deleted_at IS NOT NULL`, cur).Scan(&next)
		if err != nil || !next.Valid || int(next.Int64) == cur {
			break
		}
		cur = int(next.Int64)
	}
	if cur == id {
		return 0
	}
	return cur
}

// Delete мягко удаляет лид в корзину (ТЗ 04.07.2026, п.7.1).
func (r *LeadRepository) Delete(id int) error {
	return r.SoftDelete(id, 0)
}

// SoftDelete помечает лид удалённым; deletedBy — кто удалил (0 = неизвестно).
func (r *LeadRepository) SoftDelete(id, deletedBy int) error {
	const query = `UPDATE leads SET deleted_at = NOW(), deleted_by = NULLIF($2, 0) WHERE id = $1 AND deleted_at IS NULL`
	_, err := r.db.Exec(query, id, deletedBy)
	return err
}

// Restore возвращает лид из корзины.
func (r *LeadRepository) Restore(id int) error {
	const query = `UPDATE leads SET deleted_at = NULL, deleted_by = NULL WHERE id = $1`
	_, err := r.db.Exec(query, id)
	return err
}

// RestoreToNew возвращает лид из корзины или отказа в общий список: этап
// «Новые» своей воронки (или первый рабочий), статус «новый», без
// ответственного (ТЗ «Доработки Ziperion» п.2).
func (r *LeadRepository) RestoreToNew(id int) error {
	const query = `
		UPDATE leads l
		SET deleted_at = NULL, deleted_by = NULL, status = 'new', owner_id = NULL,
		    stage_id = COALESCE((
		        SELECT fs.id FROM funnel_stages fs
		        WHERE fs.funnel_id = l.funnel_id AND fs.is_active AND NOT fs.is_rejection AND fs.type = 'regular'
		        ORDER BY (LOWER(BTRIM(fs.name)) LIKE 'нов%') DESC, fs.position, fs.id
		        LIMIT 1), l.stage_id)
		WHERE l.id = $1
	`
	_, err := r.db.Exec(query, id)
	return err
}

// Purge окончательно удаляет лид (только из корзины).
func (r *LeadRepository) Purge(id int) error {
	const query = `DELETE FROM leads WHERE id = $1 AND deleted_at IS NOT NULL`
	_, err := r.db.Exec(query, id)
	return err
}

func (r *LeadRepository) Archive(id, archivedBy int, reason string) error {
	const query = `
		UPDATE leads
		SET is_archived = TRUE,
		    archived_at = NOW(),
		    archived_by = $2,
		    archive_reason = $3
		WHERE id = $1
	`
	_, err := r.db.Exec(query, id, archivedBy, reason)
	return err
}

func (r *LeadRepository) Unarchive(id int) error {
	const query = `
		UPDATE leads
		SET is_archived = FALSE,
		    archived_at = NULL,
		    archived_by = NULL,
		    archive_reason = NULL
		WHERE id = $1
	`
	_, err := r.db.Exec(query, id)
	return err
}

// ErrLeadStageMismatch is returned when the target stage does not belong to
// the lead's funnel (or the lead/stage does not exist).
var ErrLeadStageMismatch = errors.New("stage does not belong to lead funnel")

// MoveStage moves a lead to another stage of its funnel (kanban drag&drop).
// Managers "разбирают" inbound leads from the board: an unassigned lead always
// adopts the actor as owner, and claimOwner additionally hands over a lead that
// is still parked on somebody else (see LeadService.claimsOwnershipOnMove for
// who may take one over). A lead that has no funnel yet adopts the funnel of
// the target stage. Moving to a "lost" stage marks the lead cancelled (список
// отказников); otherwise a fresh lead becomes in_progress.
// MoveStageAndFunnel принудительно переносит лид в другую воронку на конкретный
// этап — для автоматических правил перехода между воронками (аналог
// DealRepository.MoveStageAndFunnel). Статус и владельца не трогаем.
func (r *LeadRepository) MoveStageAndFunnel(leadID, stageID, funnelID int) error {
	const q = `UPDATE leads SET funnel_id = $2, stage_id = $1 WHERE id = $3`
	res, err := r.db.Exec(q, stageID, funnelID, leadID)
	if err != nil {
		return fmt.Errorf("move lead stage+funnel: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("move lead stage+funnel: %w", err)
	}
	if affected == 0 {
		return ErrLeadStageMismatch
	}
	return nil
}

func (r *LeadRepository) MoveStage(leadID, stageID, actorID int, claimOwner bool) error {
	const q = `
		UPDATE leads l
		SET stage_id = fs.id,
		    funnel_id = fs.funnel_id,
		    owner_id = CASE
		        WHEN $4 AND $3 > 0 THEN $3
		        ELSE COALESCE(l.owner_id, NULLIF($3, 0))
		    END,
		    status = CASE
		        WHEN fs.type = 'lost' THEN 'cancelled'
		        WHEN COALESCE(l.status, 'new') IN ('new', 'cancelled') THEN 'in_progress'
		        ELSE l.status
		    END
		FROM funnel_stages fs
		WHERE l.id = $1
		  AND fs.id = $2
		  AND (l.funnel_id IS NULL OR fs.funnel_id = l.funnel_id)
	`
	res, err := r.db.Exec(q, leadID, stageID, actorID, claimOwner)
	if err != nil {
		return fmt.Errorf("move lead stage: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("move lead stage: %w", err)
	}
	if affected == 0 {
		return ErrLeadStageMismatch
	}
	return nil
}

func (r *LeadRepository) CountLeads() (int, error) {
	var count int
	err := r.db.QueryRow(`SELECT COUNT(*) FROM leads WHERE is_archived = FALSE AND deleted_at IS NULL`).Scan(&count)
	return count, err
}

func (r *LeadRepository) FilterLeads(status string, ownerID int, sortBy, order string, limit, offset int) ([]models.Leads, error) {
	if sortBy == "" {
		sortBy = "created_at"
	}
	if order != "asc" && order != "desc" {
		order = "desc"
	}
	allowed := map[string]bool{"created_at": true, "owner_id": true, "status": true}
	if !allowed[sortBy] {
		sortBy = "created_at"
	}

	query := "SELECT l.id, l.title, l.description, l.phone, l.source, l.created_at, l.owner_id, l.branch_id, " + leadBranchNameSQL + ", l.department_id, l.funnel_id, l.stage_id, l.status, l.is_archived, l.archived_at, l.archived_by, l.archive_reason FROM leads l LEFT JOIN branches b ON b.id=l.branch_id WHERE l.is_archived = FALSE AND l.deleted_at IS NULL"
	args := []interface{}{}
	i := 1

	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", i)
		args = append(args, status)
		i++
	}
	if ownerID > 0 {
		query += fmt.Sprintf(" AND owner_id = $%d", i)
		args = append(args, ownerID)
		i++
	}

	query += fmt.Sprintf(" ORDER BY %s %s LIMIT $%d OFFSET $%d", sortBy, order, i, i+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Leads
	for rows.Next() {
		l, err := scanLead(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, nil
}

func (r *LeadRepository) ListAll(limit, offset int) ([]*models.Leads, error) {
	return r.ListAllWithFilterAndArchiveScope(limit, offset, LeadListFilter{}, ArchiveScopeActiveOnly)
}

func (r *LeadRepository) ListAllWithArchiveScope(limit, offset int, scope ArchiveScope) ([]*models.Leads, error) {
	return r.ListAllWithFilterAndArchiveScope(limit, offset, LeadListFilter{}, scope)
}

func (r *LeadRepository) ListAllWithFilterAndArchiveScope(limit, offset int, filter LeadListFilter, scope ArchiveScope) ([]*models.Leads, error) {
	const query = `
		SELECT l.id, l.title, l.description, l.phone, l.source, l.created_at, l.owner_id, l.branch_id, ` + leadBranchNameSQL + `, l.department_id, l.funnel_id, l.stage_id, l.status, l.is_archived, l.archived_at, l.archived_by, l.archive_reason
		FROM leads l LEFT JOIN branches b ON b.id=l.branch_id
		WHERE %s%s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d
	`
	sortExpr, sortOrder := leadSortExpression(filter)
	extraWhere, args := buildLeadListWhere(filter, 1)
	args = append(args, limit, offset)
	rows, err := r.db.Query(
		fmt.Sprintf(
			query,
			leadArchiveWhere(scope),
			extraWhere,
			sortExpr,
			sortOrder,
			len(args)-1,
			len(args),
		),
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*models.Leads
	for rows.Next() {
		l, err := scanLead(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (r *LeadRepository) ListPaginated(limit, offset int) ([]*models.Leads, error) {
	return r.ListAll(limit, offset)
}

// «Только мои» лиды
func (r *LeadRepository) ListByOwner(ownerID, limit, offset int) ([]*models.Leads, error) {
	return r.ListByOwnerWithFilterAndArchiveScope(ownerID, limit, offset, LeadListFilter{}, ArchiveScopeActiveOnly)
}

func (r *LeadRepository) ListByOwnerWithArchiveScope(ownerID, limit, offset int, scope ArchiveScope) ([]*models.Leads, error) {
	return r.ListByOwnerWithFilterAndArchiveScope(ownerID, limit, offset, LeadListFilter{}, scope)
}

func (r *LeadRepository) ListByOwnerWithFilterAndArchiveScope(ownerID, limit, offset int, filter LeadListFilter, scope ArchiveScope) ([]*models.Leads, error) {
	const query = `
		SELECT l.id, l.title, l.description, l.phone, l.source, l.created_at, l.owner_id, l.branch_id, ` + leadBranchNameSQL + `, l.department_id, l.funnel_id, l.stage_id, l.status, l.is_archived, l.archived_at, l.archived_by, l.archive_reason
		FROM leads l LEFT JOIN branches b ON b.id=l.branch_id
		WHERE owner_id = $1 AND %s%s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d
	`
	sortExpr, sortOrder := leadSortExpression(filter)
	extraWhere, args := buildLeadListWhere(filter, 2)
	args = append([]interface{}{ownerID}, args...)
	args = append(args, limit, offset)
	rows, err := r.db.Query(
		fmt.Sprintf(
			query,
			leadArchiveWhere(scope),
			extraWhere,
			sortExpr,
			sortOrder,
			len(args)-1,
			len(args),
		),
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*models.Leads
	for rows.Next() {
		l, err := scanLead(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func (r *LeadRepository) CountAllWithFilterAndArchiveScope(filter LeadListFilter, scope ArchiveScope) (int, error) {
	extraWhere, args := buildLeadListWhere(filter, 1)
	query := fmt.Sprintf(`SELECT COUNT(1) FROM leads l WHERE %s%s`, leadArchiveWhere(scope), extraWhere)
	var total int
	if err := r.db.QueryRow(query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (r *LeadRepository) CountByOwnerWithFilterAndArchiveScope(ownerID int, filter LeadListFilter, scope ArchiveScope) (int, error) {
	extraWhere, args := buildLeadListWhere(filter, 2)
	args = append([]interface{}{ownerID}, args...)
	query := fmt.Sprintf(`SELECT COUNT(1) FROM leads l WHERE owner_id = $1 AND %s%s`, leadArchiveWhere(scope), extraWhere)
	var total int
	if err := r.db.QueryRow(query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func buildLeadListWhere(filter LeadListFilter, startAt int) (string, []interface{}) {
	where := ""
	args := make([]interface{}, 0, 4)
	idx := startAt

	if filter.Status != "" {
		where += fmt.Sprintf(" AND COALESCE(status, 'new') = $%d", idx)
		args = append(args, filter.Status)
		idx++
	} else {
		statuses := leadStatusesFromGroup(filter.StatusGroup)
		if len(statuses) > 0 {
			where += fmt.Sprintf(" AND COALESCE(status, 'new') = ANY($%d)", idx)
			args = append(args, pq.Array(statuses))
			idx++
		}
	}
	if filter.Query != "" {
		likePattern := "%" + strings.ToLower(strings.TrimSpace(filter.Query)) + "%"
		conds := []string{
			fmt.Sprintf("LOWER(COALESCE(l.title::text, '')) LIKE $%d", idx),
			fmt.Sprintf("LOWER(COALESCE(l.description::text, '')) LIKE $%d", idx),
			fmt.Sprintf("LOWER(COALESCE(l.phone::text, '')) LIKE $%d", idx),
		}
		args = append(args, likePattern)
		idx++
		// Телефон в любом виде: «8 777 123 45 67» находит «+7 (777) 123-45-67».
		if digits := boardQueryPhoneDigits(filter.Query); digits != "" {
			conds = append(conds, fmt.Sprintf("regexp_replace(COALESCE(l.phone, ''), '\\D', '', 'g') LIKE $%d", idx))
			args = append(args, "%"+digits+"%")
			idx++
		}
		// Поиск по номеру лида: «#42244» и «42244» — одно и то же
		// (обратная связь заказчика 17.09.2026).
		if leadID := leadQueryID(filter.Query); leadID > 0 {
			conds = append(conds, fmt.Sprintf("l.id = $%d", idx))
			args = append(args, leadID)
			idx++
		}
		where += " AND (" + strings.Join(conds, " OR ") + ")"
	}
	if filter.BranchID != nil {
		// Плюс лиды каналов мессенджера, которые обслуживает этот филиал
		// (основной или дополнительный филиал канала, миграция 099).
		shared := leadSharedBranchCond("l", idx)
		if filter.IncludeNullBranch {
			// свой филиал ИЛИ общий (без филиала — напр. Instagram)
			where += fmt.Sprintf(" AND (l.branch_id = $%d OR l.branch_id IS NULL OR %s)", idx, shared)
		} else {
			where += fmt.Sprintf(" AND (l.branch_id = $%d OR %s)", idx, shared)
		}
		args = append(args, *filter.BranchID)
		idx++
	}
	if filter.OperatorUserID != nil {
		where += fmt.Sprintf(" AND ((l.owner_id IS NULL AND l.handed_to_sales_at IS NULL) OR l.owner_id = $%d OR l.handed_to_sales_by = $%d)", idx, idx)
		args = append(args, *filter.OperatorUserID)
		idx++
	}
	if filter.NoDeal {
		where += " AND NOT EXISTS (SELECT 1 FROM deals nd WHERE nd.lead_id = l.id)"
	}
	if filter.FunnelID > 0 {
		where += fmt.Sprintf(" AND l.funnel_id = $%d", idx)
		args = append(args, filter.FunnelID)
		idx++
	}
	if filter.Source != "" {
		where += fmt.Sprintf(" AND COALESCE(l.source, '') = $%d", idx)
		args = append(args, filter.Source)
		idx++
	}
	if len(filter.Sources) > 0 {
		where += fmt.Sprintf(" AND LOWER(COALESCE(l.source, '')) = ANY($%d)", idx)
		args = append(args, pq.Array(filter.Sources))
		idx++
	}
	if filter.StageID > 0 {
		// Лид без этапа на доске стоит в первой колонке.
		where += fmt.Sprintf(` AND COALESCE(l.stage_id, (SELECT fs.id FROM funnel_stages fs
			WHERE fs.funnel_id = l.funnel_id ORDER BY fs.position, fs.id LIMIT 1)) = $%d`, idx)
		args = append(args, filter.StageID)
		idx++
	}
	if filter.OwnerID > 0 {
		where += fmt.Sprintf(" AND l.owner_id = $%d", idx)
		args = append(args, filter.OwnerID)
		idx++
	} else {
		switch filter.OwnerScope {
		case "new":
			where += " AND COALESCE(l.owner_id, 0) = 0"
		case "own", "mine":
			cond := fmt.Sprintf("l.owner_id = $%d", idx)
			if filter.OwnerScope == "mine" {
				cond = "(" + cond + " OR COALESCE(l.owner_id, 0) = 0)"
			}
			where += " AND " + cond
			args = append(args, filter.ViewerID)
			idx++
		}
	}
	if filter.HidePrivateDepartments {
		var cond string
		cond, idx = privateDepartmentWhere("l", filter.ViewerDepartmentID, &args, idx)
		where += " AND " + cond
	}
	if filter.DepartmentID != nil {
		// fail-closed department scope: a lead is visible to a department-scoped role
		// only if it belongs to that department, OR it has no department but the role
		// owns it. NULL-department leads are NOT leaked across departments anymore.
		if filter.ScopeUserID != nil {
			where += fmt.Sprintf(" AND (l.department_id = $%d OR (l.department_id IS NULL AND l.owner_id = $%d))", idx, idx+1)
			args = append(args, *filter.DepartmentID, *filter.ScopeUserID)
			idx += 2
		} else {
			where += fmt.Sprintf(" AND l.department_id = $%d", idx)
			args = append(args, *filter.DepartmentID)
			idx++
		}
	}

	return where, args
}

// leadQueryID распознаёт поиск по номеру лида — с решёткой и без неё.
// Возвращает 0, когда запрос не похож на номер.
func leadQueryID(q string) int {
	q = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(q), "#"))
	if q == "" {
		return 0
	}
	id, err := strconv.Atoi(q)
	// Длинные числа — телефоны: id — integer, сравнение с ними роняло запрос.
	if err != nil || id <= 0 || id > math.MaxInt32 {
		return 0
	}
	return id
}

func leadStatusesFromGroup(group string) []string {
	switch strings.ToLower(strings.TrimSpace(group)) {
	case "active":
		return []string{"new", "in_progress", "confirmed"}
	case "closed":
		return []string{"converted", "cancelled"}
	default:
		return nil
	}
}

func leadSortExpression(filter LeadListFilter) (string, string) {
	order := "DESC"
	if strings.EqualFold(filter.Order, "asc") {
		order = "ASC"
	}
	switch filter.SortBy {
	case "status":
		return "COALESCE(status, 'new')", order
	case "title":
		return "LOWER(COALESCE(title, ''))", order
	// Столбцы списка лидов (ТЗ «Доработки Ziperion» п.1); пустые — в конце.
	case "phone":
		return "NULLIF(regexp_replace(COALESCE(l.phone, ''), '\\D', '', 'g'), '')", order + leadSortTail
	case "source":
		return "NULLIF(LOWER(COALESCE(l.source, '')), '')", order + leadSortTail
	case "branch":
		return "(SELECT LOWER(sb.name) FROM branches sb WHERE sb.id = l.branch_id)", order + leadSortTail
	case "stage":
		return "(SELECT LPAD(sf.sort_order::text, 6, '0') || LPAD(sf.id::text, 6, '0') || LPAD(ss.position::text, 6, '0') FROM funnel_stages ss JOIN funnels sf ON sf.id = ss.funnel_id WHERE ss.id = l.stage_id)", order + leadSortTail
	case "owner":
		return "(SELECT LOWER(" + userDisplayName("su") + ") FROM users su WHERE su.id = l.owner_id)", order + leadSortTail
	default:
		return "created_at", order
	}
}

const leadSortTail = " NULLS LAST, l.created_at DESC, l.id DESC"

// LeadIDsLimit — сколько лидов можно выбрать сразу («все результаты фильтра»).
const LeadIDsLimit = 50000

// ListIDsWithFilterAndArchiveScope — номера всех лидов, подходящих под фильтр
// списка: выбор «все результаты» у администратора, включая другие страницы.
func (r *LeadRepository) ListIDsWithFilterAndArchiveScope(filter LeadListFilter, scope ArchiveScope) ([]int, error) {
	extraWhere, args := buildLeadListWhere(filter, 1)
	rows, err := r.db.Query(fmt.Sprintf(`SELECT l.id FROM leads l WHERE %s%s ORDER BY l.id DESC LIMIT %d`,
		leadArchiveWhere(scope), extraWhere, LeadIDsLimit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *LeadRepository) UpdateStatus(id int, status string) error {
	const q = `UPDATE leads SET status = $1 WHERE id = $2`
	_, err := r.db.Exec(q, status, id)
	return err
}

func (r *LeadRepository) UpdateOwner(id, ownerID int) error {
	const q = `UPDATE leads SET owner_id = $1 WHERE id = $2`
	_, err := r.db.Exec(q, ownerID, id)
	return err
}

// UpdateOwnerAndBranch передаёт лид сотруднику другого филиала: лид переезжает
// в его филиал, иначе новый ответственный его не увидит (видимость лидов — по
// филиалу лида).
func (r *LeadRepository) UpdateOwnerAndBranch(id, ownerID, branchID int) error {
	_, err := r.db.Exec(`UPDATE leads SET owner_id = $1, branch_id = $2 WHERE id = $3`, ownerID, branchID, id)
	return err
}

// AssignableUser — работающий сотрудник для списка «кому передать лид».
type AssignableUser struct {
	ID             int
	Name           string
	RoleID         int
	BranchID       *int
	BranchName     string
	DepartmentCode string
}

// AssignableUsers — все работающие сотрудники указанных ролей: не
// заблокированы, подтверждены и не удалены (как в проверке доступа).
func (r *LeadRepository) AssignableUsers(roleIDs []int) ([]AssignableUser, error) {
	rows, err := r.db.Query(`
		SELECT u.id,
		       COALESCE(NULLIF(TRIM(CONCAT(u.last_name, ' ', u.first_name)), ''), NULLIF(TRIM(u.company_name), ''), u.email),
		       COALESCE(u.role_id, 0), u.branch_id, COALESCE(b.name, ''), COALESCE(dep.code, '')
		FROM users u
		LEFT JOIN branches b ON b.id = u.branch_id
		LEFT JOIN departments dep ON dep.id = u.department_id
		WHERE COALESCE(u.is_active, TRUE) = TRUE
		  AND COALESCE(u.is_verified, FALSE) = TRUE
		  AND u.email NOT LIKE 'deleted-user-%@deleted.local'
		  AND u.role_id = ANY($1)`, pq.Array(roleIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssignableUser{}
	for rows.Next() {
		var u AssignableUser
		var branchID sql.NullInt64
		if err := rows.Scan(&u.ID, &u.Name, &u.RoleID, &branchID, &u.BranchName, &u.DepartmentCode); err != nil {
			return nil, err
		}
		if branchID.Valid {
			v := int(branchID.Int64)
			u.BranchID = &v
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// LeadOwnerInfo — ответственный за лид для списков: имя и может ли он
// работать (как в проверке доступа).
type LeadOwnerInfo struct {
	Name    string
	Working bool
	RoleID  int
}

// OwnerInfo — ответственные по id одним запросом (для списков лидов).
func (r *LeadRepository) OwnerInfo(ids []int) (map[int]LeadOwnerInfo, error) {
	out := map[int]LeadOwnerInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.db.Query(`
		SELECT u.id,
		       COALESCE(NULLIF(TRIM(CONCAT(u.last_name, ' ', u.first_name)), ''), NULLIF(TRIM(u.company_name), ''), u.email),
		       COALESCE(u.is_active, TRUE),
		       COALESCE(u.role_id, 0)
		FROM users u WHERE u.id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var info LeadOwnerInfo
		if err := rows.Scan(&id, &info.Name, &info.Working, &info.RoleID); err != nil {
			return nil, err
		}
		out[id] = info
	}
	return out, rows.Err()
}

// FunnelDepartmentCode — код отдела воронки ("" — воронки нет): сотрудник
// другого отдела эту воронку на доске не видит.
func (r *LeadRepository) FunnelDepartmentCode(funnelID int) (string, error) {
	var code sql.NullString
	err := r.db.QueryRow(`SELECT dep.code FROM funnels f LEFT JOIN departments dep ON dep.id = f.department_id WHERE f.id = $1`, funnelID).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return code.String, err
}

// ClaimOwner назначает ответственного, только если у лида всё ещё прежний
// владелец (expectedOwner = 0 — без ответственного). Двое, нажавшие «Взять
// себе» одновременно, не перепишут друг друга: второй получит false.
func (r *LeadRepository) ClaimOwner(id, newOwner, expectedOwner int) (bool, error) {
	res, err := r.db.Exec(`UPDATE leads SET owner_id = $1 WHERE id = $2 AND COALESCE(owner_id, 0) = $3`, newOwner, id, expectedOwner)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ClaimOwnerToBranch — «Взять себе» лида другого филиала, открытого через
// общий канал (Instagram на несколько филиалов): лид атомарно переходит к
// сотруднику вместе с переездом в его филиал — так же, как при передаче лида
// сотруднику другого филиала. Иначе лид оставался бы в чужом филиале и
// считался бы там в отчётах.
func (r *LeadRepository) ClaimOwnerToBranch(id, newOwner, expectedOwner, branchID int) (bool, error) {
	res, err := r.db.Exec(`UPDATE leads SET owner_id = $1, branch_id = $4 WHERE id = $2 AND COALESCE(owner_id, 0) = $3`, newOwner, id, expectedOwner, branchID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReleaseOwner снимает ответственного со всех рабочих лидов сотрудника (не
// архивных и не в корзине) — лиды остаются на своих этапах и в своём
// филиале. Возвращает число лидов и воронки, доски которых надо обновить.
func (r *LeadRepository) ReleaseOwner(userID int) (int, []int, error) {
	rows, err := r.db.Query(`
		UPDATE leads SET owner_id = NULL
		WHERE owner_id = $1 AND is_archived = FALSE AND deleted_at IS NULL
		RETURNING COALESCE(funnel_id, 0)`, userID)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	count := 0
	seen := map[int]bool{}
	funnels := []int{}
	for rows.Next() {
		var funnelID int
		if err := rows.Scan(&funnelID); err != nil {
			return count, funnels, err
		}
		count++
		if funnelID > 0 && !seen[funnelID] {
			seen[funnelID] = true
			funnels = append(funnels, funnelID)
		}
	}
	return count, funnels, rows.Err()
}

// GetLeadsSummaryStats возвращает количество лидов по статусам и источникам (если они есть) за период.
func (r *LeadRepository) GetLeadsSummaryStats(ctx context.Context, from, to time.Time, ownerID *int, branchID *int) ([]models.LeadSummaryRow, error) {
	// Удалённые лиды в отчётах не считаем, архивные считаем (см. комментарий в
	// DealRepository.GetDealsFunnelStats).
	query := `SELECT COALESCE(status, 'new') AS status, '' AS source, COUNT(*) AS count FROM leads WHERE ` +
		leadArchiveWhere(ArchiveScopeAll) + ` AND created_at BETWEEN $1 AND $2`
	args := []interface{}{from, to}
	idx := 3

	if ownerID != nil {
		query += fmt.Sprintf(" AND owner_id = $%d", idx)
		args = append(args, *ownerID)
		idx++
	}
	if branchID != nil {
		query += fmt.Sprintf(" AND branch_id = $%d", idx)
		args = append(args, *branchID)
	}

	query += " GROUP BY status ORDER BY status"

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("leads summary stats: %w", err)
	}
	defer rows.Close()

	var result []models.LeadSummaryRow
	for rows.Next() {
		var row models.LeadSummaryRow
		if err := rows.Scan(&row.Status, &row.Source, &row.Count); err != nil {
			return nil, fmt.Errorf("scan leads summary row: %w", err)
		}
		result = append(result, row)
	}

	return result, nil
}

func (r *LeadRepository) ConvertToDeal(ctx context.Context, leadID int, deal *models.Deals, client *models.Client) (*models.Deals, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin convert lead tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var leadStatus sql.NullString
	if err = tx.QueryRow(`SELECT status FROM leads WHERE id = $1 FOR UPDATE`, leadID).Scan(&leadStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("lead not found")
		}
		return nil, fmt.Errorf("lock lead: %w", err)
	}

	loadClientType := func(clientID int) (string, error) {
		var clientType sql.NullString
		if err := tx.QueryRow(`SELECT client_type FROM clients WHERE id = $1`, clientID).Scan(&clientType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", nil
			}
			return "", err
		}
		return stringFromNull(clientType), nil
	}

	loadExistingDealForUpdate := func(leadID int) (*models.Deals, error) {
		existing := &models.Deals{}
		var status sql.NullString
		err := tx.QueryRow(`
			SELECT d.id, d.lead_id, d.client_id, COALESCE(d.owner_id, 0), d.amount, d.currency, d.status, d.created_at
			FROM deals d
			WHERE d.lead_id = $1
			ORDER BY d.created_at DESC
			LIMIT 1
			FOR UPDATE
		`, leadID).Scan(
			&existing.ID,
			&existing.LeadID,
			&existing.ClientID,
			&existing.OwnerID,
			&existing.Amount,
			&existing.Currency,
			&status,
			&existing.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		existing.Status = normalizeDealStatus(status)
		existing.ClientType, err = loadClientType(existing.ClientID)
		if err != nil {
			return nil, err
		}
		return existing, nil
	}

	existing, existingErr := loadExistingDealForUpdate(leadID)
	if existingErr == nil {
		if normalizeLeadStatus(leadStatus) != "converted" {
			if _, err = tx.Exec(`UPDATE leads SET status = 'converted' WHERE id = $1`, leadID); err != nil {
				return nil, fmt.Errorf("update lead status after existing deal: %w", err)
			}
		}
		if err = tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit existing deal conversion: %w", err)
		}
		return existing, ErrDealAlreadyExists
	}
	if !errors.Is(existingErr, sql.ErrNoRows) {
		return nil, fmt.Errorf("check existing deal: %w", existingErr)
	}

	leadStatusValue := normalizeLeadStatus(leadStatus)
	if leadStatusValue != "confirmed" {
		return nil, errors.New("lead is not in a convertible status")
	}

	if client == nil {
		return nil, errors.New("client data is required")
	}
	if client.ID == 0 {
		return nil, errors.New("client data is required")
	}
	var storedClientType string
	if err = tx.QueryRow(`SELECT id, client_type FROM clients WHERE id = $1 FOR UPDATE`, client.ID).Scan(&deal.ClientID, &storedClientType); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrClientNotFound
		}
		return nil, fmt.Errorf("lookup client: %w", err)
	}
	if strings.TrimSpace(client.ClientType) == "" {
		return nil, errors.New("client_type is required")
	}
	if strings.ToLower(strings.TrimSpace(client.ClientType)) != strings.ToLower(strings.TrimSpace(storedClientType)) {
		return nil, errors.New("client_type does not match stored client type")
	}
	deal.ClientType = strings.ToLower(strings.TrimSpace(storedClientType))

	err = tx.QueryRow(`
		INSERT INTO deals (lead_id, client_id, owner_id, branch_id, amount, currency, status, created_at, department_id, funnel_id, stage_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8,
			COALESCE(
				(SELECT f.department_id FROM funnels f JOIN leads l ON l.funnel_id = f.id WHERE l.id = $1 LIMIT 1),
				(SELECT u.department_id FROM users u WHERE u.id = $3)
			),
			$9, $10
		)
		ON CONFLICT (lead_id) DO NOTHING
		RETURNING id
	`,
		deal.LeadID,
		deal.ClientID,
		deal.OwnerID,
		deal.BranchID,
		deal.Amount,
		deal.Currency,
		deal.Status,
		deal.CreatedAt,
		deal.FunnelID,
		deal.StageID,
	).Scan(&deal.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			existing, err := loadExistingDealForUpdate(leadID)
			if err != nil {
				return nil, fmt.Errorf("fetch existing deal after conflict: %w", err)
			}
			if _, err = tx.Exec(`UPDATE leads SET status = 'converted' WHERE id = $1`, leadID); err != nil {
				return nil, fmt.Errorf("update lead status after conflict: %w", err)
			}
			if err = tx.Commit(); err != nil {
				return nil, fmt.Errorf("commit conflict conversion: %w", err)
			}
			return existing, ErrDealAlreadyExists
		}
		return nil, fmt.Errorf("insert deal: %w", err)
	}

	if _, err = tx.Exec(`UPDATE leads SET status = 'converted' WHERE id = $1`, leadID); err != nil {
		return nil, fmt.Errorf("update lead status: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit convert lead tx: %w", err)
	}

	return deal, nil
}
