package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ClientNote — запись в ленте примечаний клиента (замечание 02.12.2026).
type ClientNote struct {
	ID         int       `json:"id"`
	ClientID   int       `json:"client_id"`
	Text       string    `json:"text"`
	AuthorID   int       `json:"author_id"`
	AuthorName string    `json:"author_name"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	EditorName string    `json:"editor_name,omitempty"` // правил не автор
	CanEdit    bool      `json:"can_edit"`
}

func clientNoteUserName(alias string) string {
	return fmt.Sprintf(`COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', %[1]s.last_name, %[1]s.first_name)), ''), %[1]s.email, '')`, alias)
}

var clientNoteSelect = `
	SELECT n.id, n.client_id, n.text, COALESCE(n.author_id, 0), ` + clientNoteUserName("a") + `,
	       n.created_at, n.updated_at,
	       CASE WHEN n.updated_by IS DISTINCT FROM n.author_id THEN ` + clientNoteUserName("e") + ` ELSE '' END
	FROM client_note_items n
	LEFT JOIN users a ON a.id = n.author_id
	LEFT JOIN users e ON e.id = n.updated_by`

func scanClientNote(s interface{ Scan(...any) error }) (*ClientNote, error) {
	var n ClientNote
	if err := s.Scan(&n.ID, &n.ClientID, &n.Text, &n.AuthorID, &n.AuthorName, &n.CreatedAt, &n.UpdatedAt, &n.EditorName); err != nil {
		return nil, err
	}
	return &n, nil
}

// ListNotes — лента примечаний клиента, старые сверху.
func (r *ClientRepository) ListNotes(ctx context.Context, clientID int) ([]*ClientNote, error) {
	rows, err := r.db.QueryContext(ctx, clientNoteSelect+` WHERE n.client_id = $1 ORDER BY n.id`, clientID)
	if err != nil {
		return nil, fmt.Errorf("list client notes: %w", err)
	}
	defer rows.Close()
	items := []*ClientNote{}
	for rows.Next() {
		n, err := scanClientNote(rows)
		if err != nil {
			return nil, fmt.Errorf("scan client note: %w", err)
		}
		items = append(items, n)
	}
	return items, rows.Err()
}

// GetNote — запись ленты; nil — нет такой у этого клиента.
func (r *ClientRepository) GetNote(ctx context.Context, clientID, noteID int) (*ClientNote, error) {
	n, err := scanClientNote(r.db.QueryRowContext(ctx, clientNoteSelect+` WHERE n.client_id = $1 AND n.id = $2`, clientID, noteID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get client note: %w", err)
	}
	return n, nil
}

// AddNote — новая запись в ленте.
func (r *ClientRepository) AddNote(ctx context.Context, clientID int, text string, userID int) (int, error) {
	var id int
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO client_note_items (client_id, text, author_id, updated_by)
		VALUES ($1, $2, NULLIF($3, 0), NULLIF($3, 0))
		RETURNING id`, clientID, text, userID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("add client note: %w", err)
	}
	return id, nil
}

// UpdateNote — правка записи; отмечает время и кто правил.
func (r *ClientRepository) UpdateNote(ctx context.Context, clientID, noteID int, text string, userID int) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE client_note_items SET text = $3, updated_at = NOW(), updated_by = NULLIF($4, 0)
		WHERE client_id = $1 AND id = $2`, clientID, noteID, text, userID)
	if err != nil {
		return fmt.Errorf("update client note: %w", err)
	}
	return nil
}
