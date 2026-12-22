package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/repositories"
	"turcompany/internal/storage"
)

// ChatService handles read/send operations for chats without realtime transport.
type ChatService struct {
	repo      repositories.ChatRepository
	userRepo  repositories.UserRepository
	filesRoot string
	storage   storage.Storage
	messenger *repositories.ChatMessengerRepository
}

func NewChatService(repo repositories.ChatRepository, filesRoot string, userRepo repositories.UserRepository, store storage.Storage) *ChatService {
	if store == nil {
		store = storage.NewLocalStorage(filesRoot)
	}
	return &ChatService{repo: repo, userRepo: userRepo, filesRoot: filesRoot, storage: store}
}

func (s *ChatService) ListUserChats(userID int) ([]*models.Chat, error) {
	chats, err := s.repo.ListUserChats(userID)
	if err != nil {
		return nil, err
	}
	chats, err = s.filterChatsByBranchAccess(userID, chats)
	if err != nil {
		return nil, err
	}
	if err := s.attachMemberStatuses(chats, userID); err != nil {
		return nil, err
	}
	if err := s.attachChatProfiles(chats, userID); err != nil {
		return nil, err
	}
	s.applyChatListMeta(chats, userID)
	return chats, nil
}

func (s *ChatService) SearchChats(userID int, query string) ([]*models.Chat, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []*models.Chat{}, nil
	}
	chats, err := s.repo.SearchChats(userID, query)
	if err != nil {
		return nil, err
	}
	chats, err = s.filterChatsByBranchAccess(userID, chats)
	if err != nil {
		return nil, err
	}
	if err := s.attachMemberStatuses(chats, userID); err != nil {
		return nil, err
	}
	if err := s.attachChatProfiles(chats, userID); err != nil {
		return nil, err
	}
	s.applyChatListMeta(chats, userID)
	return chats, nil
}

func (s *ChatService) ListDirectoryUsers(viewerUserID int, query string, limit, offset int) ([]*models.ChatUserDirectoryItem, int, error) {
	query = strings.TrimSpace(query)
	items, total, err := s.repo.ListChatDirectoryUsers(viewerUserID, query, limit, offset)
	if err != nil {
		return nil, 0, err
	}

	// defense-in-depth: even if repository filter changes, never return current user in picker.
	filtered := make([]*models.ChatUserDirectoryItem, 0, len(items))
	viewer, err := s.chatUserForBranchScope(viewerUserID)
	if err != nil {
		return nil, 0, err
	}
	global := canUseAllChatBranches(viewer)
	if !global && viewer.BranchID == nil {
		return nil, 0, ErrChatForbidden
	}
	for _, item := range items {
		if item == nil || item.UserID == viewerUserID {
			continue
		}
		if !global {
			target, err := s.chatUserForBranchScope(item.UserID)
			if err != nil || !sameChatUserBranch(viewer, target) {
				continue
			}
		}
		filtered = append(filtered, item)
	}
	if !global {
		total = len(filtered)
	}
	return filtered, total, nil
}

func (s *ChatService) GetMessages(chatID, userID, limit, offset int) ([]*models.ChatMessage, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	var messages []*models.ChatMessage
	var err error
	if s.messenger != nil && offset == 0 {
		// последние сообщения (а не первые 50), без скрытых «у себя»
		messages, err = s.messenger.ListMessagesPage(chatID, userID, limit, 0)
	} else {
		messages, err = s.repo.ListMessages(chatID, limit, offset)
	}
	if err != nil {
		return nil, err
	}
	if len(messages) > 0 {
		lastID := messages[len(messages)-1].ID
		if err := s.repo.UpdateLastRead(chatID, userID, lastID); err != nil {
			return nil, err
		}
	}
	if err := s.attachSenderProfiles(messages); err != nil {
		return nil, err
	}
	s.fillAttachmentItems(messages)
	s.enrichMessages(chatID, userID, messages)
	return messages, nil
}

