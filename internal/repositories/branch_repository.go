package repositories

import (
	"database/sql"
	"errors"
	"fmt"

	"turcompany/internal/models"
)

type BranchRepository interface {
	Create(branch *models.Branch) error
	GetByID(id int) (*models.Branch, error)
	List() ([]*models.Branch, error)
	Update(branch *models.Branch) error
	Delete(id int) error
	Usage(id int) ([]BranchUsage, error)
	DeleteMovingTo(id int, targetID *int) error
}

// BranchUsage — сколько записей привязано к филиалу (для удаления).
type BranchUsage struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// ErrBranchInUse — к филиалу привязаны записи, а куда их перенести, не указано.
var ErrBranchInUse = errors.New("branch in use")

// branchRefTables — таблицы со ссылкой на филиал, которые при удалении
// переносятся в выбранный филиал. Ссылки с каскадным удалением
// (wazzup_channel_branches, drive_shares) база уберёт сама.
var branchRefTables = []struct{ table, label string }{
	{"users", "сотрудники"},
	{"leads", "лиды"},
	{"deals", "сделки"},
	{"clients", "клиенты"},
	{"documents", "документы"},
	{"tasks", "задачи"},
	{"chats", "чаты"},
	{"wazzup_channels", "каналы мессенджеров"},
	{"funnels", "воронки"},
	{"telephony_calls", "звонки"},
	{"calendar_events", "события календаря"},
	{"employees", "кадровые карточки"},
}

type branchRepository struct{ db *sql.DB }

func NewBranchRepository(db *sql.DB) BranchRepository { return &branchRepository{db: db} }

func (r *branchRepository) Create(branch *models.Branch) error {
	return r.db.QueryRow(`
		INSERT INTO branches (name, code, address, phone, email, is_active)
		VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING id, created_at, updated_at
	`, branch.Name, branch.Code, nullableString(branch.Address), nullableString(branch.Phone), nullableString(branch.Email), branch.IsActive).
		Scan(&branch.ID, &branch.CreatedAt, &branch.UpdatedAt)
}

func (r *branchRepository) GetByID(id int) (*models.Branch, error) {
	b := &models.Branch{}
	var address, phone, email sql.NullString
	err := r.db.QueryRow(`
		SELECT id, name, code, address, phone, email, is_active, created_at, updated_at
		FROM branches WHERE id=$1
	`, id).Scan(&b.ID, &b.Name, &b.Code, &address, &phone, &email, &b.IsActive, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if address.Valid {
		b.Address = address.String
	}
	if phone.Valid {
		b.Phone = phone.String
	}
	if email.Valid {
		b.Email = email.String
	}
	return b, nil
}

func (r *branchRepository) List() ([]*models.Branch, error) {
	rows, err := r.db.Query(`
		SELECT id, name, code, address, phone, email, is_active, created_at, updated_at
		FROM branches
		ORDER BY id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*models.Branch, 0)
	for rows.Next() {
		b := &models.Branch{}
		var address, phone, email sql.NullString
		if err := rows.Scan(&b.ID, &b.Name, &b.Code, &address, &phone, &email, &b.IsActive, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return nil, err
		}
		if address.Valid {
			b.Address = address.String
		}
		if phone.Valid {
			b.Phone = phone.String
		}
		if email.Valid {
			b.Email = email.String
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *branchRepository) Update(branch *models.Branch) error {
	_, err := r.db.Exec(`
		UPDATE branches
		SET name=$1, code=$2, address=$3, phone=$4, email=$5, is_active=$6, updated_at=NOW()
		WHERE id=$7
	`, branch.Name, branch.Code, nullableString(branch.Address), nullableString(branch.Phone), nullableString(branch.Email), branch.IsActive, branch.ID)
	return err
}

func (r *branchRepository) Delete(id int) error {
	_, err := r.db.Exec(`DELETE FROM branches WHERE id=$1`, id)
	return err
}

// Usage — что привязано к филиалу (только ненулевые строки).
func (r *branchRepository) Usage(id int) ([]BranchUsage, error) {
	out := []BranchUsage{}
	for _, t := range branchRefTables {
		var n int
		// имя таблицы — из фиксированного списка выше
		if err := r.db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %s WHERE branch_id = $1`, t.table), id).Scan(&n); err != nil {
			return nil, fmt.Errorf("branch usage %s: %w", t.table, err)
		}
		if n > 0 {
			out = append(out, BranchUsage{Key: t.table, Label: t.label, Count: n})
		}
	}
	return out, nil
}

// DeleteMovingTo удаляет филиал. Если к нему что-то привязано, всё
// переносится в targetID (одной транзакцией); без targetID — ErrBranchInUse
// (замечание 07.12.2026: филиалы с данными не удалялись, а админ видел
// только «ошибку»).
func (r *branchRepository) DeleteMovingTo(id int, targetID *int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT id FROM branches WHERE id = $1 FOR UPDATE`, id); err != nil {
		return err
	}
	for _, t := range branchRefTables {
		if targetID == nil {
			var exists bool
			if err := tx.QueryRow(fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s WHERE branch_id = $1)`, t.table), id).Scan(&exists); err != nil {
				return fmt.Errorf("branch usage %s: %w", t.table, err)
			}
			if exists {
				return ErrBranchInUse
			}
			continue
		}
		if _, err := tx.Exec(fmt.Sprintf(`UPDATE %s SET branch_id = $2 WHERE branch_id = $1`, t.table), id, *targetID); err != nil {
			return fmt.Errorf("move %s to branch %d: %w", t.table, *targetID, err)
		}
	}
	if targetID != nil {
		// дополнительный филиал канала: если у канала уже есть целевой
		// филиал, дубль уберёт каскад; иначе связь переезжает
		if _, err := tx.Exec(`
			UPDATE wazzup_channel_branches cb SET branch_id = $2
			WHERE cb.branch_id = $1
			  AND NOT EXISTS (SELECT 1 FROM wazzup_channel_branches x WHERE x.channel_id = cb.channel_id AND x.branch_id = $2)
			  AND NOT EXISTS (SELECT 1 FROM wazzup_channels w WHERE w.id = cb.channel_id AND w.branch_id = $2)`, id, *targetID); err != nil {
			return fmt.Errorf("move channel branches: %w", err)
		}
	}
	res, err := tx.Exec(`DELETE FROM branches WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}
