package services

// Внутренний чат как полноценный мессенджер (замечание 02.12.2026): ответы,
// пересылка, отметки (@), реакции, «удалить у себя / у всех», галочки
// прочтения, закрепление, аватар и название группы, статус «в сети».

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"turcompany/internal/models"
	"turcompany/internal/repositories"
)

// SetMessengerRepository подключает функции мессенджера (без него чат работает по-старому).
func (s *ChatService) SetMessengerRepository(r *repositories.ChatMessengerRepository) {
	s.messenger = r
}

// SendOptions — всё, что можно приложить к новому сообщению.
type SendOptions struct {
	Text             string
	Attachments      []string
	AttachmentIDs    []string
	ReplyToID        *int
	ForwardMessageID *int
	MentionIDs       []int
}

// SendMessageEx — отправка с ответом, пересылкой и отметками.
func (s *ChatService) SendMessageEx(chatID, senderID int, in SendOptions) (*models.ChatMessage, map[int]int, error) {
	text := strings.TrimSpace(in.Text)
	attachments := normalizeAttachments(in.Attachments)

	var fwd *models.ChatMessage
	if in.ForwardMessageID != nil {
		if s.messenger == nil {
			return nil, nil, ErrInvalidChatPayload
		}
		src, err := s.messenger.GetMessage(*in.ForwardMessageID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, ErrInvalidChatPayload
			}
			return nil, nil, err
		}
		if src.IsDeleted {
			return nil, nil, ErrInvalidChatPayload
		}
		// Переслать можно только то, что сам видишь.
		if err := s.ensureMember(src.ChatID, senderID); err != nil {
			return nil, nil, err
		}
		fwd = src
		text = src.Text
		attachments = nil
	}

	if text == "" && len(attachments) == 0 && len(in.AttachmentIDs) == 0 && (fwd == nil || len(fwd.Attachments) == 0) {
		return nil, nil, ErrInvalidChatPayload
	}
	if err := s.ensureMember(chatID, senderID); err != nil {
		return nil, nil, err
	}
	if err := s.ensureActiveUser(senderID); err != nil {
		return nil, nil, err
	}

	chat, err := s.repo.GetChatByID(chatID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrChatNotFound
		}
		return nil, nil, err
	}

	var replyTo *int
	if in.ReplyToID != nil && s.messenger != nil {
		src, err := s.messenger.GetMessage(*in.ReplyToID)
		if err != nil || src.ChatID != chatID {
			return nil, nil, ErrInvalidChatPayload
		}
		v := src.ID
		replyTo = &v
	}

	var mentions []int
	if len(in.MentionIDs) > 0 {
		members := map[int]bool{}
		for _, m := range chat.Members {
			members[m] = true
		}
		for _, id := range uniqueInts(in.MentionIDs) {
			if id != senderID && members[id] {
				mentions = append(mentions, id)
			}
		}
	}

	msg, err := s.repo.CreateMessage(chatID, senderID, text, attachments)
	if err != nil {
		return nil, nil, err
	}
	if len(in.AttachmentIDs) > 0 {
		if err := s.repo.AttachToMessage(uniqueStrings(in.AttachmentIDs), msg.ID, chatID, senderID); err != nil {
			return nil, nil, fmt.Errorf("attach to message: %w", err)
		}
	}

	var fwdFrom *int
	if fwd != nil {
		urls, err := s.messenger.CopyAttachments(fwd.ID, chatID, msg.ID, senderID)
		if err != nil {
			return nil, nil, fmt.Errorf("forward attachments: %w", err)
		}
		if len(urls) > 0 {
			if err := s.messenger.SetMessageAttachmentURLs(msg.ID, urls); err != nil {
				return nil, nil, err
			}
			msg.Attachments = urls
		}
		v := fwd.SenderID
		if fwd.ForwardedFromUserID != nil {
			v = *fwd.ForwardedFromUserID
		}
		fwdFrom = &v
	}
	if s.messenger != nil && (replyTo != nil || fwdFrom != nil || len(mentions) > 0) {
		if err := s.messenger.SetMessageMeta(msg.ID, replyTo, fwdFrom, mentions); err != nil {
			return nil, nil, err
		}
		msg.ReplyToID = replyTo
		msg.ForwardedFromUserID = fwdFrom
		msg.MentionIDs = mentions
	}

	unreadByUser := make(map[int]int)
	if err := s.repo.UpdateLastRead(chatID, senderID, msg.ID); err != nil {
		return nil, nil, err
	}
	for _, member := range chat.Members {
		if member == senderID {
			continue
		}
		count, err := s.repo.CountUnread(chatID, member)
		if err != nil {
			return nil, nil, err
		}
		unreadByUser[member] = count
	}
	if err := s.attachSenderProfiles([]*models.ChatMessage{msg}); err != nil {
		return nil, nil, err
	}
	s.fillAttachmentItems([]*models.ChatMessage{msg})
	s.enrichMessages(chatID, senderID, []*models.ChatMessage{msg})
	return msg, unreadByUser, nil
}

