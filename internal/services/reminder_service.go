package services

import (
	"context"
	"errors"
	"time"

	"turcompany/internal/authz"
	"turcompany/internal/repositories"
)

// Всплывающие напоминания о встречах и задачах (замечание 03.12.2026): окно
// появляется, когда наступает время встречи или срабатывает напоминание /
// срок задачи, и не даёт работать, пока сотрудник не ответит: «напомнить
// позже», «ОК» или «перенести».

// reminderWindow — насколько старые напоминания ещё показываем: зашёл в CRM
// после обеда — утренние встречи всплывать не должны.
const reminderWindow = 3 * time.Hour

// ReminderValidationError — понятная сотруднику ошибка ввода.
type ReminderValidationError struct{ Msg string }

func (e *ReminderValidationError) Error() string { return e.Msg }

type ReminderService struct {
	repo *repositories.ReminderRepository
	cal  *repositories.CalendarRepository
}

func NewReminderService(repo *repositories.ReminderRepository, cal *repositories.CalendarRepository) *ReminderService {
	return &ReminderService{repo: repo, cal: cal}
}

func validReminderKind(kind string) bool { return kind == "meeting" || kind == "task" }

// Due — что показать сотруднику сейчас.
func (s *ReminderService) Due(ctx context.Context, userID int) ([]*repositories.ReminderItem, error) {
	return s.repo.Due(ctx, userID, reminderWindow, 20)
}

// Snooze — «напомнить позже» через minutes минут (1…1440).
func (s *ReminderService) Snooze(ctx context.Context, userID int, kind string, itemID int64, triggerAt time.Time, minutes int) error {
	if !validReminderKind(kind) || itemID <= 0 || triggerAt.IsZero() {
		return &ReminderValidationError{Msg: "Некорректное напоминание"}
	}
	if minutes <= 0 {
		minutes = 1
	}
	if minutes > 24*60 {
		minutes = 24 * 60
	}
	return s.repo.Snooze(ctx, userID, kind, itemID, triggerAt, time.Now().Add(time.Duration(minutes)*time.Minute))
}

// Dismiss — «ОК».
func (s *ReminderService) Dismiss(ctx context.Context, userID int, kind string, itemID int64, triggerAt time.Time) error {
	if !validReminderKind(kind) || itemID <= 0 || triggerAt.IsZero() {
		return &ReminderValidationError{Msg: "Некорректное напоминание"}
	}
	return s.repo.Dismiss(ctx, userID, kind, itemID, triggerAt)
}

// Reschedule — «перенести»: встречу переносим на новое время (её видят и
// другие — календарь, карточка лида), напоминание о новом времени придёт
// само. Задачу не трогаем (её срок ставит постановщик) — напоминание
// откладывается до выбранного времени только для этого сотрудника.
func (s *ReminderService) Reschedule(ctx context.Context, userID, roleID int, kind string, itemID int64, triggerAt, at time.Time) error {
	if !validReminderKind(kind) || itemID <= 0 || triggerAt.IsZero() {
		return &ReminderValidationError{Msg: "Некорректное напоминание"}
	}
	now := time.Now()
	if !at.After(now) {
		return &ReminderValidationError{Msg: "Выберите время позже текущего"}
	}
	if at.After(now.AddDate(1, 0, 0)) {
		return &ReminderValidationError{Msg: "Перенести можно не дальше чем на год"}
	}
	if kind == "task" {
		return s.repo.Snooze(ctx, userID, kind, itemID, triggerAt, at)
	}
	ev, err := s.cal.GetByID(ctx, itemID)
	if err != nil {
		return err
	}
	if ev == nil {
		return ErrNotFound
	}
	var branch *int
	if roleID == authz.RoleManagement {
		if branch, err = s.cal.UserBranch(ctx, userID); err != nil {
			return err
		}
	}
	if !canEditCalendarEvent(ev, userID, roleID, branch) {
		return ErrForbidden
	}
	if err := s.repo.MoveMeeting(ctx, itemID, at); err != nil {
		if errors.Is(err, repositories.ErrReminderItemNotFound) {
			return ErrNotFound
		}
		return err
	}
	return s.repo.Dismiss(ctx, userID, kind, itemID, triggerAt)
}
