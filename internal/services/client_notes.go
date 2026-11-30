package services

import (
	"context"
	"strings"

	"turcompany/internal/authz"
	"turcompany/internal/repositories"
)

// maxClientNotesRunes — предел длины примечания клиента.
const maxClientNotesRunes = 20000

// GetNotes — примечание клиента тому, кто видит карточку клиента.
func (s *ClientService) GetNotes(ctx context.Context, clientID, userID, roleID int) (*repositories.ClientNotes, error) {
	client, err := s.GetByID(clientID, userID, roleID)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, ErrClientNotFound
	}
	notes, err := s.Repo.GetNotes(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if notes == nil {
		return nil, ErrClientNotFound
	}
	return notes, nil
}

// SaveNotes — примечание в карточке клиента (замечание визового отдела
// 30.11.2026). Сохраняется сразу, без подтверждения администратора, как и
// работа с файлами клиента: это заметки сотрудников, а не данные клиента.
func (s *ClientService) SaveNotes(ctx context.Context, clientID int, notes string, userID, roleID int) (*repositories.ClientNotes, error) {
	if authz.IsReadOnly(roleID) {
		return nil, ErrReadOnly
	}
	client, err := s.GetByID(clientID, userID, roleID)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, ErrClientNotFound
	}
	notes = strings.TrimRight(notes, " \t\r\n")
	if r := []rune(notes); len(r) > maxClientNotesRunes {
		notes = string(r[:maxClientNotesRunes])
	}
	if err := s.Repo.SaveNotes(ctx, clientID, notes, userID); err != nil {
		return nil, err
	}
	return s.Repo.GetNotes(ctx, clientID)
}