// fillAttachmentItems — имя и тип каждого вложения в сообщениях: чат
// показывает фото, видео и голосовые прямо в переписке (замечание 02.12.2026).
// Ошибка выборки не ломает ленту — вложения останутся ссылками.
func (s *ChatService) fillAttachmentItems(messages []*models.ChatMessage) {
	ids := make([]int, 0, len(messages))
	for _, m := range messages {
		if m != nil && !m.IsDeleted && len(m.Attachments) > 0 {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	attached, err := s.repo.GetAttachmentsByMessageIDs(ids)
	if err != nil {
		return
	}
	for _, m := range messages {
		if m != nil && !m.IsDeleted {
			m.AttachmentItems = attached[m.ID]
		}
	}
}

func (s *ChatService) GetMessagesWithAttachments(chatID, userID, limit, offset int) ([]*models.ChatMessage, map[int][]models.AttachmentResponse, error) {
	messages, err := s.GetMessages(chatID, userID, limit, offset)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]int, 0, len(messages))
	for _, m := range messages {
		ids = append(ids, m.ID)
	}
	attached, err := s.repo.GetAttachmentsByMessageIDs(ids)
	if err != nil {
		return nil, nil, err
	}
	return messages, attached, nil
}

func (s *ChatService) SearchMessages(chatID, userID int, query, mode string, limit, offset int) ([]*models.ChatMessage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []*models.ChatMessage{}, nil
	}
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "ilike" {
		messages, err := s.repo.SearchMessagesILIKE(chatID, userID, query, limit, offset)
		if err != nil {
			return nil, err
		}
		if err := s.attachSenderProfiles(messages); err != nil {
			return nil, err
		}
		return messages, nil
	}
	messages, err := s.repo.SearchMessagesFTS(chatID, userID, query, limit, offset)
	if err != nil {
		return nil, err
	}
	if err := s.attachSenderProfiles(messages); err != nil {
		return nil, err
	}
	return messages, nil
}

func (s *ChatService) SendMessage(chatID, senderID int, text string, attachments []string, attachmentIDs []string) (*models.ChatMessage, map[int]int, error) {
	return s.SendMessageEx(chatID, senderID, SendOptions{Text: text, Attachments: attachments, AttachmentIDs: attachmentIDs})
}

func (s *ChatService) UploadAttachment(chatID, userID int, file *multipart.FileHeader) (*models.AttachmentResponse, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, fmt.Errorf("file is required")
	}
	if file.Size > MaxChatAttachmentBytes {
		return nil, fmt.Errorf("file is too large")
	}

	safeName, ext, err := sanitizeAttachmentName(file.Filename)
	if err != nil {
		return nil, err
	}
	mimeType, ok := allowedAttachmentTypes()[ext]
	if !ok {
		return nil, fmt.Errorf("file type not allowed")
	}

	src, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer src.Close()

	// Ключ хранилища — только латиница; имя для людей (с кириллицей) — в БД.
	key := fmt.Sprintf("chat/%d/%d%s", chatID, time.Now().UnixNano(), ext)
	if err := s.storage.Save(context.Background(), src, key); err != nil {
		return nil, err
	}
	att, err := s.repo.CreateAttachment(chatID, userID, safeName, mimeType, file.Size, key)
	if err != nil {
		_ = s.storage.Delete(context.Background(), key)
		return nil, err
	}
	return &models.AttachmentResponse{ID: att.ID, URL: "/attachments/" + att.ID + "/download", FileName: att.FileName, MimeType: att.MimeType, SizeBytes: att.SizeBytes}, nil
}

func (s *ChatService) DownloadAttachment(attachmentID string, userID int) (*models.Attachment, io.ReadSeekCloser, int64, error) {
	att, err := s.repo.GetAttachmentForDownload(attachmentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, 0, ErrChatNotFound
		}
		return nil, nil, 0, err
	}
	if err := s.ensureMember(att.ChatID, userID); err != nil {
		return nil, nil, 0, err
	}
	r, size, err := s.storage.Open(context.Background(), att.StorageKey)
	if err != nil {
		return nil, nil, 0, err
	}
	return att, r, size, nil
}