// GetMessagesPage — подгрузка более старых сообщений (до beforeID).
func (s *ChatService) GetMessagesPage(chatID, userID, limit, beforeID int) ([]*models.ChatMessage, error) {
	if s.messenger == nil || beforeID <= 0 {
		return s.GetMessages(chatID, userID, limit, 0)
	}
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	messages, err := s.messenger.ListMessagesPage(chatID, userID, limit, beforeID)
	if err != nil {
		return nil, err
	}
	if err := s.attachSenderProfiles(messages); err != nil {
		return nil, err
	}
	s.fillAttachmentItems(messages)
	s.enrichMessages(chatID, userID, messages)
	return messages, nil
}

// GetMessageForViewer — одно сообщение в том виде, как его видит сотрудник (для событий).
func (s *ChatService) GetMessageForViewer(chatID, messageID, viewerID int) (*models.ChatMessage, error) {
	if s.messenger == nil {
		return nil, ErrChatNotFound
	}
	msg, err := s.messenger.GetMessage(messageID)
	if err != nil || msg.ChatID != chatID {
		return nil, ErrChatNotFound
	}
	msgs := []*models.ChatMessage{msg}
	if err := s.attachSenderProfiles(msgs); err != nil {
		return nil, err
	}
	s.fillAttachmentItems(msgs)
	s.enrichMessages(chatID, viewerID, msgs)
	return msg, nil
}

// enrichMessages — цитаты ответов, кто переслал, реакции, закрепы, галочки.
// Ошибки не ломают ленту: сообщение просто покажется без украшений.
func (s *ChatService) enrichMessages(chatID, viewerID int, messages []*models.ChatMessage) {
	if s.messenger == nil || len(messages) == 0 {
		return
	}
	ids := make([]int, 0, len(messages))
	var replyIDs, profileIDs []int
	for _, m := range messages {
		ids = append(ids, m.ID)
		if m.ReplyToID != nil {
			replyIDs = append(replyIDs, *m.ReplyToID)
		}
		if m.ForwardedFromUserID != nil {
			profileIDs = append(profileIDs, *m.ForwardedFromUserID)
		}
	}

	quotes, _ := s.messenger.QuoteSources(uniqueInts(replyIDs))
	for _, q := range quotes {
		profileIDs = append(profileIDs, q.SenderID)
	}
	names := map[int]string{}
	if ids := uniqueInts(profileIDs); len(ids) > 0 {
		if profiles, err := s.repo.GetChatVisibleProfiles(ids); err == nil {
			for id, p := range profiles {
				if p != nil {
					names[id] = p.DisplayName
				}
			}
		}
	}

	reactions, _ := s.messenger.ReactionsByMessageIDs(ids)
	pinned, _ := s.messenger.PinnedMessageIDs(chatID)
	othersRead, _ := s.messenger.OthersLastRead(chatID, viewerID)

	for _, m := range messages {
		if m.ReplyToID != nil {
			if q, ok := quotes[*m.ReplyToID]; ok {
				quote := &models.ChatMessageQuote{ID: q.ID, SenderID: q.SenderID, SenderName: names[q.SenderID], IsDeleted: q.Deleted}
				if !q.Deleted {
					quote.Text = truncateRunes(q.Text, 200)
					quote.AttachmentKind = repositories.AttachmentKind(q.FirstMime)
				}
				m.ReplyTo = quote
			}
		}
		if m.ForwardedFromUserID != nil {
			m.ForwardedFromName = names[*m.ForwardedFromUserID]
		}
		if !m.IsDeleted {
			m.Reactions = reactions[m.ID]
		}
		m.IsPinned = pinned[m.ID]
		m.IsRead = m.SenderID == viewerID && m.ID <= othersRead
	}
}

