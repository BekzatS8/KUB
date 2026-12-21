package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"turcompany/internal/mailclient"
)

// Модуль «Почта» (04.12.2026): ящики сотрудников, папки и кэш писем.

// ErrMailNotFound — ящика, папки или письма нет (или они чужие).
var ErrMailNotFound = errors.New("mail: not found")

// MailAccount — подключённый ящик сотрудника.
type MailAccount struct {
	ID          int
	UserID      int
	Email       string
	DisplayName string
	Username    string
	PasswordEnc []byte
	IMAP        mailclient.Server
	SMTP        mailclient.Server
	Signature   string
	Status      string // ok | auth_error | error
	LastError   string
	LastSyncAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MailFolder — папка ящика.
type MailFolder struct {
	ID          int        `json:"id"`
	AccountID   int        `json:"-"`
	Path        string     `json:"path"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	Delimiter   string     `json:"delimiter"`
	UIDValidity uint32     `json:"-"`
	LastUID     uint32     `json:"-"`
	Total       int        `json:"total"`
	Unread      int        `json:"unread"`
	SyncedAt    *time.Time `json:"synced_at"`
}

// MailMessage — письмо (заголовок; тело — когда загружено).
type MailMessage struct {
	ID              int64                   `json:"id"`
	AccountID       int                     `json:"-"`
	FolderID        int                     `json:"folder_id"`
	UID             uint32                  `json:"-"`
	MessageID       string                  `json:"message_id"`
	InReplyTo       string                  `json:"in_reply_to,omitempty"`
	References      string                  `json:"-"`
	Subject         string                  `json:"subject"`
	From            mailclient.Address      `json:"from"`
	To              []mailclient.Address    `json:"to"`
	Cc              []mailclient.Address    `json:"cc"`
	SentAt          time.Time               `json:"sent_at"`
	Size            int                     `json:"size"`
	Seen            bool                    `json:"seen"`
	Flagged         bool                    `json:"flagged"`
	Answered        bool                    `json:"answered"`
	Important       bool                    `json:"important"`
	HasAttachments  bool                    `json:"has_attachments"`
	Snippet         string                  `json:"snippet"`
	BodyLoaded      bool                    `json:"-"`
	BodyText        string                  `json:"body_text,omitempty"`
	BodyHTML        string                  `json:"body_html,omitempty"`
	HasRemoteImages bool                    `json:"has_remote_images"`
	Attachments     []mailclient.Attachment `json:"attachments"`
}

type MailRepository struct{ db *sql.DB }

func NewMailRepository(db *sql.DB) *MailRepository { return &MailRepository{db: db} }

// ---- ящики ----

const mailAccountCols = `id, user_id, email, display_name, username, password_enc,
	imap_host, imap_port, imap_security, smtp_host, smtp_port, smtp_security,
	signature, status, last_error, last_sync_at, created_at, updated_at`

func scanMailAccount(s interface{ Scan(...any) error }) (*MailAccount, error) {
	var a MailAccount
	var synced sql.NullTime
	err := s.Scan(&a.ID, &a.UserID, &a.Email, &a.DisplayName, &a.Username, &a.PasswordEnc,
		&a.IMAP.Host, &a.IMAP.Port, &a.IMAP.Security, &a.SMTP.Host, &a.SMTP.Port, &a.SMTP.Security,
		&a.Signature, &a.Status, &a.LastError, &synced, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailNotFound
	}
	if err != nil {
		return nil, err
	}
	if synced.Valid {
		t := synced.Time
		a.LastSyncAt = &t
	}
	return &a, nil
}

// AccountByUser — ящик сотрудника: accountID > 0 — этот ящик (только свой),
// 0 — первый подключённый (у сотрудника их может быть несколько, 10.12.2026).
func (r *MailRepository) AccountByUser(ctx context.Context, userID, accountID int) (*MailAccount, error) {
	if accountID > 0 {
		return scanMailAccount(r.db.QueryRowContext(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts WHERE user_id = $1 AND id = $2`, userID, accountID))
	}
	return scanMailAccount(r.db.QueryRowContext(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts WHERE user_id = $1 ORDER BY id LIMIT 1`, userID))
}

// AccountsByUser — все ящики сотрудника в порядке подключения.
func (r *MailRepository) AccountsByUser(ctx context.Context, userID int) ([]*MailAccount, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts WHERE user_id = $1 ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MailAccount
	for rows.Next() {
		a, err := scanMailAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// InboxUnreadByAccount — непрочитанные во «Входящих» каждого ящика сотрудника.
func (r *MailRepository) InboxUnreadByAccount(ctx context.Context, userID int) (map[int]int, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.id, COALESCE(SUM(f.unread), 0) FROM mail_accounts a
		LEFT JOIN mail_folders f ON f.account_id = a.id AND f.role = 'inbox'
		WHERE a.user_id = $1 GROUP BY a.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int{}
	for rows.Next() {
		var id, n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// MessageAccount — ящик, в котором лежит письмо; только среди ящиков сотрудника.
func (r *MailRepository) MessageAccount(ctx context.Context, userID int, id int64) (int, error) {
	var accountID int
	err := r.db.QueryRowContext(ctx, `
		SELECT m.account_id FROM mail_messages m JOIN mail_accounts a ON a.id = m.account_id
		WHERE m.id = $2 AND a.user_id = $1`, userID, id).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrMailNotFound
	}
	return accountID, err
}

// ListAccounts — все ящики (для фоновой проверки почты).
func (r *MailRepository) ListAccounts(ctx context.Context) ([]*MailAccount, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+mailAccountCols+` FROM mail_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MailAccount
	for rows.Next() {
		a, err := scanMailAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveAccount добавляет ящик (a.ID == 0) или заменяет настройки своего ящика
// a.ID. Если сменился адрес или сервер — старый кэш писем удаляется.
func (r *MailRepository) SaveAccount(ctx context.Context, a *MailAccount) (*MailAccount, error) {
	if a.ID == 0 {
		return scanMailAccount(r.db.QueryRowContext(ctx, `
			INSERT INTO mail_accounts (user_id, email, display_name, username, password_enc,
				imap_host, imap_port, imap_security, smtp_host, smtp_port, smtp_security, signature, status, last_error)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'ok','')
			RETURNING `+mailAccountCols,
			a.UserID, a.Email, a.DisplayName, a.Username, a.PasswordEnc,
			a.IMAP.Host, a.IMAP.Port, a.IMAP.Security, a.SMTP.Host, a.SMTP.Port, a.SMTP.Security, a.Signature))
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var oldEmail, oldHost string
	err = tx.QueryRowContext(ctx, `SELECT email, imap_host FROM mail_accounts WHERE id = $1 AND user_id = $2 FOR UPDATE`, a.ID, a.UserID).Scan(&oldEmail, &oldHost)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailNotFound
	}
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(oldEmail, a.Email) || !strings.EqualFold(oldHost, a.IMAP.Host) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_folders WHERE account_id = $1`, a.ID); err != nil {
			return nil, err
		}
	}
	row := tx.QueryRowContext(ctx, `
		UPDATE mail_accounts SET
			email = $3, display_name = $4, username = $5, password_enc = $6,
			imap_host = $7, imap_port = $8, imap_security = $9,
			smtp_host = $10, smtp_port = $11, smtp_security = $12,
			signature = $13, status = 'ok', last_error = '', updated_at = NOW()
		WHERE id = $1 AND user_id = $2
		RETURNING `+mailAccountCols,
		a.ID, a.UserID, a.Email, a.DisplayName, a.Username, a.PasswordEnc,
		a.IMAP.Host, a.IMAP.Port, a.IMAP.Security, a.SMTP.Host, a.SMTP.Port, a.SMTP.Security, a.Signature)
	saved, err := scanMailAccount(row)
	if err != nil {
		return nil, err
	}
	return saved, tx.Commit()
}

// UpdateSignature — только подпись и имя отправителя (без проверки ящика).
func (r *MailRepository) UpdateSignature(ctx context.Context, userID, accountID int, signature, displayName string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE mail_accounts SET signature = $3, display_name = $4, updated_at = NOW() WHERE user_id = $1 AND id = $2`, userID, accountID, signature, displayName)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrMailNotFound
	}
	return nil
}

func (r *MailRepository) DeleteAccount(ctx context.Context, userID, accountID int) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM mail_accounts WHERE user_id = $1 AND id = $2`, userID, accountID)
	return err
}

// SetAccountStatus — итог последней связи с ящиком.
func (r *MailRepository) SetAccountStatus(ctx context.Context, id int, status, lastErr string, synced bool) error {
	q := `UPDATE mail_accounts SET status = $2, last_error = $3 WHERE id = $1`
	if synced {
		q = `UPDATE mail_accounts SET status = $2, last_error = $3, last_sync_at = NOW() WHERE id = $1`
	}
	_, err := r.db.ExecContext(ctx, q, id, status, lastErr)
	return err
}

// ---- папки ----

const mailFolderCols = `id, account_id, path, name, role, delimiter, uid_validity, last_uid, total, unread, synced_at`

func scanMailFolder(s interface{ Scan(...any) error }) (*MailFolder, error) {
	var f MailFolder
	var uv, lu int64
	var synced sql.NullTime
	err := s.Scan(&f.ID, &f.AccountID, &f.Path, &f.Name, &f.Role, &f.Delimiter, &uv, &lu, &f.Total, &f.Unread, &synced)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailNotFound
	}
	if err != nil {
		return nil, err
	}
	f.UIDValidity, f.LastUID = uint32(uv), uint32(lu)
	if synced.Valid {
		t := synced.Time
		f.SyncedAt = &t
	}
	return &f, nil
}

func (r *MailRepository) ListFolders(ctx context.Context, accountID int) ([]*MailFolder, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+mailFolderCols+` FROM mail_folders WHERE account_id = $1 ORDER BY path`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MailFolder
	for rows.Next() {
		f, err := scanMailFolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *MailRepository) Folder(ctx context.Context, accountID, folderID int) (*MailFolder, error) {
	return scanMailFolder(r.db.QueryRowContext(ctx, `SELECT `+mailFolderCols+` FROM mail_folders WHERE account_id = $1 AND id = $2`, accountID, folderID))
}

func (r *MailRepository) FolderByRole(ctx context.Context, accountID int, role string) (*MailFolder, error) {
	return scanMailFolder(r.db.QueryRowContext(ctx, `SELECT `+mailFolderCols+` FROM mail_folders WHERE account_id = $1 AND role = $2 ORDER BY id LIMIT 1`, accountID, role))
}

// ReplaceFolders приводит список папок к тому, что на сервере: новые
// добавляет, пропавшие удаляет (вместе с их письмами).
func (r *MailRepository) ReplaceFolders(ctx context.Context, accountID int, folders []mailclient.Folder) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	paths := make([]string, 0, len(folders))
	for _, f := range folders {
		if f.NoSelect {
			continue
		}
		paths = append(paths, f.Path)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO mail_folders (account_id, path, name, role, delimiter) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (account_id, path) DO UPDATE SET name = EXCLUDED.name, role = EXCLUDED.role, delimiter = EXCLUDED.delimiter`,
			accountID, f.Path, f.Name, f.Role, f.Delim); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_folders WHERE account_id = $1 AND NOT (path = ANY($2))`, accountID, pq.Array(paths)); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveFolderState — счётчики и отметка синхронизации папки.
func (r *MailRepository) SaveFolderState(ctx context.Context, f *MailFolder) error {
	_, err := r.db.ExecContext(ctx, `UPDATE mail_folders SET uid_validity = $2, last_uid = $3, total = $4, unread = $5, synced_at = NOW() WHERE id = $1`,
		f.ID, int64(f.UIDValidity), int64(f.LastUID), f.Total, f.Unread)
	return err
}

// ResetFolder — сервер перенумеровал письма (сменился UIDVALIDITY): кэш папки
// заново.
func (r *MailRepository) ResetFolder(ctx context.Context, folderID int) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM mail_messages WHERE folder_id = $1`, folderID)
	return err
}