func (s *ChatService) CreatePersonalChat(user1, user2 int) (*models.Chat, error) {
	if user1 == user2 {
		return nil, ErrDirectChatWithSelf
	}
	if err := s.ensureActiveUser(user1); err != nil {
		return nil, err
	}
	if err := s.ensureTargetUserForPersonalChat(user2); err != nil {
		return nil, err
	}
	if err := s.ensureUsersInChatBranch(user1, []int{user2}); err != nil {
		return nil, err
	}
	existing, err := s.repo.FindPersonalChat(user1, user2)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	members := uniqueInts([]int{user1, user2})
	return s.repo.CreateChat("", false, user1, members)
}

func (s *ChatService) CreateGroupChat(name string, creatorID int, members []int) (*models.Chat, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrGroupChatNameRequired
	}
	members = append(members, creatorID)
	members = uniqueInts(members)
	for _, memberID := range members {
		if err := s.ensureActiveUser(memberID); err != nil {
			return nil, err
		}
	}
	if err := s.ensureUsersInChatBranch(creatorID, members); err != nil {
		return nil, err
	}
	return s.repo.CreateChat(name, true, creatorID, members)
}

func (s *ChatService) LeaveChat(chatID, userID int) error {
	if err := s.ensureMember(chatID, userID); err != nil {
		return err
	}
	return s.repo.RemoveMember(chatID, userID)
}

func (s *ChatService) filterChatsByBranchAccess(userID int, chats []*models.Chat) ([]*models.Chat, error) {
	user, err := s.chatUserForBranchScope(userID)
	if err != nil {
		return nil, err
	}
	if canUseAllChatBranches(user) {
		return chats, nil
	}
	// Сотрудник без филиала видит чаты, где он участник (раньше — ошибка и пустой список).
	filtered := make([]*models.Chat, 0, len(chats))
	for _, chat := range chats {
		if chat == nil || !chatMatchesUserBranch(chat, user) {
			continue
		}
		filtered = append(filtered, chat)
	}
	return filtered, nil
}

func (s *ChatService) ensureChatBranchAccessForChat(chat *models.Chat, userID int) error {
	user, err := s.chatUserForBranchScope(userID)
	if err != nil {
		return err
	}
	if canUseAllChatBranches(user) {
		return nil
	}
	if !chatMatchesUserBranch(chat, user) {
		return ErrChatForbidden
	}
	return nil
}

func (s *ChatService) ensureUsersInChatBranch(actorID int, memberIDs []int) error {
	actor, err := s.chatUserForBranchScope(actorID)
	if err != nil {
		return err
	}
	if canUseAllChatBranches(actor) {
		return nil
	}
	for _, memberID := range memberIDs {
		member, err := s.chatUserForBranchScope(memberID)
		if err != nil {
			return err
		}
		if !sameChatUserBranch(actor, member) {
			return ErrChatForbidden
		}
	}
	return nil
}

func (s *ChatService) chatUserForBranchScope(userID int) (*models.User, error) {
	if s.userRepo == nil {
		return nil, ErrChatForbidden
	}
	user, err := s.userRepo.GetByID(userID)
	if err != nil || user == nil {
		return nil, ErrChatUserNotFound
	}
	return user, nil
}

func canUseAllChatBranches(user *models.User) bool {
	return user != nil && (user.RoleID == authz.RoleManagement || user.RoleID == authz.RoleSystemAdmin)
}

func sameChatUserBranch(a, b *models.User) bool {
	return a != nil && b != nil && a.BranchID != nil && b.BranchID != nil && *a.BranchID == *b.BranchID
}

// chatMatchesUserBranch — чат доступен сотруднику своего филиала или участнику.
// Участник видит чат всегда: админ добавляет в группу сотрудников других
// филиалов, а чат помечен филиалом создателя (или без филиала, если создал
// админ) — участники получали сообщения, но чата в списке не было
// (замечание 22.12.2026).
func chatMatchesUserBranch(chat *models.Chat, user *models.User) bool {
	if chat == nil || user == nil {
		return false
	}
	if contains(chat.Members, user.ID) {
		return true
	}
	return chat.BranchID != nil && user.BranchID != nil && *chat.BranchID == *user.BranchID
}

