package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ReminderItem — напоминание, которое пора показать сотруднику: встреча, у
// которой наступило время, или задача, у которой сработало напоминание или
// наступил срок (замечание 03.12.2026).
type ReminderItem struct {
	Kind        string     `json:"kind"`   // meeting | task
	ID          int64      `json:"id"`     // id встречи / задачи
	Reason      string     `json:"reason"` // meeting | reminder | due
	TriggerAt   time.Time  `json:"trigger_at"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	StartsAt    *time.Time `json:"starts_at,omitempty"`
	EndsAt      *time.Time `json:"ends_at,omitempty"`
	DueDate     *time.Time `json:"due_date,omitempty"`
	Priority    string     `json:"priority,omitempty"`
	LeadID      *int64     `json:"lead_id,omitempty"`
	LeadTitle   string     `json:"lead_title,omitempty"`
	ClientID    *int64     `json:"client_id,omitempty"`
}

type ReminderRepository struct{ db *sql.DB }

func NewReminderRepository(db *sql.DB) *ReminderRepository { return &ReminderRepository{db: db} }

// Due — напоминания сотрудника, которые пора показать сейчас: время
// наступило не раньше window назад (чтобы после долгого отсутствия не
// вываливать старьё) и сотрудник их ещё не закрыл; отложенные — когда
// подошло время, до которого отложили.
func (r *ReminderRepository) Due(ctx context.Context, userID int, window time.Duration, limit int) ([]*ReminderItem, error) {
	rows, err := r.db.QueryContext(ctx, `
WITH items AS (
    SELECT 'meeting'::text AS kind, e.id::bigint AS id, 'meeting'::text AS reason, e.starts_at AS trigger_at,
           e.title, COALESCE(e.description, '') AS description, e.starts_at, e.ends_at,
           NULL::timestamptz AS due_date, ''::text AS priority,
           e.lead_id::bigint AS lead_id, COALESCE(l.title, '') AS lead_title, e.client_id::bigint AS client_id
    FROM calendar_events e
    LEFT JOIN leads l ON l.id = e.lead_id
    WHERE e.owner_id = $1 AND e.deleted_at IS NULL
      AND e.starts_at <= NOW() AND e.starts_at > NOW() - INTERVAL '30 days'
  UNION ALL
    SELECT 'task', t.id, x.reason, x.at,
           t.title, COALESCE(t.description, ''), NULL, NULL,
           t.due_date, COALESCE(t.priority, ''),
           CASE WHEN t.entity_type = 'lead' THEN t.entity_id END, '', NULL
    FROM tasks t
    JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $1
    CROSS JOIN LATERAL (VALUES ('reminder', t.reminder_at), ('due', t.due_date)) AS x(reason, at)
    WHERE x.at IS NOT NULL
      AND NOT (x.reason = 'due' AND t.reminder_at IS NOT DISTINCT FROM t.due_date)
      AND t.is_archived = FALSE AND t.deleted_at IS NULL
      AND t.status NOT IN ('done', 'cancelled')
      AND x.at <= NOW() AND x.at > NOW() - INTERVAL '30 days'
)
SELECT i.kind, i.id, i.reason, i.trigger_at, i.title, i.description, i.starts_at, i.ends_at,
       i.due_date, i.priority, i.lead_id, i.lead_title, i.client_id
FROM items i
LEFT JOIN reminder_states s
       ON s.user_id = $1 AND s.kind = i.kind AND s.item_id = i.id AND s.trigger_at = i.trigger_at
WHERE (s.user_id IS NULL AND i.trigger_at > NOW() - $2 * INTERVAL '1 second')
   OR (s.dismissed_at IS NULL AND s.snoozed_until IS NOT NULL
       AND s.snoozed_until <= NOW() AND s.snoozed_until > NOW() - $2 * INTERVAL '1 second')
ORDER BY i.trigger_at, i.kind, i.id
LIMIT $3`, userID, int64(window/time.Second), limit)
	if err != nil {
		return nil, fmt.Errorf("list due reminders: %w", err)
	}
	defer rows.Close()
	items := []*ReminderItem{}
	for rows.Next() {
		var it ReminderItem
		var startsAt, endsAt, dueDate sql.NullTime
		var leadID, clientID sql.NullInt64
		if err := rows.Scan(&it.Kind, &it.ID, &it.Reason, &it.TriggerAt, &it.Title, &it.Description,
			&startsAt, &endsAt, &dueDate, &it.Priority, &leadID, &it.LeadTitle, &clientID); err != nil {
			return nil, fmt.Errorf("scan due reminder: %w", err)
		}
		if startsAt.Valid {
			it.StartsAt = &startsAt.Time
		}
		if endsAt.Valid {
			it.EndsAt = &endsAt.Time
		}
		if dueDate.Valid {
			it.DueDate = &dueDate.Time
		}
		if leadID.Valid {
			it.LeadID = &leadID.Int64
		}
		if clientID.Valid {
			it.ClientID = &clientID.Int64
		}
		items = append(items, &it)
	}
	return items, rows.Err()
}

// Snooze — «напомнить позже»: показать снова в until.
func (r *ReminderRepository) Snooze(ctx context.Context, userID int, kind string, itemID int64, triggerAt, until time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO reminder_states (user_id, kind, item_id, trigger_at, snoozed_until)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id, kind, item_id, trigger_at)
		DO UPDATE SET snoozed_until = EXCLUDED.snoozed_until, dismissed_at = NULL, updated_at = NOW()`,
		userID, kind, itemID, triggerAt, until)
	if err != nil {
		return fmt.Errorf("snooze reminder: %w", err)
	}
	return nil
}

// Dismiss — «ОК»: больше не показывать это напоминание.
func (r *ReminderRepository) Dismiss(ctx context.Context, userID int, kind string, itemID int64, triggerAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO reminder_states (user_id, kind, item_id, trigger_at, dismissed_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (user_id, kind, item_id, trigger_at)
		DO UPDATE SET dismissed_at = NOW(), updated_at = NOW()`,
		userID, kind, itemID, triggerAt)
	if err != nil {
		return fmt.Errorf("dismiss reminder: %w", err)
	}
	return nil
}

// MoveMeeting переносит встречу на новое время, сохраняя её длительность.
func (r *ReminderRepository) MoveMeeting(ctx context.Context, id int64, startsAt time.Time) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE calendar_events
		SET ends_at = CASE WHEN ends_at IS NULL THEN NULL ELSE $2::timestamptz + (ends_at - starts_at) END,
		    starts_at = $2::timestamptz, updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`, id, startsAt)
	if err != nil {
		return fmt.Errorf("move meeting: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrReminderItemNotFound
	}
	return nil
}

// ErrReminderItemNotFound — встречи нет (удалили).
var ErrReminderItemNotFound = errors.New("reminder item not found")
