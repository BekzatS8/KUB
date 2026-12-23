package repositories

import (
	"strings"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// ManagerReport — именованный отчёт сотрудника: редактируемая таблица внутри CRM
// (ТЗ 04.07.2026, п.3). У сотрудника может быть несколько отчётов (миграция 070).
// Content хранит JSON вида {"columns": [...], "rows": [[...], ...]}.
type ManagerReport struct {
	ID        int             `json:"id"`
	UserID    int             `json:"user_id"`
	UserName  string          `json:"user_name,omitempty"`
	Title     string          `json:"title"`
	// Kind — «table» (таблица) или «note» (блокнот, ТЗ «доработки CRM КУБ»,
	// п.12): хранится в content.kind, отдельной колонки нет.
	Kind      string          `json:"kind,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// ManagerReportOwner — строка списка «Отчёты сотрудников»: сотрудник, сколько у
// него отчётов и когда он последний раз что-то в них правил.
type ManagerReportOwner struct {
	UserID      int       `json:"user_id"`
	UserName    string    `json:"user_name"`
	ReportCount int       `json:"report_count"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type ManagerReportRepository struct {
	db *sql.DB
}

func NewManagerReportRepository(db *sql.DB) *ManagerReportRepository {
	return &ManagerReportRepository{db: db}
}

// ListByUser возвращает отчёты сотрудника для списка/выбора. Content не
// выбираем вовсе: таблицы бывают на мегабайты, а списку нужны только имена.
func (r *ManagerReportRepository) ListByUser(ctx context.Context, userID int) ([]*ManagerReport, error) {
	const q = `
		SELECT mr.id, mr.user_id,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email) AS user_name,
		       mr.title, mr.created_at, mr.updated_at, COALESCE(mr.content->>'kind', 'table')
		FROM manager_reports mr
		JOIN users u ON u.id = mr.user_id
		WHERE mr.user_id = $1 AND mr.deleted_at IS NULL
		ORDER BY mr.position ASC NULLS LAST, mr.updated_at DESC, mr.id DESC
	`
	rows, err := r.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list manager reports by user: %w", err)
	}
	defer rows.Close()

	out := []*ManagerReport{}
	for rows.Next() {
		rep := &ManagerReport{}
		if err := rows.Scan(&rep.ID, &rep.UserID, &rep.UserName, &rep.Title, &rep.CreatedAt, &rep.UpdatedAt, &rep.Kind); err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

// GetByID возвращает отчёт с содержимым; nil, если отчёта нет (или он в корзине).
func (r *ManagerReportRepository) GetByID(ctx context.Context, id int) (*ManagerReport, error) {
	return r.getByID(ctx, id, false)
}

// GetByIDInTrash — отчёт из корзины (только удалённый): открыть и скачать его,
// не восстанавливая (замечания заказчика 13.11.2026).
func (r *ManagerReportRepository) GetByIDInTrash(ctx context.Context, id int) (*ManagerReport, error) {
	return r.getByID(ctx, id, true)
}

func (r *ManagerReportRepository) getByID(ctx context.Context, id int, trashed bool) (*ManagerReport, error) {
	cond := "mr.deleted_at IS NULL"
	if trashed {
		cond = "mr.deleted_at IS NOT NULL"
	}
	q := `
		SELECT mr.id, mr.user_id,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email) AS user_name,
		       mr.title, mr.content, mr.created_at, mr.updated_at
		FROM manager_reports mr
		JOIN users u ON u.id = mr.user_id
		WHERE mr.id = $1 AND ` + cond
	rep := &ManagerReport{}
	err := r.db.QueryRowContext(ctx, q, id).Scan(
		&rep.ID, &rep.UserID, &rep.UserName, &rep.Title, &rep.Content, &rep.CreatedAt, &rep.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get manager report: %w", err)
	}
	return rep, nil
}

// Create заводит новый отчёт сотрудника и возвращает его.
func (r *ManagerReportRepository) Create(ctx context.Context, userID int, title string, content json.RawMessage) (*ManagerReport, error) {
	// Новый отчёт встаёт первым в списке — им сразу начинают пользоваться.
	const q = `
		INSERT INTO manager_reports (user_id, title, content, position, created_at, updated_at)
		VALUES ($1, $2, $3,
		        (SELECT COALESCE(MIN(position), 1) - 1
		         FROM manager_reports
		         WHERE user_id = $1 AND deleted_at IS NULL),
		        NOW(), NOW())
		RETURNING id
	`
	var id int
	if err := r.db.QueryRowContext(ctx, q, userID, title, content).Scan(&id); err != nil {
		return nil, fmt.Errorf("create manager report: %w", err)
	}
	return r.GetByID(ctx, id)
}

// Update сохраняет содержимое и название отчёта. Возвращает false, если отчёт
// не найден или принадлежит другому сотруднику — владение проверяем прямо в
// UPDATE, чтобы нельзя было записать в чужой отчёт по его id.
func (r *ManagerReportRepository) Update(ctx context.Context, id, userID int, title string, content json.RawMessage) (bool, error) {
	const q = `
		UPDATE manager_reports
		SET title = $3, content = $4, updated_at = NOW()
		WHERE id = $1 AND user_id = $2
	`
	res, err := r.db.ExecContext(ctx, q, id, userID, title, content)
	if err != nil {
		return false, fmt.Errorf("update manager report: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MoveToFront ставит отчёт первым в списке сотрудника. Вызывается при открытии
// отчёта: «что последним открыто, то и становится первым» (обратная связь
// заказчика 17.09.2026). Позиция считается от текущего минимума, поэтому
// перенумеровывать остальные строки не нужно.
//
// false — отчёта нет, он чужой или лежит в корзине.
func (r *ManagerReportRepository) MoveToFront(ctx context.Context, id, userID int) (bool, error) {
	const q = `
		UPDATE manager_reports
		SET position = (SELECT COALESCE(MIN(position), 1) - 1
		                FROM manager_reports
		                WHERE user_id = $2 AND deleted_at IS NULL)
		WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
	`
	res, err := r.db.ExecContext(ctx, q, id, userID)
	if err != nil {
		return false, fmt.Errorf("move manager report to front: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Reorder задаёт порядок отчётов сотрудника: ids идут в том порядке, в каком
// их расставили в интерфейсе. Чужие id и отчёты из корзины молча игнорируются
// (WHERE user_id), поэтому подсунуть чужой отчёт в свой список нельзя.
func (r *ManagerReportRepository) Reorder(ctx context.Context, userID int, ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("reorder manager reports: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for i, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE manager_reports SET position = $1 WHERE id = $2 AND user_id = $3 AND deleted_at IS NULL`,
			i+1, id, userID); err != nil {
			return fmt.Errorf("reorder manager reports: %w", err)
		}
	}
	// Отчёты, которых не было в запросе (например, созданные в другой вкладке),
	// уезжают в конец, а не остаются с устаревшей позицией впереди.
	if _, err := tx.ExecContext(ctx,
		`UPDATE manager_reports SET position = $1
		 WHERE user_id = $2 AND deleted_at IS NULL AND NOT (id = ANY($3))`,
		len(ids)+1, userID, pq.Array(ids)); err != nil {
		return fmt.Errorf("reorder manager reports tail: %w", err)
	}
	return tx.Commit()
}

// Delete мягко удаляет отчёт сотрудника в корзину. false — отчёта нет или он чужой.
func (r *ManagerReportRepository) Delete(ctx context.Context, id, userID int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE manager_reports SET deleted_at = NOW(), deleted_by = $2 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`,
		id, userID)
	if err != nil {
		return false, fmt.Errorf("delete manager report: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListDeletedByUser возвращает корзину сотрудника (его мягко удалённые отчёты).
func (r *ManagerReportRepository) ListDeletedByUser(ctx context.Context, userID int) ([]*ManagerReport, error) {
	const q = `
		SELECT mr.id, mr.user_id,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email) AS user_name,
		       mr.title, mr.created_at, mr.updated_at
		FROM manager_reports mr
		JOIN users u ON u.id = mr.user_id
		WHERE mr.user_id = $1 AND mr.deleted_at IS NOT NULL
		ORDER BY mr.deleted_at DESC, mr.id DESC
	`
	rows, err := r.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list deleted manager reports by user: %w", err)
	}
	defer rows.Close()
	out := []*ManagerReport{}
	for rows.Next() {
		rep := &ManagerReport{}
		if err := rows.Scan(&rep.ID, &rep.UserID, &rep.UserName, &rep.Title, &rep.CreatedAt, &rep.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

// ListAllDeleted возвращает корзину для админа — все мягко удалённые отчёты.
func (r *ManagerReportRepository) ListAllDeleted(ctx context.Context) ([]*ManagerReport, error) {
	const q = `
		SELECT mr.id, mr.user_id,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email) AS user_name,
		       mr.title, mr.created_at, mr.updated_at
		FROM manager_reports mr
		JOIN users u ON u.id = mr.user_id
		WHERE mr.deleted_at IS NOT NULL
		ORDER BY mr.deleted_at DESC, mr.id DESC
	`
	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list all deleted manager reports: %w", err)
	}
	defer rows.Close()
	out := []*ManagerReport{}
	for rows.Next() {
		rep := &ManagerReport{}
		if err := rows.Scan(&rep.ID, &rep.UserID, &rep.UserName, &rep.Title, &rep.CreatedAt, &rep.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

// Restore возвращает отчёт сотрудника из корзины (проверка владельца в UPDATE).
func (r *ManagerReportRepository) Restore(ctx context.Context, id, userID int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE manager_reports SET deleted_at = NULL, deleted_by = NULL WHERE id = $1 AND user_id = $2 AND deleted_at IS NOT NULL`,
		id, userID)
	if err != nil {
		return false, fmt.Errorf("restore manager report: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RestoreByID возвращает любой отчёт из корзины — для админа.
func (r *ManagerReportRepository) RestoreByID(ctx context.Context, id int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE manager_reports SET deleted_at = NULL, deleted_by = NULL WHERE id = $1 AND deleted_at IS NOT NULL`, id)
	if err != nil {
		return false, fmt.Errorf("restore manager report by id: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Purge окончательно удаляет отчёт сотрудника из корзины (проверка владельца).
func (r *ManagerReportRepository) Purge(ctx context.Context, id, userID int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM manager_reports WHERE id = $1 AND user_id = $2 AND deleted_at IS NOT NULL`, id, userID)
	if err != nil {
		return false, fmt.Errorf("purge manager report: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// PurgeByID окончательно удаляет любой отчёт из корзины — для админа.
func (r *ManagerReportRepository) PurgeByID(ctx context.Context, id int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM manager_reports WHERE id = $1 AND deleted_at IS NOT NULL`, id)
	if err != nil {
		return false, fmt.Errorf("purge manager report by id: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UpdateByID редактирует любой отчёт без проверки владельца — для админа.
func (r *ManagerReportRepository) UpdateByID(ctx context.Context, id int, title string, content json.RawMessage) (bool, error) {
	const q = `UPDATE manager_reports SET title = $2, content = $3, updated_at = NOW() WHERE id = $1`
	res, err := r.db.ExecContext(ctx, q, id, title, content)
	if err != nil {
		return false, fmt.Errorf("update manager report by id: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteByID мягко удаляет любой отчёт в корзину без проверки владельца — для админа.
func (r *ManagerReportRepository) DeleteByID(ctx context.Context, id int, deletedBy int) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE manager_reports SET deleted_at = NOW(), deleted_by = NULLIF($2, 0) WHERE id = $1 AND deleted_at IS NULL`,
		id, deletedBy)
	if err != nil {
		return false, fmt.Errorf("delete manager report by id: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ManagerReportScope — чьи отчёты доступны: отдел (0 — любой), филиал (0 —
// любой); HideManagers — без отчётов руководителей и администраторов.
type ManagerReportScope struct {
	DepartmentID int
	BranchID     int
	HideManagers bool
}

// UserReportInfo — отдел, филиал и роль автора отчёта.
func (r *ManagerReportRepository) UserReportInfo(ctx context.Context, userID int) (dept, branch, role int, err error) {
	err = r.db.QueryRowContext(ctx, `SELECT COALESCE(department_id, 0), COALESCE(branch_id, 0), COALESCE(role_id, 0) FROM users WHERE id = $1`, userID).
		Scan(&dept, &branch, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, nil
	}
	if err != nil {
		return 0, 0, 0, fmt.Errorf("get report author: %w", err)
	}
	return dept, branch, role, nil
}

// ListOwners возвращает сотрудников, у которых есть отчёты, — список для
// руководителя/КК: кто ведёт отчёты, сколько их и когда обновлялись.
func (r *ManagerReportRepository) ListOwners(ctx context.Context) ([]*ManagerReportOwner, error) {
	return r.ListOwnersInScope(ctx, ManagerReportScope{})
}

// ListOwnersInScope — как ListOwners, но в пределах доступной области.
func (r *ManagerReportRepository) ListOwnersInScope(ctx context.Context, scope ManagerReportScope) ([]*ManagerReportOwner, error) {
	const q = `
		SELECT mr.user_id,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email) AS user_name,
		       COUNT(*) AS report_count,
		       MAX(mr.updated_at) AS updated_at
		FROM manager_reports mr
		JOIN users u ON u.id = mr.user_id
		WHERE COALESCE(u.is_active, TRUE) = TRUE AND mr.deleted_at IS NULL
		  -- отчёты системного администратора (role_id=50) приватны: видны только
		  -- ему самому в «Мои отчёты», в списке «Отчёты сотрудников» их нет
		  AND u.role_id <> 50
		  AND ($1 = 0 OR u.department_id = $1)
		  AND ($2 = 0 OR u.branch_id = $2)
		  AND (NOT $3 OR u.role_id <> 40)
		GROUP BY mr.user_id, user_name
		ORDER BY updated_at DESC
	`
	rows, err := r.db.QueryContext(ctx, q, scope.DepartmentID, scope.BranchID, scope.HideManagers)
	if err != nil {
		return nil, fmt.Errorf("list manager report owners: %w", err)
	}
	defer rows.Close()

	out := []*ManagerReportOwner{}
	for rows.Next() {
		o := &ManagerReportOwner{}
		if err := rows.Scan(&o.UserID, &o.UserName, &o.ReportCount, &o.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}


// ManagerReportHit — найденный отчёт: где совпало и фрагмент текста.
type ManagerReportHit struct {
	ID         int       `json:"id"`
	UserID     int       `json:"user_id"`
	UserName   string    `json:"user_name"`
	Title      string    `json:"title"`
	Kind       string    `json:"kind"`
	UpdatedAt  time.Time `json:"updated_at"`
	TitleMatch bool      `json:"title_match"`
	Snippet    string    `json:"snippet,omitempty"`
}

// Search ищет отчёты сотрудников по названию и по тексту внутри (ТЗ
// «доработки CRM КУБ», п.12). Сначала совпадения по названию.
func (r *ManagerReportRepository) Search(ctx context.Context, query string, limit int) ([]*ManagerReportHit, error) {
	return r.SearchInScope(ctx, query, limit, ManagerReportScope{})
}

// SearchInScope — поиск по отчётам сотрудников доступной области.
func (r *ManagerReportRepository) SearchInScope(ctx context.Context, query string, limit int, scope ManagerReportScope) ([]*ManagerReportHit, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []*ManagerReportHit{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	like := "%" + strings.NewReplacer(`%`, `\%`, `_`, `\_`).Replace(q) + "%"
	rows, err := r.db.QueryContext(ctx, `
		SELECT mr.id, mr.user_id,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email),
		       mr.title, COALESCE(mr.content->>'kind', 'table'), mr.updated_at,
		       LOWER(mr.title) LIKE $1 AS title_match,
		       mr.content::text
		FROM manager_reports mr
		JOIN users u ON u.id = mr.user_id
		WHERE mr.deleted_at IS NULL
		  AND (LOWER(mr.title) LIKE $1 OR LOWER(mr.content::text) LIKE $1)
		  AND ($3 = 0 OR (u.department_id = $3 AND u.role_id <> 50))
		  AND ($4 = 0 OR u.branch_id = $4)
		  AND (NOT $5 OR u.role_id NOT IN (40, 50))
		ORDER BY title_match DESC, mr.updated_at DESC
		LIMIT $2
	`, like, limit, scope.DepartmentID, scope.BranchID, scope.HideManagers)
	if err != nil {
		return nil, fmt.Errorf("search manager reports: %w", err)
	}
	defer rows.Close()
	out := []*ManagerReportHit{}
	for rows.Next() {
		h := &ManagerReportHit{}
		var content string
		if err := rows.Scan(&h.ID, &h.UserID, &h.UserName, &h.Title, &h.Kind, &h.UpdatedAt, &h.TitleMatch, &content); err != nil {
			return nil, err
		}
		h.Snippet = reportSnippet(content, q)
		out = append(out, h)
	}
	return out, rows.Err()
}

// reportSnippet — фрагмент текста отчёта вокруг найденного (по ячейкам/тексту).
func reportSnippet(contentJSON, q string) string {
	var c struct {
		Rows [][]string `json:"rows"`
		Text string     `json:"text"`
	}
	if json.Unmarshal([]byte(contentJSON), &c) != nil {
		return ""
	}
	candidates := []string{}
	if c.Text != "" {
		candidates = append(candidates, strings.Split(c.Text, "\n")...)
	}
	for _, row := range c.Rows {
		candidates = append(candidates, strings.Join(row, " · "))
	}
	for _, line := range candidates {
		if strings.Contains(strings.ToLower(line), q) {
			r := []rune(strings.TrimSpace(line))
			if len(r) > 160 {
				r = append(r[:157], '…')
			}
			return string(r)
		}
	}
	return ""
}

// ErrReportNotTable — строки можно переносить только в лист-таблицу, не в
// блокнот.
var ErrReportNotTable = errors.New("report is not a table")

// ErrReportTooLarge — после переноса лист превысил бы предел размера, и
// дальше его нельзя было бы сохранить.
var ErrReportTooLarge = errors.New("report is too large")

// MaxManagerReportBytes — предел размера содержимого листа (тот же, что при
// сохранении).
const MaxManagerReportBytes = 2 << 20

// reportColumnKey — ключ столбца для сопоставления листов: регистр и пробелы не
// важны, «Статус» и «Тип визы» — один столбец (фронт показывает «Статус» как
// «Тип визы»).
func reportColumnKey(name string) string {
	k := strings.ToLower(strings.TrimSpace(name))
	if k == "статус" {
		return "тип визы"
	}
	return k
}

// AppendRows дописывает строки в конец листа сотрудника (перенос/копирование
// строк между листами «Мои отчёты», замечание 04.12.2026). Столбцы
// сопоставляются по названию; столбцы, которых в листе нет, добавляются в
// конец. Порядок вкладок не меняется. Всё — в одной транзакции с блокировкой
// строки, чтобы параллельное сохранение не потеряло перенос.
// false — листа нет, он чужой или в корзине.
func (r *ManagerReportRepository) AppendRows(ctx context.Context, id, userID int, columns []string, rows [][]string) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("append rows: begin: %w", err)
	}
	defer tx.Rollback()

	var raw []byte
	err = tx.QueryRowContext(ctx, `
		SELECT content FROM manager_reports
		WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		FOR UPDATE`, id, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("append rows: load: %w", err)
	}

	// Остальные поля содержимого (ширины и т.п.) сохраняем как есть.
	doc := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("append rows: parse: %w", err)
		}
	}
	var kind string
	if v, ok := doc["kind"]; ok {
		_ = json.Unmarshal(v, &kind)
	}
	if kind == "note" {
		return false, ErrReportNotTable
	}
	var dstCols []string
	var dstRows [][]string
	var widths []json.RawMessage
	if v, ok := doc["columns"]; ok {
		_ = json.Unmarshal(v, &dstCols)
	}
	if v, ok := doc["rows"]; ok {
		_ = json.Unmarshal(v, &dstRows)
	}
	if v, ok := doc["widths"]; ok {
		_ = json.Unmarshal(v, &widths)
	}
	if len(dstCols) == 0 {
		dstCols = append([]string(nil), columns...)
	}

	index := make(map[string]int, len(dstCols))
	for i, c := range dstCols {
		if _, dup := index[reportColumnKey(c)]; !dup {
			index[reportColumnKey(c)] = i
		}
	}
	// куда класть каждый входящий столбец; новые столбцы — в конец листа
	target := make([]int, len(columns))
	for i, c := range columns {
		key := reportColumnKey(c)
		if key == "" {
			target[i] = -1
			continue
		}
		if j, ok := index[key]; ok {
			target[i] = j
			continue
		}
		dstCols = append(dstCols, c)
		index[key] = len(dstCols) - 1
		target[i] = len(dstCols) - 1
	}
	for i := range dstRows {
		for len(dstRows[i]) < len(dstCols) {
			dstRows[i] = append(dstRows[i], "")
		}
	}
	for _, src := range rows {
		row := make([]string, len(dstCols))
		var lost []string
		for i, cell := range src {
			if i < len(target) && target[i] >= 0 {
				if row[target[i]] == "" {
					row[target[i]] = cell
				} else if cell != "" {
					row[target[i]] += "\n" + cell
				}
			} else if strings.TrimSpace(cell) != "" {
				lost = append(lost, cell)
			}
		}
		// ячейки без названия столбца не теряем — дописываем в последний столбец
		if len(lost) > 0 && len(row) > 0 {
			last := len(row) - 1
			row[last] = strings.TrimSpace(strings.Join(append([]string{row[last]}, lost...), "\n"))
		}
		dstRows = append(dstRows, row)
	}
	// ширины новых столбцов фронт подставит по умолчанию — длину не трогаем,
	// если она уже не совпадала
	if len(widths) > 0 && len(widths) < len(dstCols) {
		for len(widths) < len(dstCols) {
			widths = append(widths, json.RawMessage("150"))
		}
		b, _ := json.Marshal(widths)
		doc["widths"] = b
	}
	if doc["columns"], err = json.Marshal(dstCols); err != nil {
		return false, err
	}
	if doc["rows"], err = json.Marshal(dstRows); err != nil {
		return false, err
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return false, err
	}
	if len(out) > MaxManagerReportBytes {
		return false, ErrReportTooLarge
	}
	if _, err := tx.ExecContext(ctx, `UPDATE manager_reports SET content = $3, updated_at = NOW() WHERE id = $1 AND user_id = $2`, id, userID, out); err != nil {
		return false, fmt.Errorf("append rows: update: %w", err)
	}
	return true, tx.Commit()
}

// TransferTo отдаёт отчёт другому сотруднику (обмен отчётами, 21.12.2026):
// отчёт встаёт первым в его списке.
func (r *ManagerReportRepository) TransferTo(ctx context.Context, id, toUserID int) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE manager_reports SET user_id = $2, updated_at = NOW(),
		       position = (SELECT COALESCE(MIN(position), 1) - 1 FROM manager_reports
		                   WHERE user_id = $2 AND deleted_at IS NULL)
		WHERE id = $1 AND deleted_at IS NULL`, id, toUserID)
	if err != nil {
		return false, fmt.Errorf("transfer manager report: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ActiveUserName — имя активного сотрудника ("" — нет такого или заблокирован).
func (r *ManagerReportRepository) ActiveUserName(ctx context.Context, userID int) (string, error) {
	var name string
	err := r.db.QueryRowContext(ctx, `
		SELECT COALESCE(NULLIF(TRIM(CONCAT_WS(' ', last_name, first_name)), ''), email)
		FROM users WHERE id = $1 AND COALESCE(is_active, TRUE)`, userID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}