func contains(slice []int, v int) bool {
	for _, x := range slice {
		if x == v {
			return true
		}
	}
	return false
}

func (s *ChatService) AddMembers(chatID, userID int, memberIDs []int) error {
	if len(memberIDs) == 0 {
		return ErrInvalidChatPayload
	}

	chat, err := s.repo.GetChatByID(chatID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatNotFound
		}
		return err
	}

	// проверяем, что userID – участник чата
	if !contains(chat.Members, userID) {
		return ErrChatForbidden
	}
	if err := s.ensureChatBranchAccessForChat(chat, userID); err != nil {
		return err
	}

	uniq := uniqueInts(memberIDs)
	for _, memberID := range uniq {
		if err := s.ensureActiveUser(memberID); err != nil {
			return err
		}
	}
	if err := s.ensureUsersInChatBranch(userID, uniq); err != nil {
		return err
	}
	return s.repo.AddMembers(chatID, uniq)
}

func (s *ChatService) DeleteChat(chatID, userID int) error {
	chat, err := s.repo.GetChatByID(chatID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatNotFound
		}
		return err
	}
	if err := s.ensureChatBranchAccessForChat(chat, userID); err != nil {
		return err
	}

	if !chat.IsGroup {
		if err := s.ensureMember(chatID, userID); err != nil {
			return err
		}
		return s.repo.DeleteChat(chatID)
	}

	role, err := s.repo.GetMemberRole(chatID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotChatMember
		}
		return err
	}
	if role != models.ChatMemberRoleOwner && role != models.ChatMemberRoleAdmin {
		return ErrChatForbidden
	}
	return s.repo.DeleteChat(chatID)
}

// RemoveMemberByActor удаляет участника из группового чата. Разрешено владельцу
// или админу группы, а также системному администратору (isSystemAdmin).
// Владельца группы удалить нельзя.
func (s *ChatService) RemoveMemberByActor(chatID, targetUserID, actorID int, isSystemAdmin bool) error {
	chat, err := s.repo.GetChatByID(chatID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatNotFound
		}
		return err
	}
	if !chat.IsGroup {
		return ErrChatForbidden // удаление участников — только для групп
	}
	if err := s.ensureChatBranchAccessForChat(chat, actorID); err != nil {
		return err
	}
	// системный админ может всё; иначе актор обязан быть владельцем/админом группы
	if !isSystemAdmin {
		role, err := s.repo.GetMemberRole(chatID, actorID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotChatMember
			}
			return err
		}
		if role != models.ChatMemberRoleOwner && role != models.ChatMemberRoleAdmin {
			return ErrChatForbidden
		}
	}
	// нельзя вышибить владельца группы
	if targetRole, err := s.repo.GetMemberRole(chatID, targetUserID); err == nil && targetRole == models.ChatMemberRoleOwner {
		return ErrChatForbidden
	}
	return s.repo.RemoveMember(chatID, targetUserID)
}

func (s *ChatService) ensureMember(chatID, userID int) error {
	ok, err := s.repo.IsMember(chatID, userID)
	if err != nil {
		return err
	}
	if !ok {
		if _, err := s.repo.GetChatByID(chatID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrChatNotFound
			}
			return err
		}
		return ErrNotChatMember
	}
	chat, err := s.repo.GetChatByID(chatID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatNotFound
		}
		return err
	}
	if err := s.ensureChatBranchAccessForChat(chat, userID); err != nil {
		return err
	}
	return nil
}

func (s *ChatService) GetChatInfo(chatID, userID int) (*models.ChatInfoResponse, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	info, err := s.repo.GetChatInfo(chatID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if _, chatErr := s.repo.GetChatByID(chatID); chatErr != nil {
				if errors.Is(chatErr, sql.ErrNoRows) {
					return nil, ErrChatNotFound
				}
				return nil, chatErr
			}
			return nil, ErrNotChatMember
		}
		return nil, err
	}
	return info, nil
}

