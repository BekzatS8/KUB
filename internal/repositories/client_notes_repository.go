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
	CanDelete  bool      `json:"can_delete"`
	// Revisions — прежние варианты текста, старые первыми (замечание 03.12.2026).
	Revisions []ClientNoteRevision `json:"revisions"`
}

// ClientNoteRevision — прежний текст записи: кто и когда его написал, кто и
// когда заменил.
type ClientNoteRevision struct {
	ID         int       `json:"id"`
	Text       string    `json:"text"`
	WriterName string    `json:"writer_name"`
	WrittenAt  time.Time `json:"written_at"`
	EditorName string    `json:"editor_name"`
	EditedAt   time.Time `json:"edited_at"`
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
	n := ClientNote{Revisions: []ClientNoteRevision{}}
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.attachNoteRevisions(ctx, items, `n.client_id = $1`, clientID); err != nil {
		return nil, err
	}
	return items, nil
}

// attachNoteRevisions подгружает прежние варианты текста к записям ленты.
func (r *ClientRepository) attachNoteRevisions(ctx context.Context, items []*ClientNote, where string, arg any) error {
	if len(items) == 0 {
		return nil
	}
	byID := make(map[int]*ClientNote, len(items))
	for _, n := range items {
		byID[n.ID] = n
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT v.note_id, v.id, v.text, `+clientNoteUserName("w")+`, v.written_at, `+clientNoteUserName("e")+`, v.edited_at
		FROM client_note_revisions v
		JOIN client_note_items n ON n.id = v.note_id
		LEFT JOIN users w ON w.id = v.written_by
		LEFT JOIN users e ON e.id = v.edited_by
		WHERE `+where+`
		ORDER BY v.note_id, v.id`, arg)
	if err != nil {
		return fmt.Errorf("list client note revisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var noteID int
		var v ClientNoteRevision
		if err := rows.Scan(&noteID, &v.ID, &v.Text, &v.WriterName, &v.WrittenAt, &v.EditorName, &v.EditedAt); err != nil {
			return fmt.Errorf("scan client note revision: %w", err)
		}
		if n := byID[noteID]; n != nil {
			n.Revisions = append(n.Revisions, v)
		}
	}
	return rows.Err()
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
	if err := r.attachNoteRevisions(ctx, []*ClientNote{n}, `n.id = $1`, noteID); err != nil {
		return nil, err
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

// UpdateNote — правка записи: прежний текст уходит в историю (если текст
// действительно изменился), отмечается время и кто правил.
func (r *ClientRepository) UpdateNote(ctx context.Context, clientID, noteID int, text string, userID int) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("update client note: %w", err)
	}
	defer tx.Rollback()
	var old string
	var writtenBy sql.NullInt64
	var writtenAt time.Time
	err = tx.QueryRowContext(ctx, `
		SELECT text, COALESCE(updated_by, author_id), updated_at
		FROM client_note_items WHERE client_id = $1 AND id = $2 FOR UPDATE`, clientID, noteID).
		Scan(&old, &writtenBy, &writtenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("update client note: %w", err)
	}
	if old == text {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO client_note_revisions (note_id, text, written_by, written_at, edited_by)
		VALUES ($1, $2, $3, $4, NULLIF($5, 0))`, noteID, old, writtenBy, writtenAt, userID); err != nil {
		return fmt.Errorf("save client note revision: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE client_note_items SET text = $3, updated_at = NOW(), updated_by = NULLIF($4, 0)
		WHERE client_id = $1 AND id = $2`, clientID, noteID, text, userID); err != nil {
		return fmt.Errorf("update client note: %w", err)
	}
	return tx.Commit()
}

// DeleteNote — удалить запись вместе с историей правок.
func (r *ClientRepository) DeleteNote(ctx context.Context, clientID, noteID int) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM client_note_items WHERE client_id = $1 AND id = $2`, clientID, noteID)
	if err != nil {
		return false, fmt.Errorf("delete client note: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
