package models

import "time"

type Document struct {
	ID           int64      `json:"id"`
	DealID       int64      `json:"deal_id"`
	ClientID     *int64     `json:"client_id,omitempty"`
	ClientName   string     `json:"client_name,omitempty"`
	DealAmount   *float64   `json:"deal_amount,omitempty"`
	OwnerName    string     `json:"owner_name,omitempty"` // ответственный менеджер (сделки, иначе клиента, иначе автор)
	BranchID     *int64     `json:"branch_id,omitempty"`
	BranchName   string     `json:"branch_name,omitempty"`
	DocType      string     `json:"doc_type"`
	Status       string     `json:"status"` // draft, under_review, approved, sent_for_signature, signed, cancelled
	FilePath     string     `json:"file_path"`
	FilePathDocx string     `json:"file_path_docx"`
	FilePathPdf  string     `json:"file_path_pdf"`
	CreatedAt    time.Time  `json:"created_at"`
	SignedAt     *time.Time `json:"signed_at,omitempty"`
	// Добавляем поля для юридической значимости
	SignMethod    string     `json:"sign_method,omitempty"`     // otp, manual, e-sign
	SignIP        string     `json:"sign_ip,omitempty"`         // IP адрес подписавшего
	SignUserAgent string     `json:"sign_user_agent,omitempty"` // User-Agent браузера
	SignMetadata  string     `json:"sign_metadata,omitempty"`   // JSON с метаданными подписи
	SignedBy      string     `json:"signed_by,omitempty"`
	IsArchived    bool       `json:"is_archived"`
	ArchivedAt    *time.Time `json:"archived_at,omitempty"`
	ArchivedBy    *int       `json:"archived_by,omitempty"`
	ArchiveReason string     `json:"archive_reason,omitempty"`
	IsHidden      bool       `json:"is_hidden"`
	CreatedBy     *int       `json:"created_by,omitempty"`
	Scope         string     `json:"scope"`          // 'deal' | 'hr' | 'legal'
	Title         string     `json:"title,omitempty"`
	Description   string     `json:"description,omitempty"`
	TargetUserID  *int64     `json:"target_user_id,omitempty"`
}
