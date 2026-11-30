package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ClientNotes — примечание в карточке клиента: текст и кто правил последним.
type ClientNotes struct {
	Notes         string     `json:"notes"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	UpdatedByName string     `json:"updated_by_name,omitempty"`
}

// GetNotes — примечание клиента; nil — клиента нет.
func (r *ClientRepository) GetNotes(ctx context.Context, clientID int) (*ClientNotes, error) {
	var n ClientNotes
	var at sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT c.notes, c.notes_updated_at,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email, '')
		FROM clients c
		LEFT JOIN users u ON u.id = c.notes_updated_by
		WHERE c.id = $1`, clientID).Scan(&n.Notes, &at, &n.UpdatedByName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get client notes: %w", err)
	}
	if at.Valid {
		t := at.Time
		n.UpdatedAt = &t
	}
	return &n, nil
}

// SaveNotes сохраняет примечание клиента и отмечает, кто его правил.
func (r *ClientRepository) SaveNotes(ctx context.Context, clientID int, notes string, userID int) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE clients SET notes = $2, notes_updated_at = NOW(), notes_updated_by = NULLIF($3, 0)
		WHERE id = $1`, clientID, notes, userID)
	if err != nil {
		return fmt.Errorf("save client notes: %w", err)
	}
	return nil
}