func (s *ChatService) GetUserStatus(viewerUserID, targetUserID int) (bool, time.Time, error) {
	viewer, err := s.chatUserForBranchScope(viewerUserID)
	if err != nil {
		return false, time.Time{}, err
	}
	if !canUseAllChatBranches(viewer) {
		target, err := s.chatUserForBranchScope(targetUserID)
		if err != nil {
			return false, time.Time{}, err
		}
		if !sameChatUserBranch(viewer, target) {
			return false, time.Time{}, ErrChatForbidden
		}
	}
	return s.repo.GetOnlineStatus(targetUserID)
}

func (s *ChatService) EnsureMember(chatID, userID int) error {
	return s.ensureMember(chatID, userID)
}

func (s *ChatService) MarkChatRead(chatID, userID int, messageID *int) (int, *models.ChatReadEvent, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return 0, nil, err
	}
	lastReadID, readAt, err := s.repo.MarkChatRead(chatID, userID, messageID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil, ErrChatNotFound
		}
		return 0, nil, err
	}
	count, err := s.repo.CountUnread(chatID, userID)
	if err != nil {
		return 0, nil, err
	}
	evt := &models.ChatReadEvent{Type: "chat:read", ChatID: chatID, UserID: userID, LastReadMessageID: lastReadID, ReadAt: readAt}
	return count, evt, nil
}

func (s *ChatService) ListUnreadChats(userID int) ([]*models.Chat, error) {
	chats, err := s.repo.ListUserChats(userID)
	if err != nil {
		return nil, err
	}
	chats, err = s.filterChatsByBranchAccess(userID, chats)
	if err != nil {
		return nil, err
	}

	var res []*models.Chat
	for _, ch := range chats {
		if ch.UnreadCount > 0 {
			res = append(res, ch)
		}
	}

	if err := s.attachMemberStatuses(res, userID); err != nil {
		return nil, err
	}
	if err := s.attachChatProfiles(res, userID); err != nil {
		return nil, err
	}
	s.applyChatListMeta(res, userID)
	return res, nil
}

func (s *ChatService) attachMemberStatuses(chats []*models.Chat, currentUserID int) error {
	for _, chat := range chats {
		var statuses []models.UserStatus
		var latest time.Time
		online := false
		for _, member := range chat.Members {
			isOnline, lastSeen, err := s.repo.GetOnlineStatus(member)
			if err != nil {
				return err
			}
			statuses = append(statuses, models.UserStatus{UserID: member, IsOnline: isOnline, LastSeen: lastSeen})
			if member != currentUserID && isOnline {
				online = true
			}
			if lastSeen.After(latest) {
				latest = lastSeen
			}
		}
		chat.MemberStatuses = statuses
		chat.Online = online
		chat.LastSeen = latest
	}
	return nil
}

func (s *ChatService) attachChatProfiles(chats []*models.Chat, currentUserID int) error {
	if len(chats) == 0 {
		return nil
	}
	seen := map[int]struct{}{}
	userIDs := make([]int, 0)
	for _, chat := range chats {
		for _, memberID := range chat.Members {
			if _, ok := seen[memberID]; ok {
				continue
			}
			seen[memberID] = struct{}{}
			userIDs = append(userIDs, memberID)
		}
	}
	profiles, err := s.repo.GetChatVisibleProfiles(userIDs)
	if err != nil {
		return err
	}

	for _, chat := range chats {
		statusByUser := make(map[int]models.UserStatus, len(chat.MemberStatuses))
		for _, st := range chat.MemberStatuses {
			statusByUser[st.UserID] = st
		}

		memberProfiles := make([]models.ChatParticipantLite, 0, len(chat.Members))
		var counterparty *models.ChatParticipantLite
		for _, memberID := range chat.Members {
			p, ok := profiles[memberID]
			if !ok || p == nil {
				continue
			}
			item := models.ChatParticipantLite{
				UserID:      p.UserID,
				DisplayName: p.DisplayName,
				RoleCode:    p.RoleCode,
				RoleName:    p.RoleName,
				Email:       p.Email,
			}
			if st, ok := statusByUser[memberID]; ok {
				item.Online = st.IsOnline
				lastSeen := st.LastSeen
				item.LastSeen = &lastSeen
			}
			memberProfiles = append(memberProfiles, item)
			if !chat.IsGroup && memberID != currentUserID {
				cp := item
				counterparty = &cp
			}
		}

		chat.MemberProfiles = memberProfiles
		if chat.IsGroup {
			preview := make([]models.ChatParticipantLite, 0, 3)
			for _, item := range memberProfiles {
				if item.UserID == currentUserID {
					continue
				}
				preview = append(preview, item)
				if len(preview) == 3 {
					break
				}
			}
			chat.ParticipantsPreview = preview
			chat.Counterparty = nil
		} else {
			chat.Counterparty = counterparty
			chat.ParticipantsPreview = nil
		}
	}
	return nil
}

