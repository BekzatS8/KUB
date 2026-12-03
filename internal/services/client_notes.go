package services

import (
	"context"
	"errors"
	"strings"

	"turcompany/internal/authz"
	"turcompany/internal/repositories"
)

// maxClientNotesRunes — предел длины одной записи примечания.
const maxClientNotesRunes = 20000

// ErrClientNoteNotFound — записи примечания нет у этого клиента.
var ErrClientNoteNotFound = errors.New("client note not found")

// ErrClientNoteEmpty — пустая запись примечания.
var ErrClientNoteEmpty = errors.New("client note is empty")

func (s *ClientService) checkClientVisible(clientID, userID, roleID int) error {
	client, err := s.GetByID(clientID, userID, roleID)
	if err != nil {
		return err
	}
	if client == nil {
		return ErrClientNotFound
	}
	return nil
}

// canEditClientNote — запись правит её автор; администратор и руководство —
// любую. ОКК только читает.
func canEditClientNote(n *repositories.ClientNote, userID, roleID int) bool {
	if authz.IsReadOnly(roleID) {
		return false
	}
	return n.AuthorID == userID || authz.CanManageSystem(roleID) || roleID == authz.RoleManagement
}

// canDeleteClientNote — удалить запись целиком может только администратор
// (замечание 03.12.2026); остальные правят, и прежний текст остаётся в истории.
func canDeleteClientNote(roleID int) bool {
	return authz.CanManageSystem(roleID)
}

func normalizeClientNote(text string) (string, error) {
	text = strings.TrimRight(text, " \t\r\n")
	if strings.TrimSpace(text) == "" {
		return "", ErrClientNoteEmpty
	}
	if r := []rune(text); len(r) > maxClientNotesRunes {
		text = string(r[:maxClientNotesRunes])
	}
	return text, nil
}

// ListNotes — лента примечаний тому, кто видит карточку клиента.
func (s *ClientService) ListNotes(ctx context.Context, clientID, userID, roleID int) ([]*repositories.ClientNote, error) {
	if err := s.checkClientVisible(clientID, userID, roleID); err != nil {
		return nil, err
	}
	items, err := s.Repo.ListNotes(ctx, clientID)
	if err != nil {
		return nil, err
	}
	for _, n := range items {
		n.CanEdit = canEditClientNote(n, userID, roleID)
		n.CanDelete = canDeleteClientNote(roleID)
	}
	return items, nil
}

// AddNote — новая запись (сразу, без подтверждения администратора: это
// заметки сотрудников, а не данные клиента).
func (s *ClientService) AddNote(ctx context.Context, clientID int, text string, userID, roleID int) (*repositories.ClientNote, error) {
	if authz.IsReadOnly(roleID) {
		return nil, ErrReadOnly
	}
	if err := s.checkClientVisible(clientID, userID, roleID); err != nil {
		return nil, err
	}
	text, err := normalizeClientNote(text)
	if err != nil {
		return nil, err
	}
	id, err := s.Repo.AddNote(ctx, clientID, text, userID)
	if err != nil {
		return nil, err
	}
	return s.noteFor(ctx, clientID, id, userID, roleID)
}

// UpdateNote — правка записи автором (или администратором/руководством).
func (s *ClientService) UpdateNote(ctx context.Context, clientID, noteID int, text string, userID, roleID int) (*repositories.ClientNote, error) {
	if authz.IsReadOnly(roleID) {
		return nil, ErrReadOnly
	}
	if err := s.checkClientVisible(clientID, userID, roleID); err != nil {
		return nil, err
	}
	existing, err := s.Repo.GetNote(ctx, clientID, noteID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrClientNoteNotFound
	}
	if !canEditClientNote(existing, userID, roleID) {
		return nil, ErrForbidden
	}
	text, err = normalizeClientNote(text)
	if err != nil {
		return nil, err
	}
	if err := s.Repo.UpdateNote(ctx, clientID, noteID, text, userID); err != nil {
		return nil, err
	}
	return s.noteFor(ctx, clientID, noteID, userID, roleID)
}

// DeleteNote — удалить запись целиком (только администратор).
func (s *ClientService) DeleteNote(ctx context.Context, clientID, noteID, userID, roleID int) error {
	if !canDeleteClientNote(roleID) {
		return ErrForbidden
	}
	if err := s.checkClientVisible(clientID, userID, roleID); err != nil {
		return err
	}
	ok, err := s.Repo.DeleteNote(ctx, clientID, noteID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrClientNoteNotFound
	}
	return nil
}

func (s *ClientService) noteFor(ctx context.Context, clientID, noteID, userID, roleID int) (*repositories.ClientNote, error) {
	n, err := s.Repo.GetNote(ctx, clientID, noteID)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, ErrClientNoteNotFound
	}
	n.CanEdit = canEditClientNote(n, userID, roleID)
	n.CanDelete = canDeleteClientNote(roleID)
	return n, nil
}