// InboxUnread — непрочитанные во «Входящих» (для значка в меню).
func (r *MailRepository) InboxUnread(ctx context.Context, userID int) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(f.unread), 0) FROM mail_folders f
		JOIN mail_accounts a ON a.id = f.account_id
		WHERE a.user_id = $1 AND f.role = 'inbox'`, userID).Scan(&n)
	return n, err
}

// ---- письма ----

// UpsertHeaders сохраняет заголовки писем (новые — добавляет, у известных
// обновляет флаги).
func (r *MailRepository) UpsertHeaders(ctx context.Context, accountID, folderID int, hs []mailclient.Header) error {
	if len(hs) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO mail_messages (account_id, folder_id, uid, message_id, in_reply_to, subject,
			from_name, from_addr, to_addrs, cc_addrs, sent_at, size, seen, flagged, answered, has_attachments, important)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (folder_id, uid) DO UPDATE SET seen = EXCLUDED.seen, flagged = EXCLUDED.flagged, answered = EXCLUDED.answered,
			important = EXCLUDED.important`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, h := range hs {
		to, _ := json.Marshal(nonNilAddrs(h.To))
		cc, _ := json.Marshal(nonNilAddrs(h.Cc))
		date := h.Date
		if date.IsZero() {
			date = time.Now()
		}
		if _, err := stmt.ExecContext(ctx, accountID, folderID, int64(h.UID), cleanText(h.MessageID), cleanText(h.InReplyTo),
			cleanText(h.Subject), cleanText(h.From.Name), cleanText(h.From.Email), string(to), string(cc), date, h.Size,
			h.Seen, h.Flagged, h.Answered, h.HasAttachments, h.Important); err != nil {
			return fmt.Errorf("upsert uid %d: %w", h.UID, err)
		}
	}
	return tx.Commit()
}

