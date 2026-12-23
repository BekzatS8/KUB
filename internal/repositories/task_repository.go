package repositories

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"turcompany/internal/models"

	"github.com/lib/pq"
)

type TaskRepository interface {
	Store(ctx context.Context, task *models.Task) error
	FindByID(ctx context.Context, id int64) (*models.Task, error)
	FindByIDWithArchiveScope(ctx context.Context, id int64, scope ArchiveScope) (*models.Task, error)
	FindAll(ctx context.Context, filter models.TaskFilter) ([]models.Task, error)
	FindAllPaginated(ctx context.Context, filter models.TaskFilter, limit, offset int) ([]models.Task, error)
	CountAll(ctx context.Context, filter models.TaskFilter) (int, error)
	Update(ctx context.Context, task *models.Task) error
	// Delete — мягкое удаление в корзину (deletedBy = кто удалил, 0 = неизвестно).
	Delete(ctx context.Context, id int64, deletedBy int64) error
	// Restore возвращает задачу из корзины, Purge удаляет окончательно.
	Restore(ctx context.Context, id int64) error
	Purge(ctx context.Context, id int64) error
	Archive(ctx context.Context, id int64, archivedBy int64, reason string) error
	Unarchive(ctx context.Context, id int64) error
	// AutoArchive уводит в архив закрытые задачи и задачи с прошедшим сроком
	// (ТЗ «доработки CRM КУБ», п.11). Возвращает число заархивированных.
	AutoArchive(ctx context.Context) (int64, error)
	// ListAssignableUsers — работающие сотрудники для выбора исполнителя.
	ListAssignableUsers(ctx context.Context) ([]models.TaskAssignee, error)

	// NEW:
	UpdateStatus(ctx context.Context, id int64, to models.TaskStatus) error
	UpdateAssignee(ctx context.Context, id int64, assigneeID int64) error
	ListDueForReminder(ctx context.Context, limit int) ([]models.Task, error)
	SetReminderFired(ctx context.Context, id int64) error

	// Nagging notifications (ТЗ 04.07.2026, п.4.1): open tasks re-notify their
	// assignees every hour until done.
	ListDueNotifications(ctx context.Context, userID int64) ([]models.Task, error)
	CountOpenForAssignee(ctx context.Context, userID int64) (int, error)
	AckNotifications(ctx context.Context, userID int64, taskIDs []int64) error
}

type taskRepository struct {
	db *sql.DB
}

func NewTaskRepository(db *sql.DB) TaskRepository {
	return &taskRepository{db: db}
}

func taskArchiveWhere(scope ArchiveScope) string {
	switch scope {
	case ArchiveScopeArchivedOnly:
		return "is_archived = TRUE AND deleted_at IS NULL"
	case ArchiveScopeAll:
		// «все» — активные и архивные, но НЕ корзина
		return "deleted_at IS NULL"
	case ArchiveScopeDeleted:
		// корзина — мягко удалённые задачи
		return "deleted_at IS NOT NULL"
	default:
		return "is_archived = FALSE AND deleted_at IS NULL"
	}
}

