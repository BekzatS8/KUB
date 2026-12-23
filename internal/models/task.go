// internal/models/task.go
package models

import "time"

// TaskStatus defines the possible statuses for a task.
type TaskStatus string

const (
	StatusNew        TaskStatus = "new"
	StatusInProgress TaskStatus = "in_progress"
	StatusDone       TaskStatus = "done"
	StatusCancelled  TaskStatus = "cancelled"
)

type TaskPriority string

const (
	PriorityLow    TaskPriority = "low"
	PriorityNormal TaskPriority = "normal"
	PriorityHigh   TaskPriority = "high"
	PriorityUrgent TaskPriority = "urgent"
)

// Task represents the structure of a task in the system.
type Task struct {
	ID             int64        `json:"id"`
	CreatorID      int64        `json:"creator_id"`
	AssigneeID     int64        `json:"assignee_id"`  // primary assignee (first of AssigneeIDs), kept for backward compatibility
	AssigneeIDs    []int64      `json:"assignee_ids"` // full set of assignees
	BranchID       *int64       `json:"branch_id,omitempty"`
	BranchName     string       `json:"branch_name,omitempty"`
	EntityID       int64        `json:"entity_id"`
	EntityType     string       `json:"entity_type"`
	Title          string       `json:"title"`
	Description    string       `json:"description"`
	DueDate        *time.Time   `json:"due_date,omitempty"`
	ReminderAt     *time.Time   `json:"reminder_at,omitempty"`
	LastRemindedAt *time.Time   `json:"last_reminded_at,omitempty"`
	Priority       TaskPriority `json:"priority"`
	Status         TaskStatus   `json:"status"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	IsArchived     bool         `json:"is_archived"`
	ArchivedAt     *time.Time   `json:"archived_at,omitempty"`
	ArchivedBy     *int64       `json:"archived_by,omitempty"`
	ArchiveReason  string       `json:"archive_reason,omitempty"`
}

// TaskFilter defines the available parameters for filtering tasks.
// TaskBranchOrParticipant — область задач руководителя.
type TaskBranchOrParticipant struct {
	BranchID int64
	UserID   int64
}

type TaskFilter struct {
	AssigneeID  *int64
	CreatorID   *int64
	// ParticipantID ограничивает выборку задачами, где пользователь —
	// исполнитель ИЛИ постановщик. Менеджер ставит задачу «перезвонить» себе как
	// напоминание, и её не должен видеть весь филиал: видит тот, кого назначили
	// ответственным (обратная связь заказчика 17.09.2026).
	ParticipantID *int64
	// BranchOrParticipant — задачи филиала плюс личные задачи сотрудника:
	// руководство видит только свой филиал (ТЗ «Доработки Ziperion» п.7).
	BranchOrParticipant *TaskBranchOrParticipant
	EntityID    *int64
	EntityType  *string
	Status      *TaskStatus
	StatusGroup string
	Query       string
	SortBy      string
	Order       string
	Archive     string
	BranchID    *int64
}

// TaskAssignee — сотрудник в списке выбора исполнителя задачи.
type TaskAssignee struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	RoleID     int    `json:"role_id"`
	BranchID   *int64 `json:"branch_id,omitempty"`
	BranchName string `json:"branch_name,omitempty"`
	// Assignable — текущий сотрудник может назначить этого исполнителем.
	Assignable bool `json:"assignable"`
}
