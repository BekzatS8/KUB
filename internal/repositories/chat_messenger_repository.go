package repositories

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/lib/pq"

	"turcompany/internal/models"
)

// ChatMessengerRepository — функции внутреннего чата как мессенджера
// (замечание 02.12.2026): лента с подгрузкой старых, ответы, пересылка,
// отметки, реакции, «удалить у себя», аватар группы, присутствие «в сети».
// Отдельный тип, чтобы не раздувать интерфейс ChatRepository и его заглушки.
type ChatMessengerRepository struct {
	DB *sql.DB
}

func NewChatMessengerRepository(db *sql.DB) *ChatMessengerRepository {
	return &ChatMessengerRepository{DB: db}
}

// OnlineWindow — сколько после последнего действия сотрудник считается «в сети».
const OnlineWindow = 2 * time.Minute

// onlineSQL — тот же признак в SQL (держать в согласии с OnlineWindow).
const onlineSQL = "INTERVAL '2 minutes'"

const messengerMessageColumns = `m.id, m.chat_id, m.sender_id, m.text, m.attachments, m.created_at, m.edited_at,
       m.deleted_at, m.deleted_by, m.delete_reason, m.reply_to_id, m.forwarded_from_user_id, m.mention_ids`

func scanMessengerMessages(rows *sql.Rows) ([]*models.ChatMessage, error) {
	var out []*models.ChatMessage
	for rows.Next() {
		var (
			msg          models.ChatMessage
			attachments  []byte
			editedAt     sql.NullTime
			deletedAt    sql.NullTime
			deletedBy    sql.NullInt64
			deleteReason sql.NullString
			replyTo      sql.NullInt64
			fwdFrom      sql.NullInt64
			mentions     pq.Int64Array
		)
		if err := rows.Scan(&msg.ID, &msg.ChatID, &msg.SenderID, &msg.Text, &attachments, &msg.CreatedAt, &editedAt,
			&deletedAt, &deletedBy, &deleteReason, &replyTo, &fwdFrom, &mentions); err != nil {
			return nil, err
		}
		if len(attachments) > 0 {
			_ = json.Unmarshal(attachments, &msg.Attachments)
		}
		if msg.Attachments == nil {
			msg.Attachments = []string{}
		}
		if editedAt.Valid {
			t := editedAt.Time
			msg.EditedAt = &t
		}
		if deletedAt.Valid {
			t := deletedAt.Time
			msg.DeletedAt = &t
			msg.IsDeleted = true
			msg.Text = ""
			msg.Attachments = []string{}
		}
		if deletedBy.Valid {
			v := int(deletedBy.Int64)
			msg.DeletedBy = &v
		}
		if deleteReason.Valid {
			v := deleteReason.String
			msg.DeleteReason = &v
		}
		if replyTo.Valid {
			v := int(replyTo.Int64)
			msg.ReplyToID = &v
		}
		if fwdFrom.Valid {
			v := int(fwdFrom.Int64)
			msg.ForwardedFromUserID = &v
		}
		for _, id := range mentions {
			msg.MentionIDs = append(msg.MentionIDs, int(id))
		}
		out = append(out, &msg)
	}
	return out, rows.Err()
}