func (r *taskRepository) Store(ctx context.Context, task *models.Task) error {
	task.AssigneeIDs = dedupeAssignees(task.AssigneeID, task.AssigneeIDs)
	if len(task.AssigneeIDs) > 0 {
		task.AssigneeID = task.AssigneeIDs[0]
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	query := `
		INSERT INTO tasks (
			creator_id, assignee_id, branch_id, entity_id, entity_type, title, description,
			due_date, reminder_at, priority, status, created_at, updated_at
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id, created_at, updated_at`
	if err := tx.QueryRowContext(ctx, query,
		task.CreatorID, task.AssigneeID, task.BranchID, task.EntityID, task.EntityType,
		task.Title, task.Description, task.DueDate, task.ReminderAt, task.Priority, task.Status,
		task.CreatedAt, task.UpdatedAt,
	).Scan(&task.ID, &task.CreatedAt, &task.UpdatedAt); err != nil {
		return err
	}
	if err := replaceTaskAssignees(ctx, tx, task.ID, task.AssigneeIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// dedupeAssignees builds the ordered, de-duplicated assignee list with the
// primary assignee first, ignoring zero ids.
func dedupeAssignees(primary int64, ids []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	add := func(id int64) {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(primary)
	for _, id := range ids {
		add(id)
	}
	return out
}

// replaceTaskAssignees rewrites the task_assignees rows for a task inside a tx.
func replaceTaskAssignees(ctx context.Context, tx *sql.Tx, taskID int64, ids []int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_assignees WHERE task_id = $1`, taskID); err != nil {
		return err
	}
	for _, uid := range ids {
		if uid == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO task_assignees (task_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
			taskID, uid,
		); err != nil {
			return err
		}
	}
	return nil
}

// loadAssignees fills AssigneeIDs for the given tasks from the join table,
// keeping the primary assignee first and falling back to the legacy
// assignee_id column when a task has no join rows yet.
func (r *taskRepository) loadAssignees(ctx context.Context, tasks []models.Task) error {
	if len(tasks) == 0 {
		return nil
	}
	ids := make([]int64, len(tasks))
	for i := range tasks {
		ids[i] = tasks[i].ID
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT task_id, user_id FROM task_assignees WHERE task_id = ANY($1) ORDER BY task_id, user_id`,
		pq.Array(ids),
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	byTask := map[int64][]int64{}
	for rows.Next() {
		var taskID, userID int64
		if err := rows.Scan(&taskID, &userID); err != nil {
			return err
		}
		byTask[taskID] = append(byTask[taskID], userID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range tasks {
		tasks[i].AssigneeIDs = dedupeAssignees(tasks[i].AssigneeID, byTask[tasks[i].ID])
	}
	return nil
}

func (r *taskRepository) FindByID(ctx context.Context, id int64) (*models.Task, error) {
	return r.FindByIDWithArchiveScope(ctx, id, ArchiveScopeActiveOnly)
}

func (r *taskRepository) FindByIDWithArchiveScope(ctx context.Context, id int64, scope ArchiveScope) (*models.Task, error) {
	query := `SELECT id, COALESCE(creator_id, 0), COALESCE(assignee_id, 0), branch_id, entity_id, entity_type, title, description,
       due_date, reminder_at, last_reminded_at, priority, status, created_at, updated_at, is_archived, archived_at, archived_by, COALESCE(archive_reason,'')
       FROM tasks WHERE id = $1 AND ` + taskArchiveWhere(scope)
	task := &models.Task{}
	var branchID sql.NullInt64
	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&task.ID, &task.CreatorID, &task.AssigneeID, &branchID, &task.EntityID, &task.EntityType,
		&task.Title, &task.Description, &task.DueDate, &task.ReminderAt, &task.LastRemindedAt,
		&task.Priority, &task.Status, &task.CreatedAt, &task.UpdatedAt, &task.IsArchived, &task.ArchivedAt, &task.ArchivedBy, &task.ArchiveReason,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if branchID.Valid {
		v := branchID.Int64
		task.BranchID = &v
	}
	single := []models.Task{*task}
	if err := r.loadAssignees(ctx, single); err != nil {
		return nil, err
	}
	task.AssigneeIDs = single[0].AssigneeIDs
	return task, nil
}

func (r *taskRepository) FindAll(ctx context.Context, filter models.TaskFilter) ([]models.Task, error) {
	baseQuery := `SELECT id, COALESCE(creator_id, 0), COALESCE(assignee_id, 0), branch_id, entity_id, entity_type, title, description,
       due_date, reminder_at, last_reminded_at, priority, status, created_at, updated_at, is_archived, archived_at, archived_by, COALESCE(archive_reason,'') FROM tasks`
	whereClause, args := buildTaskFilterWhere(filter, 1)
	baseQuery += " WHERE " + whereClause
	sortExpr, sortOrder := taskSortExpression(filter.SortBy, filter.Order)
	baseQuery += fmt.Sprintf(" ORDER BY %s %s", sortExpr, sortOrder)

	rows, err := r.db.QueryContext(ctx, baseQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []models.Task
	for rows.Next() {
		var t models.Task
		var branchID sql.NullInt64
		if err := rows.Scan(
			&t.ID, &t.CreatorID, &t.AssigneeID, &branchID, &t.EntityID, &t.EntityType,
			&t.Title, &t.Description, &t.DueDate, &t.ReminderAt, &t.LastRemindedAt,
			&t.Priority, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.IsArchived, &t.ArchivedAt, &t.ArchivedBy, &t.ArchiveReason,
		); err != nil {
			return nil, err
		}
		if branchID.Valid {
			v := branchID.Int64
			t.BranchID = &v
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.loadAssignees(ctx, tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

func (r *taskRepository) FindAllPaginated(ctx context.Context, filter models.TaskFilter, limit, offset int) ([]models.Task, error) {
	baseQuery := `SELECT id, COALESCE(creator_id, 0), COALESCE(assignee_id, 0), branch_id, entity_id, entity_type, title, description,
       due_date, reminder_at, last_reminded_at, priority, status, created_at, updated_at, is_archived, archived_at, archived_by, COALESCE(archive_reason,'') FROM tasks`
	whereClause, args := buildTaskFilterWhere(filter, 1)
	baseQuery += " WHERE " + whereClause
	sortExpr, sortOrder := taskSortExpression(filter.SortBy, filter.Order)
	args = append(args, limit, offset)
	baseQuery += fmt.Sprintf(" ORDER BY %s %s LIMIT $%d OFFSET $%d", sortExpr, sortOrder, len(args)-1, len(args))

	rows, err := r.db.QueryContext(ctx, baseQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []models.Task
	for rows.Next() {
		var t models.Task
		var branchID sql.NullInt64
		if err := rows.Scan(
			&t.ID, &t.CreatorID, &t.AssigneeID, &branchID, &t.EntityID, &t.EntityType,
			&t.Title, &t.Description, &t.DueDate, &t.ReminderAt, &t.LastRemindedAt,
			&t.Priority, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.IsArchived, &t.ArchivedAt, &t.ArchivedBy, &t.ArchiveReason,
		); err != nil {
			return nil, err
		}
		if branchID.Valid {
			v := branchID.Int64
			t.BranchID = &v
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.loadAssignees(ctx, tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

func (r *taskRepository) CountAll(ctx context.Context, filter models.TaskFilter) (int, error) {
	whereClause, args := buildTaskFilterWhere(filter, 1)
	query := fmt.Sprintf("SELECT COUNT(1) FROM tasks WHERE %s", whereClause)
	var total int
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func buildTaskFilterWhere(filter models.TaskFilter, startAt int) (string, []interface{}) {
	conditions := []string{}
	args := []interface{}{}
	argID := startAt

	if filter.AssigneeID != nil {
		conditions = append(conditions, fmt.Sprintf("EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = tasks.id AND ta.user_id = $%d)", argID))
		args = append(args, *filter.AssigneeID)
		argID++
	}
	if filter.CreatorID != nil {
		conditions = append(conditions, fmt.Sprintf("creator_id = $%d", argID))
		args = append(args, *filter.CreatorID)
		argID++
	}
	if filter.ParticipantID != nil {
		conditions = append(conditions, fmt.Sprintf(
			"(EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = tasks.id AND ta.user_id = $%d) OR tasks.assignee_id = $%d OR tasks.creator_id = $%d)",
			argID, argID, argID))
		args = append(args, *filter.ParticipantID)
		argID++
	}
	if scope := filter.BranchOrParticipant; scope != nil {
		conditions = append(conditions, fmt.Sprintf(
			"(tasks.branch_id = $%d OR EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = tasks.id AND ta.user_id = $%d) OR tasks.assignee_id = $%d OR tasks.creator_id = $%d)",
			argID, argID+1, argID+1, argID+1))
		args = append(args, scope.BranchID, scope.UserID)
		argID += 2
	}
	if filter.BranchID != nil {
		conditions = append(conditions, fmt.Sprintf("branch_id = $%d", argID))
		args = append(args, *filter.BranchID)
		argID++
	}
	if filter.EntityID != nil {
		conditions = append(conditions, fmt.Sprintf("entity_id = $%d", argID))
		args = append(args, *filter.EntityID)
		argID++
	}
	if filter.EntityType != nil {
		conditions = append(conditions, fmt.Sprintf("entity_type = $%d", argID))
		args = append(args, *filter.EntityType)
		argID++
	}
	if filter.Status != nil {
		conditions = append(conditions, fmt.Sprintf("status = $%d", argID))
		args = append(args, *filter.Status)
		argID++
	} else {
		statuses := taskStatusesFromGroup(filter.StatusGroup)
		if len(statuses) > 0 {
			conditions = append(conditions, fmt.Sprintf("status = ANY($%d)", argID))
			args = append(args, pq.Array(statuses))
			argID++
		}
	}
	if strings.TrimSpace(filter.Query) != "" {
		conditions = append(conditions, fmt.Sprintf("(LOWER(COALESCE(title,'')) LIKE $%d OR LOWER(COALESCE(description,'')) LIKE $%d)", argID, argID))
		args = append(args, "%"+strings.ToLower(strings.TrimSpace(filter.Query))+"%")
		argID++
	}
	scope := ArchiveScopeActiveOnly
	switch strings.ToLower(strings.TrimSpace(filter.Archive)) {
	case "archived":
		scope = ArchiveScopeArchivedOnly
	case "all":
		scope = ArchiveScopeAll
	case "deleted":
		scope = ArchiveScopeDeleted
	}
	conditions = append(conditions, taskArchiveWhere(scope))

	return strings.Join(conditions, " AND "), args
}

func taskStatusesFromGroup(group string) []string {
	switch strings.ToLower(strings.TrimSpace(group)) {
	case "active":
		return []string{string(models.StatusNew), string(models.StatusInProgress)}
	case "closed":
		return []string{string(models.StatusDone), string(models.StatusCancelled)}
	default:
		return nil
	}
}

func taskSortExpression(sortBy, order string) (string, string) {
	sortOrder := "DESC"
	if strings.EqualFold(order, "asc") {
		sortOrder = "ASC"
	}
	switch sortBy {
	case "due_date":
		return "due_date", sortOrder
	case "priority":
		return "priority", sortOrder
	case "status":
		return "status", sortOrder
	case "title":
		return "LOWER(COALESCE(title,''))", sortOrder
	default:
		return "created_at", sortOrder
	}
}

func (r *taskRepository) Update(ctx context.Context, task *models.Task) error {
	task.AssigneeIDs = dedupeAssignees(task.AssigneeID, task.AssigneeIDs)
	if len(task.AssigneeIDs) > 0 {
		task.AssigneeID = task.AssigneeIDs[0]
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	query := `
		UPDATE tasks SET
			assignee_id=$1, branch_id=$2, title=$3, description=$4, due_date=$5,
			reminder_at=$6, priority=$7, status=$8, updated_at=$9
		WHERE id=$10`
	if _, err := tx.ExecContext(ctx, query,
		task.AssigneeID, task.BranchID, task.Title, task.Description, task.DueDate,
		task.ReminderAt, task.Priority, task.Status, task.UpdatedAt, task.ID,
	); err != nil {
		return err
	}
	if err := replaceTaskAssignees(ctx, tx, task.ID, task.AssigneeIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// Delete мягко удаляет задачу в корзину (ТЗ 04.07.2026, п.7.1).
func (r *taskRepository) Delete(ctx context.Context, id int64, deletedBy int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tasks SET deleted_at = NOW(), deleted_by = NULLIF($2, 0), updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`,
		id, deletedBy)
	return err
}

// Restore возвращает задачу из корзины.
func (r *taskRepository) Restore(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tasks SET deleted_at = NULL, deleted_by = NULL, updated_at = NOW() WHERE id = $1`, id)
	return err
}

// Purge окончательно удаляет задачу (только из корзины).
func (r *taskRepository) Purge(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = $1 AND deleted_at IS NOT NULL`, id)
	return err
}

func (r *taskRepository) Archive(ctx context.Context, id int64, archivedBy int64, reason string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE tasks
		SET is_archived = TRUE,
		    archived_at = NOW(),
		    archived_by = NULLIF($2, 0),
		    archive_reason = $3,
		    updated_at = NOW()
		WHERE id = $1
	`, id, archivedBy, reason)
	return err
}

// Причины автоархива — их видно в карточке задачи.
const (
	TaskAutoArchiveReasonClosed  = "Автоархив: задача закрыта"
	TaskAutoArchiveReasonOverdue = "Автоархив: срок прошёл"
)

// AutoArchive уводит в архив задачи, которые больше не требуют работы:
// выполненные/отменённые и те, у которых прошёл срок (ТЗ «доработки CRM КУБ»,
// п.11: «после того как выполнена задача, прошёл дедлайн, срок — уходит в
// Архив»). Корзину не трогаем. Задачу можно вернуть кнопкой «Разархивировать».
func (r *taskRepository) AutoArchive(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE tasks
		SET is_archived = TRUE,
		    archived_at = NOW(),
		    archived_by = NULL,
		    archive_reason = CASE
		        WHEN status IN ('done', 'cancelled') THEN $1
		        ELSE $2
		    END,
		    updated_at = NOW()
		WHERE is_archived = FALSE
		  AND deleted_at IS NULL
		  AND (status IN ('done', 'cancelled') OR (due_date IS NOT NULL AND due_date < NOW()))
	`, TaskAutoArchiveReasonClosed, TaskAutoArchiveReasonOverdue)
	if err != nil {
		return 0, fmt.Errorf("auto archive tasks: %w", err)
	}
	return res.RowsAffected()
}

func (r *taskRepository) Unarchive(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE tasks
		SET is_archived = FALSE,
		    archived_at = NULL,
		    archived_by = NULL,
		    archive_reason = NULL,
		    updated_at = NOW()
		WHERE id = $1
	`, id)
	return err
}

func (r *taskRepository) UpdateStatus(ctx context.Context, id int64, to models.TaskStatus) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tasks SET status=$1, updated_at=NOW() WHERE id=$2`, to, id)
	return err
}

func (r *taskRepository) UpdateAssignee(ctx context.Context, id int64, assigneeID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`UPDATE tasks SET assignee_id=$1, updated_at=NOW() WHERE id=$2`, assigneeID, id); err != nil {
		return err
	}
	if err := replaceTaskAssignees(ctx, tx, id, []int64{assigneeID}); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *taskRepository) ListDueForReminder(ctx context.Context, limit int) ([]models.Task, error) {
	q := `
SELECT id, COALESCE(creator_id, 0), COALESCE(assignee_id, 0), branch_id, entity_id, entity_type, title, description,
       due_date, reminder_at, last_reminded_at, priority, status, created_at, updated_at, is_archived, archived_at, archived_by, COALESCE(archive_reason,'')
FROM tasks
WHERE reminder_at IS NOT NULL
  AND is_archived = FALSE
  AND deleted_at IS NULL
  AND reminder_at <= NOW()
  AND (last_reminded_at IS NULL OR last_reminded_at < reminder_at)
  AND status NOT IN ('done','cancelled')
ORDER BY reminder_at ASC
LIMIT $1`
	rows, err := r.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Task
	for rows.Next() {
		var t models.Task
		var branchID sql.NullInt64
		if err := rows.Scan(
			&t.ID, &t.CreatorID, &t.AssigneeID, &branchID, &t.EntityID, &t.EntityType, &t.Title, &t.Description,
			&t.DueDate, &t.ReminderAt, &t.LastRemindedAt, &t.Priority, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.IsArchived, &t.ArchivedAt, &t.ArchivedBy, &t.ArchiveReason,
		); err != nil {
			return nil, err
		}
		if branchID.Valid {
			v := branchID.Int64
			t.BranchID = &v
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.loadAssignees(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *taskRepository) SetReminderFired(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE tasks SET last_reminded_at = NOW(), updated_at=NOW() WHERE id=$1`, id)
	return err
}

// ListDueNotifications returns the user's open tasks that are due for a nag:
// never shown before, shown more than an hour ago, or with a reminder that
// fired after the last nag (ТЗ 04.07.2026, п.4.1).
func (r *taskRepository) ListDueNotifications(ctx context.Context, userID int64) ([]models.Task, error) {
	q := `
SELECT t.id, COALESCE(t.creator_id, 0), COALESCE(t.assignee_id, 0), t.branch_id, t.entity_id, t.entity_type, t.title, t.description,
       t.due_date, t.reminder_at, t.last_reminded_at, t.priority, t.status, t.created_at, t.updated_at, t.is_archived, t.archived_at, t.archived_by, COALESCE(t.archive_reason,'')
FROM tasks t
JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $1
WHERE t.is_archived = FALSE
  AND t.deleted_at IS NULL
  AND t.status NOT IN ('done','cancelled')
  AND (
        ta.last_notified_at IS NULL
     OR ta.last_notified_at <= NOW() - INTERVAL '1 hour'
     OR (t.reminder_at IS NOT NULL AND t.reminder_at <= NOW() AND ta.last_notified_at < t.reminder_at)
  )
ORDER BY t.priority = 'urgent' DESC, t.due_date ASC NULLS LAST, t.created_at ASC`
	rows, err := r.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Task
	for rows.Next() {
		var t models.Task
		var branchID sql.NullInt64
		if err := rows.Scan(
			&t.ID, &t.CreatorID, &t.AssigneeID, &branchID, &t.EntityID, &t.EntityType, &t.Title, &t.Description,
			&t.DueDate, &t.ReminderAt, &t.LastRemindedAt, &t.Priority, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.IsArchived, &t.ArchivedAt, &t.ArchivedBy, &t.ArchiveReason,
		); err != nil {
			return nil, err
		}
		if branchID.Valid {
			v := branchID.Int64
			t.BranchID = &v
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CountOpenForAssignee returns the number of open tasks assigned to the user
// (the badge counter next to "Задачи").
func (r *taskRepository) CountOpenForAssignee(ctx context.Context, userID int64) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM tasks t
JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $1
WHERE t.is_archived = FALSE
  AND t.deleted_at IS NULL
  AND t.status NOT IN ('done','cancelled')`, userID).Scan(&count)
	return count, err
}

// AckNotifications marks the tasks as "nag shown" for this user; the next nag
// fires an hour later while the task stays open.
func (r *taskRepository) AckNotifications(ctx context.Context, userID int64, taskIDs []int64) error {
	if len(taskIDs) == 0 {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
UPDATE task_assignees
SET last_notified_at = NOW()
WHERE user_id = $1 AND task_id = ANY($2)`, userID, pq.Array(taskIDs))
	return err
}

// ListAssignableUsers — работающие (активные и подтверждённые, не удалённые)
// сотрудники всех филиалов для выбора исполнителя задачи. Каждый сотрудник —
// один раз: раньше страница задач брала первые 10 пользователей из /users и
// дописывала текущего, отсюда дубли и «только один филиал» (ТЗ п.11).
func (r *taskRepository) ListAssignableUsers(ctx context.Context) ([]models.TaskAssignee, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT u.id,
		       COALESCE(NULLIF(TRIM(CONCAT_WS(' ', NULLIF(TRIM(u.last_name), ''), NULLIF(TRIM(u.first_name), ''))), ''),
		                NULLIF(TRIM(u.company_name), ''), u.email) AS name,
		       COALESCE(u.role_id, 0), u.branch_id, COALESCE(b.name, '')
		FROM users u
		LEFT JOIN branches b ON b.id = u.branch_id
		WHERE COALESCE(u.is_active, TRUE) = TRUE
		  AND COALESCE(u.is_verified, FALSE) = TRUE
		  AND u.email NOT LIKE 'deleted-%@deleted.local'
		ORDER BY COALESCE(b.name, 'яяя'), name, u.id
	`)
	if err != nil {
		return nil, fmt.Errorf("list task assignees: %w", err)
	}
	defer rows.Close()
	out := []models.TaskAssignee{}
	for rows.Next() {
		var a models.TaskAssignee
		var branchID sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Name, &a.RoleID, &branchID, &a.BranchName); err != nil {
			return nil, err
		}
		if branchID.Valid {
			v := branchID.Int64
			a.BranchID = &v
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