func nowNano() int64 { return time.Now().UnixNano() }

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// ensureMessageInChat — сообщение принадлежит этому чату и не удалено.
func (s *ChatService) ensureMessageInChat(chatID, messageID int) (*models.ChatMessage, error) {
	if s.messenger == nil {
		return nil, ErrChatNotFound
	}
	msg, err := s.messenger.GetMessage(messageID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatNotFound
		}
		return nil, err
	}
	if msg.ChatID != chatID {
		return nil, ErrChatNotFound
	}
	return msg, nil
}

// HideMessage — «удалить у себя»: остальные участники сообщение видят.
func (s *ChatService) HideMessage(chatID, messageID, userID int) error {
	if err := s.ensureMember(chatID, userID); err != nil {
		return err
	}
	if _, err := s.ensureMessageInChat(chatID, messageID); err != nil {
		return err
	}
	return s.messenger.HideMessage(userID, messageID)
}

// MaxReactionRunes — эмодзи бывают составными (флаги, семьи), но не длиннее.
const MaxReactionRunes = 8

// ReactToMessage ставит (или меняет) реакцию; пустой emoji — снять реакцию.
func (s *ChatService) ReactToMessage(chatID, messageID, userID int, emoji string) ([]models.MessageReaction, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	msg, err := s.ensureMessageInChat(chatID, messageID)
	if err != nil {
		return nil, err
	}
	if msg.IsDeleted {
		return nil, ErrInvalidChatPayload
	}
	emoji = strings.TrimSpace(emoji)
	if emoji == "" {
		err = s.messenger.RemoveReaction(messageID, userID)
	} else {
		if utf8.RuneCountInString(emoji) > MaxReactionRunes || strings.ContainsAny(emoji, "<>\"'&") {
			return nil, ErrInvalidChatPayload
		}
		err = s.messenger.SetReaction(messageID, userID, emoji)
	}
	if err != nil {
		return nil, err
	}
	all, err := s.messenger.ReactionsByMessageIDs([]int{messageID})
	if err != nil {
		return nil, err
	}
	out := all[messageID]
	if out == nil {
		out = []models.MessageReaction{}
	}
	return out, nil
}

// TouchPresence — сотрудник активен (пинг из открытого чата).
func (s *ChatService) TouchPresence(userID int) {
	if s.messenger != nil && userID > 0 {
		_ = s.messenger.TouchPresence(userID)
	}
}

// applyChatListMeta — аватар, моя роль и подпись последнего сообщения в списке чатов.
func (s *ChatService) applyChatListMeta(chats []*models.Chat, userID int) {
	if s.messenger == nil || len(chats) == 0 {
		return
	}
	ids := make([]int, 0, len(chats))
	for _, c := range chats {
		ids = append(ids, c.ID)
	}
	meta, err := s.messenger.ChatListMeta(ids, userID)
	if err != nil {
		return
	}
	for _, c := range chats {
		m, ok := meta[c.ID]
		if !ok {
			continue
		}
		if m.CreatorID > 0 {
			c.CreatorID = m.CreatorID
		}
		c.MyRole = m.MyRole
		if m.AvatarKey != "" && m.AvatarUpdatedAt != nil {
			c.AvatarURL = fmt.Sprintf("/chats/%d/avatar?v=%d", c.ID, m.AvatarUpdatedAt.Unix())
		}
		if m.LastAt != nil {
			c.LastMessageAt = *m.LastAt
			c.LastMessageSenderID = m.LastSenderID
			c.LastMessageKind = m.LastKind
			c.LastMessageText = m.LastText
			if m.LastDeleted {
				c.LastMessageText = "Сообщение удалено"
				c.LastMessageKind = ""
			}
		} else {
			c.LastMessageText = ""
		}
	}
}