// ListMessagesPage — последние limit сообщений (или старше beforeID), без
// скрытых этим сотрудником; в хронологическом порядке.
func (r *ChatMessengerRepository) ListMessagesPage(chatID, userID, limit, beforeID int) ([]*models.ChatMessage, error) {
	q := `
SELECT * FROM (
  SELECT ` + messengerMessageColumns + `
  FROM messages m
  WHERE m.chat_id = $1
    AND ($3 <= 0 OR m.id < $3)
    AND NOT EXISTS (SELECT 1 FROM message_hidden h WHERE h.message_id = m.id AND h.user_id = $2)
  ORDER BY m.id DESC
  LIMIT $4
) page ORDER BY id ASC`
	rows, err := r.DB.Query(q, chatID, userID, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessengerMessages(rows)
}

// GetMessage — одно сообщение со всеми полями мессенджера.
func (r *ChatMessengerRepository) GetMessage(messageID int) (*models.ChatMessage, error) {
	rows, err := r.DB.Query(`SELECT `+messengerMessageColumns+` FROM messages m WHERE m.id = $1`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	msgs, err := scanMessengerMessages(rows)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, sql.ErrNoRows
	}
	return msgs[0], nil
}

// QuoteSource — данные для цитаты ответа.
type QuoteSource struct {
	ID        int
	SenderID  int
	Text      string
	Deleted   bool
	FirstMime string
}

func (r *ChatMessengerRepository) QuoteSources(ids []int) (map[int]QuoteSource, error) {
	out := map[int]QuoteSource{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.DB.Query(`
SELECT m.id, m.sender_id, COALESCE(m.text,''), m.deleted_at IS NOT NULL,
       COALESCE((SELECT a.mime_type FROM attachments a WHERE a.message_id = m.id ORDER BY a.created_at LIMIT 1), '')
FROM messages m WHERE m.id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var q QuoteSource
		if err := rows.Scan(&q.ID, &q.SenderID, &q.Text, &q.Deleted, &q.FirstMime); err != nil {
			return nil, err
		}
		out[q.ID] = q
	}
	return out, rows.Err()
}

// SetMessageMeta — ответ, пересылка и отметки нового сообщения.
func (r *ChatMessengerRepository) SetMessageMeta(messageID int, replyTo, fwdFrom *int, mentions []int) error {
	if mentions == nil {
		mentions = []int{}
	}
	_, err := r.DB.Exec(`UPDATE messages SET reply_to_id = $2, forwarded_from_user_id = $3, mention_ids = $4 WHERE id = $1`,
		messageID, nullInt(replyTo), nullInt(fwdFrom), pq.Array(mentions))
	return err
}

func nullInt(v *int) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

// SetMessageAttachmentURLs — ссылки вложений в самом сообщении (после копирования при пересылке).
func (r *ChatMessengerRepository) SetMessageAttachmentURLs(messageID int, urls []string) error {
	if urls == nil {
		urls = []string{}
	}
	b, err := json.Marshal(urls)
	if err != nil {
		return err
	}
	_, err = r.DB.Exec(`UPDATE messages SET attachments = $2 WHERE id = $1`, messageID, b)
	return err
}

// CopyAttachments — пересылка: те же файлы в хранилище, новые записи в чужом чате.
func (r *ChatMessengerRepository) CopyAttachments(srcMessageID, dstChatID, dstMessageID, uploaderID int) ([]string, error) {
	rows, err := r.DB.Query(`
INSERT INTO attachments (chat_id, message_id, uploader_id, file_name, mime_type, size_bytes, storage_driver, storage_key)
SELECT $2, $3, $4, a.file_name, a.mime_type, a.size_bytes, a.storage_driver, a.storage_key
FROM attachments a WHERE a.message_id = $1
ORDER BY a.created_at
RETURNING id::text`, srcMessageID, dstChatID, dstMessageID, uploaderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var urls []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		urls = append(urls, "/attachments/"+id+"/download")
	}
	return urls, rows.Err()
}

// ── реакции ──

func (r *ChatMessengerRepository) SetReaction(messageID, userID int, emoji string) error {
	_, err := r.DB.Exec(`
INSERT INTO message_reactions (message_id, user_id, emoji) VALUES ($1, $2, $3)
ON CONFLICT (message_id, user_id) DO UPDATE SET emoji = EXCLUDED.emoji, created_at = NOW()`, messageID, userID, emoji)
	return err
}

func (r *ChatMessengerRepository) RemoveReaction(messageID, userID int) error {
	_, err := r.DB.Exec(`DELETE FROM message_reactions WHERE message_id = $1 AND user_id = $2`, messageID, userID)
	return err
}

func (r *ChatMessengerRepository) ReactionsByMessageIDs(ids []int) (map[int][]models.MessageReaction, error) {
	out := map[int][]models.MessageReaction{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.DB.Query(`
SELECT message_id, emoji, array_agg(user_id ORDER BY created_at)
FROM message_reactions WHERE message_id = ANY($1)
GROUP BY message_id, emoji
ORDER BY message_id, MIN(created_at)`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			msgID int
			emoji string
			users pq.Int64Array
		)
		if err := rows.Scan(&msgID, &emoji, &users); err != nil {
			return nil, err
		}
		re := models.MessageReaction{Emoji: emoji}
		for _, u := range users {
			re.UserIDs = append(re.UserIDs, int(u))
		}
		out[msgID] = append(out[msgID], re)
	}
	return out, rows.Err()
}

// HideMessage — «удалить у себя».
func (r *ChatMessengerRepository) HideMessage(userID, messageID int) error {
	_, err := r.DB.Exec(`INSERT INTO message_hidden (user_id, message_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, messageID)
	return err
}

// OthersLastRead — до какого сообщения переписку прочитал хоть кто-то, кроме меня
// (галочки «прочитано» у моих сообщений).
func (r *ChatMessengerRepository) OthersLastRead(chatID, userID int) (int, error) {
	var id int
	err := r.DB.QueryRow(`SELECT COALESCE(MAX(last_read_message_id), 0) FROM chat_read_state WHERE chat_id = $1 AND user_id <> $2`,
		chatID, userID).Scan(&id)
	return id, err
}

func (r *ChatMessengerRepository) PinnedMessageIDs(chatID int) (map[int]bool, error) {
	rows, err := r.DB.Query(`SELECT message_id FROM chat_pins WHERE chat_id = $1`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ListPinsWithText — закреплённые сообщения с текстом для плашки.
func (r *ChatMessengerRepository) ListPinsWithText(chatID int) ([]*models.PinResponse, error) {
	rows, err := r.DB.Query(`
SELECT p.message_id, p.pinned_by, p.pinned_at, COALESCE(m.text,''), m.sender_id,
       COALESCE((SELECT a.mime_type FROM attachments a WHERE a.message_id = m.id ORDER BY a.created_at LIMIT 1), '')
FROM chat_pins p
JOIN messages m ON m.id = p.message_id AND m.deleted_at IS NULL
WHERE p.chat_id = $1
ORDER BY p.pinned_at DESC`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*models.PinResponse{}
	for rows.Next() {
		var (
			p    models.PinResponse
			mime string
		)
		if err := rows.Scan(&p.MessageID, &p.PinnedBy, &p.PinnedAt, &p.Text, &p.SenderID, &mime); err != nil {
			return nil, err
		}
		p.AttachmentKind = AttachmentKind(mime)
		out = append(out, &p)
	}
	return out, rows.Err()
}

// AttachmentKind — photo / video / voice / file по типу файла (для подписи «📷 Фото»).
func AttachmentKind(mime string) string {
	m := strings.ToLower(mime)
	switch {
	case m == "":
		return ""
	case strings.HasPrefix(m, "image/"):
		return "photo"
	case strings.HasPrefix(m, "video/"):
		return "video"
	case strings.HasPrefix(m, "audio/"):
		return "voice"
	default:
		return "file"
	}
}

// ── список чатов: аватар, моя роль, последнее сообщение ──

type ChatListMeta struct {
	CreatorID       int
	AvatarKey       string
	AvatarUpdatedAt *time.Time
	MyRole          string
	LastSenderID    int
	LastKind        string
	LastText        string
	LastDeleted     bool
	LastAt          *time.Time
}

func (r *ChatMessengerRepository) ChatListMeta(chatIDs []int, userID int) (map[int]ChatListMeta, error) {
	out := map[int]ChatListMeta{}
	if len(chatIDs) == 0 {
		return out, nil
	}
	rows, err := r.DB.Query(`
SELECT c.id, COALESCE(c.creator_id, 0), COALESCE(c.avatar_key, ''), c.avatar_updated_at,
       COALESCE((SELECT cm.role FROM chat_members cm WHERE cm.chat_id = c.id AND cm.user_id = $2), ''),
       COALESCE(lm.sender_id, 0), COALESCE(lm.text, ''), COALESCE(lm.deleted, false), lm.created_at,
       COALESCE(lm.mime, '')
FROM chats c
LEFT JOIN LATERAL (
    SELECT m.sender_id, m.text, m.deleted_at IS NOT NULL AS deleted, m.created_at,
           (SELECT a.mime_type FROM attachments a WHERE a.message_id = m.id ORDER BY a.created_at LIMIT 1) AS mime
    FROM messages m
    WHERE m.chat_id = c.id
      AND NOT EXISTS (SELECT 1 FROM message_hidden h WHERE h.message_id = m.id AND h.user_id = $2)
    ORDER BY m.id DESC
    LIMIT 1
) lm ON true
WHERE c.id = ANY($1)`, pq.Array(chatIDs), userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id        int
			meta      ChatListMeta
			avatarUpd sql.NullTime
			lastAt    sql.NullTime
			mime      string
		)
		if err := rows.Scan(&id, &meta.CreatorID, &meta.AvatarKey, &avatarUpd, &meta.MyRole,
			&meta.LastSenderID, &meta.LastText, &meta.LastDeleted, &lastAt, &mime); err != nil {
			return nil, err
		}
		if avatarUpd.Valid {
			t := avatarUpd.Time
			meta.AvatarUpdatedAt = &t
		}
		if lastAt.Valid {
			t := lastAt.Time
			meta.LastAt = &t
		}
		meta.LastKind = AttachmentKind(mime)
		out[id] = meta
	}
	return out, rows.Err()
}

// ── группа: аватар и название ──

func (r *ChatMessengerRepository) SetChatAvatar(chatID int, key string) (oldKey string, err error) {
	err = r.DB.QueryRow(`
WITH old AS (SELECT COALESCE(avatar_key, '') AS k FROM chats WHERE id = $1)
UPDATE chats SET avatar_key = NULLIF($2, ''), avatar_updated_at = NOW()
WHERE id = $1
RETURNING (SELECT k FROM old)`, chatID, key).Scan(&oldKey)
	return oldKey, err
}

func (r *ChatMessengerRepository) GetChatAvatarKey(chatID int) (string, error) {
	var key sql.NullString
	err := r.DB.QueryRow(`SELECT avatar_key FROM chats WHERE id = $1`, chatID).Scan(&key)
	return key.String, err
}

func (r *ChatMessengerRepository) RenameChat(chatID int, name string) error {
	_, err := r.DB.Exec(`UPDATE chats SET name = $2 WHERE id = $1`, chatID, name)
	return err
}

// TouchPresence — сотрудник что-то делает в CRM: «в сети» ещё OnlineWindow.
func (r *ChatMessengerRepository) TouchPresence(userID int) error {
	_, err := r.DB.Exec(`
INSERT INTO user_status (user_id, online, last_seen) VALUES ($1, true, NOW())
ON CONFLICT (user_id) DO UPDATE SET online = true, last_seen = NOW()`, userID)
	return err
}

// PinMessageAnyMember — закрепление в личной переписке: может любой из двоих
// (в группах закрепляют только владелец и админы — см. chatRepository.PinMessage).
func (r *ChatMessengerRepository) PinMessageAnyMember(chatID, messageID, userID int) (*models.PinResponse, error) {
	var p models.PinResponse
	err := r.DB.QueryRow(`
INSERT INTO chat_pins (chat_id, message_id, pinned_by)
SELECT $1, m.id, $3 FROM messages m WHERE m.id = $2 AND m.chat_id = $1 AND m.deleted_at IS NULL
ON CONFLICT (chat_id, message_id) DO UPDATE SET pinned_by = EXCLUDED.pinned_by, pinned_at = NOW()
RETURNING message_id, pinned_by, pinned_at`, chatID, messageID, userID).Scan(&p.MessageID, &p.PinnedBy, &p.PinnedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *ChatMessengerRepository) UnpinMessageAnyMember(chatID, messageID int) error {
	_, err := r.DB.Exec(`DELETE FROM chat_pins WHERE chat_id = $1 AND message_id = $2`, chatID, messageID)
	return err
}