func nonNilAddrs(a []mailclient.Address) []mailclient.Address {
	if a == nil {
		return []mailclient.Address{}
	}
	return a
}

// cleanText — Postgres не принимает нулевой байт в тексте.
func cleanText(s string) string { return strings.ReplaceAll(s, "\x00", "") }

// KnownUIDs — UID писем папки в кэше.
func (r *MailRepository) KnownUIDs(ctx context.Context, folderID int) ([]uint32, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT uid FROM mail_messages WHERE folder_id = $1`, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint32
	for rows.Next() {
		var u int64
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, uint32(u))
	}
	return out, rows.Err()
}

// ApplyFlags обновляет флаги известных писем и удаляет те, которых на
// сервере больше нет.
func (r *MailRepository) ApplyFlags(ctx context.Context, folderID int, flags map[uint32]mailclient.Flags, gone []uint32) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(gone) > 0 {
		ids := make([]int64, len(gone))
		for i, u := range gone {
			ids[i] = int64(u)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_messages WHERE folder_id = $1 AND uid = ANY($2)`, folderID, pq.Array(ids)); err != nil {
			return err
		}
	}
	if len(flags) > 0 {
		stmt, err := tx.PrepareContext(ctx, `UPDATE mail_messages SET seen = $3, flagged = $4, answered = $5, important = $6
			WHERE folder_id = $1 AND uid = $2 AND (seen, flagged, answered, important) IS DISTINCT FROM ($3, $4, $5, $6)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for uid, f := range flags {
			if _, err := stmt.ExecContext(ctx, folderID, int64(uid), f.Seen, f.Flagged, f.Answered, f.Important); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

const mailMessageListCols = `id, account_id, folder_id, uid, message_id, in_reply_to, references_hdr, subject,
	from_name, from_addr, to_addrs, cc_addrs, sent_at, size, seen, flagged, answered, has_attachments, snippet,
	body_loaded, has_remote_images, attachments, important`

func scanMailMessage(s interface{ Scan(...any) error }, withBody bool) (*MailMessage, error) {
	var m MailMessage
	var uid int64
	var to, cc, atts []byte
	dest := []any{&m.ID, &m.AccountID, &m.FolderID, &uid, &m.MessageID, &m.InReplyTo, &m.References, &m.Subject,
		&m.From.Name, &m.From.Email, &to, &cc, &m.SentAt, &m.Size, &m.Seen, &m.Flagged, &m.Answered, &m.HasAttachments, &m.Snippet,
		&m.BodyLoaded, &m.HasRemoteImages, &atts, &m.Important}
	if withBody {
		dest = append(dest, &m.BodyText, &m.BodyHTML)
	}
	err := s.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailNotFound
	}
	if err != nil {
		return nil, err
	}
	m.UID = uint32(uid)
	_ = json.Unmarshal(to, &m.To)
	_ = json.Unmarshal(cc, &m.Cc)
	_ = json.Unmarshal(atts, &m.Attachments)
	m.To, m.Cc = nonNilAddrs(m.To), nonNilAddrs(m.Cc)
	if m.Attachments == nil {
		m.Attachments = []mailclient.Attachment{}
	}
	return &m, nil
}

// ListMessages — письма папки, новые сверху; q — поиск по теме, отправителю,
// получателям и началу текста.
func (r *MailRepository) ListMessages(ctx context.Context, folderID int, q string, limit, offset int) ([]*MailMessage, int, error) {
	return r.listMessages(ctx, `folder_id = $1`, folderID, q, limit, offset)
}

// ListMessagesView — «Избранное» (view=starred) или «Важное» (view=important)
// по всем папкам ящика (21.12.2026).
func (r *MailRepository) ListMessagesView(ctx context.Context, accountID int, view, q string, limit, offset int) ([]*MailMessage, int, error) {
	cond := `account_id = $1 AND flagged`
	if view == "important" {
		cond = `account_id = $1 AND important`
	}
	return r.listMessages(ctx, cond, accountID, q, limit, offset)
}

// MessagesByIDs — письма ящика по списку id (массовые действия).
func (r *MailRepository) MessagesByIDs(ctx context.Context, accountID int, ids []int64) ([]*MailMessage, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+mailMessageListCols+` FROM mail_messages WHERE account_id = $1 AND id = ANY($2)`, accountID, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*MailMessage{}
	for rows.Next() {
		m, err := scanMailMessage(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetImportant — «Важное» в кэше.
func (r *MailRepository) SetImportant(ctx context.Context, id int64, on bool) error {
	_, err := r.db.ExecContext(ctx, `UPDATE mail_messages SET important = $2 WHERE id = $1`, id, on)
	return err
}

func (r *MailRepository) listMessages(ctx context.Context, where string, key any, q string, limit, offset int) ([]*MailMessage, int, error) {
	args := []any{key}
	if q = strings.TrimSpace(q); q != "" {
		args = append(args, "%"+strings.ToLower(q)+"%")
		where += ` AND (LOWER(subject) LIKE $2 OR LOWER(from_name) LIKE $2 OR LOWER(from_addr) LIKE $2
			OR LOWER(to_addrs::text) LIKE $2 OR LOWER(snippet) LIKE $2)`
	}
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_messages WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf(`SELECT %s FROM mail_messages WHERE %s ORDER BY sent_at DESC, uid DESC LIMIT $%d OFFSET $%d`,
		mailMessageListCols, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*MailMessage{}
	for rows.Next() {
		m, err := scanMailMessage(rows, false)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// Message — письмо ящика с текстом (если уже загружен).
func (r *MailRepository) Message(ctx context.Context, accountID int, id int64) (*MailMessage, error) {
	return scanMailMessage(r.db.QueryRowContext(ctx, `SELECT `+mailMessageListCols+`, body_text, body_html
		FROM mail_messages WHERE account_id = $1 AND id = $2`, accountID, id), true)
}

// SaveBody — текст письма загружен с сервера.
func (r *MailRepository) SaveBody(ctx context.Context, id int64, b *mailclient.Body, snippet string) error {
	atts, _ := json.Marshal(b.Attachments)
	if b.Attachments == nil {
		atts = []byte("[]")
	}
	_, err := r.db.ExecContext(ctx, `UPDATE mail_messages SET body_loaded = TRUE, body_text = $2, body_html = $3,
		has_remote_images = $4, attachments = $5, references_hdr = $6, snippet = $7, has_attachments = $8 WHERE id = $1`,
		id, cleanText(b.Text), cleanText(b.HTML), b.HasRemoteImages, string(atts), cleanText(b.References), cleanText(snippet), len(b.Attachments) > 0)
	return err
}

// SetMessageFlags — флаги письма в кэше (после изменения на сервере).
func (r *MailRepository) SetMessageFlags(ctx context.Context, id int64, seen, flagged, answered bool) error {
	_, err := r.db.ExecContext(ctx, `UPDATE mail_messages SET seen = $2, flagged = $3, answered = $4 WHERE id = $1`, id, seen, flagged, answered)
	return err
}

// AdjustUnread — поправить счётчик папки, не дожидаясь синхронизации.
func (r *MailRepository) AdjustUnread(ctx context.Context, folderID, delta int) error {
	_, err := r.db.ExecContext(ctx, `UPDATE mail_folders SET unread = GREATEST(unread + $2, 0) WHERE id = $1`, folderID, delta)
	return err
}

// DeleteMessage убирает письмо из кэша (перенесено или удалено на сервере).
func (r *MailRepository) DeleteMessage(ctx context.Context, m *MailMessage) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_messages WHERE id = $1`, m.ID); err != nil {
		return err
	}
	unread := 0
	if !m.Seen {
		unread = 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mail_folders SET total = GREATEST(total - 1, 0), unread = GREATEST(unread - $2, 0) WHERE id = $1`, m.FolderID, unread); err != nil {
		return err
	}
	return tx.Commit()
}