func uniqueInts(values []int) []int {
	seen := make(map[int]struct{}, len(values))
	var result []int
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		result = append(result, v)
	}
	return result
}

func normalizeAttachments(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *ChatService) EditMessage(chatID, messageID, userID int, text string) (*models.ChatMessage, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, ErrInvalidChatPayload
	}
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	msg, err := s.repo.EditMessage(chatID, messageID, userID, text)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatForbidden
		}
		return nil, err
	}
	return msg, nil
}

func (s *ChatService) DeleteMessage(chatID, messageID, userID int) (*models.ChatMessage, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	msg, err := s.repo.DeleteMessage(chatID, messageID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatForbidden
		}
		return nil, err
	}
	return msg, nil
}

func (s *ChatService) PinMessage(chatID, messageID, userID int) (*models.PinResponse, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	var p *models.PinResponse
	var err error
	if s.isPersonalChat(chatID) {
		p, err = s.messenger.PinMessageAnyMember(chatID, messageID, userID)
	} else {
		p, err = s.repo.PinMessage(chatID, messageID, userID)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatForbidden
		}
		return nil, err
	}
	return p, nil
}

func (s *ChatService) UnpinMessage(chatID, messageID, userID int) error {
	if err := s.ensureMember(chatID, userID); err != nil {
		return err
	}
	unpin := func() error { return s.repo.UnpinMessage(chatID, messageID, userID) }
	if s.isPersonalChat(chatID) {
		unpin = func() error { return s.messenger.UnpinMessageAnyMember(chatID, messageID) }
	}
	if err := unpin(); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatForbidden
		}
		return err
	}
	return nil
}

func (s *ChatService) FavoriteMessage(chatID, messageID, userID int) (*models.FavoriteResponse, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	fav, err := s.repo.FavoriteMessage(chatID, messageID, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatForbidden
		}
		return nil, err
	}
	return fav, nil
}

func (s *ChatService) UnfavoriteMessage(chatID, messageID, userID int) error {
	if err := s.ensureMember(chatID, userID); err != nil {
		return err
	}
	if err := s.repo.UnfavoriteMessage(chatID, messageID, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatForbidden
		}
		return err
	}
	return nil
}

func (s *ChatService) ListPins(chatID, userID, limit, offset int) ([]*models.PinResponse, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	if s.messenger != nil {
		return s.messenger.ListPinsWithText(chatID)
	}
	return s.repo.ListPins(chatID, userID, limit, offset)
}