// ── группа: кто управляет, аватар, название ──

func (s *ChatService) ensureCanManageGroup(chatID, actorID int, isSystemAdmin bool) (*models.Chat, error) {
	chat, err := s.repo.GetChatByID(chatID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatNotFound
		}
		return nil, err
	}
	if !chat.IsGroup {
		return nil, ErrChatForbidden
	}
	if err := s.ensureChatBranchAccessForChat(chat, actorID); err != nil {
		return nil, err
	}
	if isSystemAdmin {
		return chat, nil
	}
	role, err := s.repo.GetMemberRole(chatID, actorID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotChatMember
		}
		return nil, err
	}
	if role != models.ChatMemberRoleOwner && role != models.ChatMemberRoleAdmin {
		return nil, ErrChatForbidden
	}
	return chat, nil
}

// MaxChatAvatarBytes — аватар группы до 5 МБ.
const MaxChatAvatarBytes = 5 << 20

var chatAvatarTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
}

// SetChatAvatar — новая картинка группы; возвращает её адрес.
func (s *ChatService) SetChatAvatar(chatID, actorID int, isSystemAdmin bool, file *multipart.FileHeader) (string, error) {
	if s.messenger == nil {
		return "", ErrChatForbidden
	}
	if _, err := s.ensureCanManageGroup(chatID, actorID, isSystemAdmin); err != nil {
		return "", err
	}
	if file == nil || file.Size <= 0 {
		return "", ErrInvalidChatPayload
	}
	if file.Size > MaxChatAvatarBytes {
		return "", fmt.Errorf("file is too large")
	}
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if _, ok := chatAvatarTypes[ext]; !ok {
		return "", fmt.Errorf("file type not allowed")
	}
	src, err := file.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()
	key := fmt.Sprintf("chat/%d/avatar-%d%s", chatID, nowNano(), ext)
	if err := s.storage.Save(context.Background(), src, key); err != nil {
		return "", err
	}
	old, err := s.messenger.SetChatAvatar(chatID, key)
	if err != nil {
		_ = s.storage.Delete(context.Background(), key)
		return "", err
	}
	if old != "" && old != key {
		_ = s.storage.Delete(context.Background(), old)
	}
	return fmt.Sprintf("/chats/%d/avatar?v=%d", chatID, nowNano()/1e9), nil
}

// DeleteChatAvatar — убрать картинку группы.
func (s *ChatService) DeleteChatAvatar(chatID, actorID int, isSystemAdmin bool) error {
	if s.messenger == nil {
		return ErrChatForbidden
	}
	if _, err := s.ensureCanManageGroup(chatID, actorID, isSystemAdmin); err != nil {
		return err
	}
	old, err := s.messenger.SetChatAvatar(chatID, "")
	if err != nil {
		return err
	}
	if old != "" {
		_ = s.storage.Delete(context.Background(), old)
	}
	return nil
}

// OpenChatAvatar — файл картинки группы для участника.
func (s *ChatService) OpenChatAvatar(chatID, userID int) (io.ReadSeekCloser, int64, string, error) {
	if s.messenger == nil {
		return nil, 0, "", ErrChatNotFound
	}
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, 0, "", err
	}
	key, err := s.messenger.GetChatAvatarKey(chatID)
	if err != nil || key == "" {
		return nil, 0, "", ErrChatNotFound
	}
	rc, size, err := s.storage.Open(context.Background(), key)
	if err != nil {
		return nil, 0, "", ErrChatNotFound
	}
	mime := chatAvatarTypes[strings.ToLower(filepath.Ext(key))]
	if mime == "" {
		mime = "application/octet-stream"
	}
	return rc, size, mime, nil
}

// RenameChat — новое название группы (1–100 символов).
func (s *ChatService) RenameChat(chatID, actorID int, isSystemAdmin bool, name string) error {
	if s.messenger == nil {
		return ErrChatForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return ErrInvalidChatPayload
	}
	if _, err := s.ensureCanManageGroup(chatID, actorID, isSystemAdmin); err != nil {
		return err
	}
	return s.messenger.RenameChat(chatID, name)
}