func (s *ChatService) ListFavorites(chatID, userID, limit, offset int) ([]*models.FavoriteResponse, error) {
	if err := s.ensureMember(chatID, userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	return s.repo.ListFavorites(chatID, userID, limit, offset)
}

// MaxChatAttachmentBytes — предел одного вложения во внутреннем чате (видео
// с телефона, замечание 02.12.2026); nginx на проде пропускает до 50 МБ.
const MaxChatAttachmentBytes = 49 << 20

// allowedAttachmentTypes — фото, видео, голосовые и документы (замечание
// 02.12.2026: сотрудники пересылали файлы через телефоны). HTML/SVG и
// исполняемые файлы не принимаются.
func allowedAttachmentTypes() map[string]string {
	return map[string]string{
		".pdf":  "application/pdf",
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".gif":  "image/gif",
		".webp": "image/webp",
		".heic": "image/heic",
		".bmp":  "image/bmp",
		".mp4":  "video/mp4",
		".mov":  "video/quicktime",
		".webm": "video/webm",
		".avi":  "video/x-msvideo",
		".3gp":  "video/3gpp",
		".weba": "audio/webm",
		".ogg":  "audio/ogg",
		".oga":  "audio/ogg",
		".opus": "audio/ogg",
		".mp3":  "audio/mpeg",
		".m4a":  "audio/mp4",
		".wav":  "audio/wav",
		".aac":  "audio/aac",
		".doc":  "application/msword",
		".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		".xls":  "application/vnd.ms-excel",
		".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		".ppt":  "application/vnd.ms-powerpoint",
		".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		".txt":  "text/plain; charset=utf-8",
		".csv":  "text/csv; charset=utf-8",
		".rtf":  "application/rtf",
		".zip":  "application/zip",
		".rar":  "application/vnd.rar",
		".7z":   "application/x-7z-compressed",
	}
}

var badNameChars = regexp.MustCompile(`[^\p{L}\p{N}._ ()-]+`)

// sanitizeAttachmentName — имя файла для людей (кириллица сохраняется) и
// расширение в нижнем регистре.
func sanitizeAttachmentName(name string) (string, string, error) {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if base == "" || base == "." || base == "/" {
		return "", "", fmt.Errorf("invalid filename")
	}
	ext := strings.ToLower(filepath.Ext(base))
	if ext == "" || ext == base {
		return "", "", fmt.Errorf("invalid filename")
	}
	clean := strings.TrimSpace(badNameChars.ReplaceAllString(base, "_"))
	if r := []rune(clean); len(r) > 150 {
		clean = string(r[len(r)-150:])
	}
	return clean, ext, nil
}

func uniqueStrings(v []string) []string {
	seen := make(map[string]struct{}, len(v))
	res := make([]string, 0, len(v))
	for _, s := range v {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		res = append(res, s)
	}
	return res
}

func (s *ChatService) ensureActiveUser(userID int) error {
	if s.userRepo == nil {
		return nil
	}
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		return err
	}
	if user == nil || !user.IsVerified {
		if user == nil {
			return ErrChatUserNotFound
		}
		return ErrChatUserInactive
	}
	return nil
}

func (s *ChatService) ensureTargetUserForPersonalChat(userID int) error {
	if s.userRepo == nil {
		return nil
	}
	user, err := s.userRepo.GetByID(userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTargetUserNotFound
		}
		return err
	}
	if user == nil {
		return ErrTargetUserNotFound
	}
	if !user.IsVerified {
		return ErrTargetUserNotVerified
	}
	return nil
}

func (s *ChatService) attachSenderProfiles(messages []*models.ChatMessage) error {
	if len(messages) == 0 {
		return nil
	}
	userIDs := make([]int, 0, len(messages))
	seen := map[int]struct{}{}
	for _, msg := range messages {
		if _, ok := seen[msg.SenderID]; ok {
			continue
		}
		seen[msg.SenderID] = struct{}{}
		userIDs = append(userIDs, msg.SenderID)
	}
	profiles, err := s.repo.GetChatVisibleProfiles(userIDs)
	if err != nil {
		return err
	}
	for _, msg := range messages {
		msg.SenderProfile = profiles[msg.SenderID]
	}
	return nil
}

// isPersonalChat — личная переписка (в ней закреплять может любой из двоих).
func (s *ChatService) isPersonalChat(chatID int) bool {
	if s.messenger == nil {
		return false
	}
	chat, err := s.repo.GetChatByID(chatID)
	return err == nil && !chat.IsGroup
}
