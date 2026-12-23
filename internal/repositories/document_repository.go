package repositories

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"turcompany/internal/models"
)

type DocumentRepository struct{ db *sql.DB }

func NewDocumentRepository(db *sql.DB) *DocumentRepository { return &DocumentRepository{db: db} }

type DocumentListFilter struct {
	Query      string
	Status     string
	DocType    string
	DealID     *int64
	ClientID   *int64
	ClientType string
	BranchID   *int64
	SortBy     string
	Order      string
	// HiddenVisibilityUserID: nil = admin (all hidden docs shown);
	// non-nil = exclude hidden docs unless created_by equals this user ID.
	HiddenVisibilityUserID *int
	Scope                  string
	// Scopes: множественный фильтр по scope (изоляция документов по отделам,
	// ТЗ 04.07.2026, п.2.1). Например, sales видит ['sales','deal'].
	// Приоритетнее одиночного Scope, если задан.
	Scopes []string
	// SigningOnlyFor — раздел «Документы» у руководства (ТЗ «Доработки Ziperion»
	// п.7): документы на подписание плюс созданные самим сотрудником.
	SigningOnlyFor *int
	// CreatorRoleID: when set, restricts results to documents whose creator has this role_id.
	CreatorRoleID *int
}

func documentArchiveWhere(scope ArchiveScope) string {
	switch scope {
	case ArchiveScopeArchivedOnly:
		return "is_archived = TRUE AND deleted_at IS NULL"
	case ArchiveScopeAll:
		return "deleted_at IS NULL"
	case ArchiveScopeDeleted:
		return "deleted_at IS NOT NULL"
	default:
		return "is_archived = FALSE AND deleted_at IS NULL"
	}
}

// clientDisplayNameExpr резолвит отображаемое имя клиента сначала из клиента,
// привязанного к самому документу (cli = dcm.client_id), затем — из клиента
// сделки (c = d.client_id). Нужно, чтобы список документов показывал имя даже
// когда фронт не догрузил массив клиентов (напр. МОП видит документ по чужой
// сделке из общего пула — его клиента нет в list_my_clients).
const clientDisplayNameExpr = `COALESCE(
	NULLIF(cli.display_name,''), NULLIF(cli.name,''), NULLIF(TRIM(CONCAT_WS(' ', cli.last_name, cli.first_name)),''),
	NULLIF(c.display_name,''),   NULLIF(c.name,''),   NULLIF(TRIM(CONCAT_WS(' ', c.last_name, c.first_name)),''),
	'')`

const documentBaseSelect = `
	SELECT dcm.id, dcm.deal_id, dcm.client_id, dcm.branch_id, COALESCE(br.name,''), dcm.doc_type, COALESCE(dcm.file_path,''), COALESCE(dcm.file_path_docx,''), COALESCE(dcm.file_path_pdf,''), dcm.status,
	       dcm.signed_at, dcm.created_at, COALESCE(dcm.sign_method,''), COALESCE(dcm.sign_ip,''),
	       COALESCE(dcm.sign_user_agent,''), COALESCE(dcm.sign_metadata,''), COALESCE(dcm.signed_by,''),
	       dcm.is_archived, dcm.archived_at, dcm.archived_by, COALESCE(dcm.archive_reason,''),
	       dcm.is_hidden, dcm.created_by,
	       COALESCE(dcm.scope,'deal'), COALESCE(dcm.title,''), COALESCE(dcm.description,''), dcm.target_user_id,
	       ` + clientDisplayNameExpr + `, d.amount,
	       COALESCE(TRIM(CONCAT_WS(' ', NULLIF(ou.last_name,''), NULLIF(ou.first_name,''), NULLIF(ou.middle_name,''))),'')
	FROM documents dcm
	LEFT JOIN deals d ON d.id = dcm.deal_id
	LEFT JOIN clients c ON c.id = d.client_id
	LEFT JOIN clients cli ON cli.id = dcm.client_id
	LEFT JOIN branches br ON br.id = dcm.branch_id
	-- Ответственный менеджер в списке документов (замечание 02.12.2026):
	-- владелец сделки, иначе ответственный клиента, иначе автор документа.
	LEFT JOIN users ou ON ou.id = COALESCE(NULLIF(d.owner_id,0), NULLIF(cli.owner_id,0), NULLIF(c.owner_id,0), dcm.created_by)
`

const documentBaseFrom = `
	FROM documents dcm
	LEFT JOIN deals d ON d.id = dcm.deal_id
	LEFT JOIN clients c ON c.id = d.client_id
	LEFT JOIN branches br ON br.id = dcm.branch_id
`

func scanDocument(scanner interface{ Scan(dest ...any) error }) (*models.Document, error) {
	var d models.Document
	var signedAt, createdAt, archivedAt sql.NullTime
	var archivedBy, createdBy sql.NullInt64
	var dealID, branchID, clientID sql.NullInt64
	var branchName, clientName sql.NullString
	var targetUserID sql.NullInt64
	var dealAmount sql.NullFloat64
	if err := scanner.Scan(&d.ID, &dealID, &clientID, &branchID, &branchName, &d.DocType, &d.FilePath, &d.FilePathDocx, &d.FilePathPdf, &d.Status, &signedAt, &createdAt, &d.SignMethod, &d.SignIP, &d.SignUserAgent, &d.SignMetadata, &d.SignedBy, &d.IsArchived, &archivedAt, &archivedBy, &d.ArchiveReason, &d.IsHidden, &createdBy, &d.Scope, &d.Title, &d.Description, &targetUserID, &clientName, &dealAmount, &d.OwnerName); err != nil {
		return nil, err
	}
	if clientName.Valid {
		d.ClientName = clientName.String
	}
	if dealAmount.Valid {
		v := dealAmount.Float64
		d.DealAmount = &v
	}
	if dealID.Valid {
		d.DealID = dealID.Int64
	}
	if clientID.Valid {
		v := clientID.Int64
		d.ClientID = &v
	}
	if branchID.Valid {
		v := branchID.Int64
		d.BranchID = &v
	}
	if branchName.Valid {
		d.BranchName = branchName.String
	}
	if signedAt.Valid {
		d.SignedAt = &signedAt.Time
	}
	if createdAt.Valid {
		d.CreatedAt = createdAt.Time
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		d.ArchivedAt = &t
	}
	if archivedBy.Valid {
		by := int(archivedBy.Int64)
		d.ArchivedBy = &by
	}
	if createdBy.Valid {
		by := int(createdBy.Int64)
		d.CreatedBy = &by
	}
	if targetUserID.Valid {
		v := targetUserID.Int64
		d.TargetUserID = &v
	}
	return &d, nil
}

func (r *DocumentRepository) Create(doc *models.Document) (int64, error) {
	scope := doc.Scope
	if scope == "" {
		scope = "deal"
	}
	const q = `
		INSERT INTO documents (deal_id, client_id, branch_id, doc_type, file_path, file_path_docx, file_path_pdf, status, is_hidden, created_by, scope, title, description, target_user_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING id, created_at`
	var id int64
	var createdAt sql.NullTime
	dealID := sql.NullInt64{Int64: doc.DealID, Valid: doc.DealID != 0}
	if err := r.db.QueryRow(q, dealID, doc.ClientID, doc.BranchID, doc.DocType, doc.FilePath, doc.FilePathDocx, doc.FilePathPdf, doc.Status, doc.IsHidden, doc.CreatedBy, scope, doc.Title, doc.Description, doc.TargetUserID).Scan(&id, &createdAt); err != nil {
		return 0, fmt.Errorf("create document: %w", err)
	}
	doc.ID = id
	if createdAt.Valid {
		doc.CreatedAt = createdAt.Time
	}
	return id, nil
}

func (r *DocumentRepository) GetByID(id int64) (*models.Document, error) {
	return r.GetByIDWithArchiveScope(id, ArchiveScopeActiveOnly)
}

func (r *DocumentRepository) GetByIDWithArchiveScope(id int64, scope ArchiveScope) (*models.Document, error) {
	const q = `
		SELECT id, deal_id, client_id, branch_id, doc_type, COALESCE(file_path,''), COALESCE(file_path_docx,''), COALESCE(file_path_pdf,''), status,
		       signed_at, created_at, COALESCE(sign_method,''), COALESCE(sign_ip,''),
		       COALESCE(sign_user_agent,''), COALESCE(sign_metadata,''), COALESCE(signed_by,''),
		       is_archived, archived_at, archived_by, COALESCE(archive_reason,''),
		       is_hidden, created_by,
		       COALESCE(scope,'deal'), COALESCE(title,''), COALESCE(description,''), target_user_id
		FROM documents
		WHERE id = $1 AND %s`
	var d models.Document
	var signedAt, createdAt, archivedAt sql.NullTime
	var archivedBy, createdBy, targetUserID sql.NullInt64
	var dealID, branchID, clientID sql.NullInt64
	err := r.db.QueryRow(fmt.Sprintf(q, documentArchiveWhere(scope)), id).Scan(
		&d.ID, &dealID, &clientID, &branchID, &d.DocType, &d.FilePath, &d.FilePathDocx, &d.FilePathPdf, &d.Status,
		&signedAt, &createdAt, &d.SignMethod, &d.SignIP, &d.SignUserAgent, &d.SignMetadata, &d.SignedBy,
		&d.IsArchived, &archivedAt, &archivedBy, &d.ArchiveReason, &d.IsHidden, &createdBy,
		&d.Scope, &d.Title, &d.Description, &targetUserID,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	if dealID.Valid {
		d.DealID = dealID.Int64
	}
	if clientID.Valid {
		v := clientID.Int64
		d.ClientID = &v
	}
	if signedAt.Valid {
		d.SignedAt = &signedAt.Time
	}
	if createdAt.Valid {
		d.CreatedAt = createdAt.Time
	}
	if branchID.Valid {
		v := branchID.Int64
		d.BranchID = &v
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		d.ArchivedAt = &t
	}
	if archivedBy.Valid {
		by := int(archivedBy.Int64)
		d.ArchivedBy = &by
	}
	if createdBy.Valid {
		by := int(createdBy.Int64)
		d.CreatedBy = &by
	}
	if targetUserID.Valid {
		v := targetUserID.Int64
		d.TargetUserID = &v
	}
	return &d, nil
}

func (r *DocumentRepository) Update(doc *models.Document) error {
	const q = `
		UPDATE documents SET deal_id=$1, branch_id=$2, doc_type=$3, file_path=$4, file_path_docx=$5, file_path_pdf=$6, status=$7
		WHERE id = $8`
	if _, err := r.db.Exec(q, doc.DealID, doc.BranchID, doc.DocType, doc.FilePath, doc.FilePathDocx, doc.FilePathPdf, doc.Status, doc.ID); err != nil {
		return fmt.Errorf("update document: %w", err)
	}
	return nil
}

// Delete мягко удаляет документ в корзину (ТЗ 04.07.2026, п.7.1).
func (r *DocumentRepository) Delete(id int64) error {
	return r.SoftDelete(id, 0)
}

// SoftDelete помечает документ удалённым; deletedBy — кто удалил (0 = неизвестно).
func (r *DocumentRepository) SoftDelete(id int64, deletedBy int) error {
	_, err := r.db.Exec(`UPDATE documents SET deleted_at = NOW(), deleted_by = NULLIF($2, 0) WHERE id = $1 AND deleted_at IS NULL`, id, deletedBy)
	return err
}

// Restore возвращает документ из корзины.
func (r *DocumentRepository) Restore(id int64) error {
	_, err := r.db.Exec(`UPDATE documents SET deleted_at = NULL, deleted_by = NULL WHERE id = $1`, id)
	return err
}

// Purge окончательно удаляет документ (только из корзины).
func (r *DocumentRepository) Purge(id int64) error {
	if _, err := r.db.Exec(`DELETE FROM documents WHERE id = $1 AND deleted_at IS NOT NULL`, id); err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	return nil
}

func (r *DocumentRepository) Archive(id int64, archivedBy int, reason string) error {
	_, err := r.db.Exec(`
		UPDATE documents
		SET is_archived = TRUE,
		    archived_at = NOW(),
		    archived_by = $2,
		    archive_reason = $3
		WHERE id = $1
	`, id, archivedBy, reason)
	if err != nil {
		return fmt.Errorf("archive document: %w", err)
	}
	return nil
}

func (r *DocumentRepository) Unarchive(id int64) error {
	_, err := r.db.Exec(`
		UPDATE documents
		SET is_archived = FALSE,
		    archived_at = NULL,
		    archived_by = NULL,
		    archive_reason = NULL
		WHERE id = $1
	`, id)
	if err != nil {
		return fmt.Errorf("unarchive document: %w", err)
	}
	return nil
}

func (r *DocumentRepository) ListDocumentsByDeal(dealID int64) ([]*models.Document, error) {
	return r.ListDocumentsByDealWithArchiveScope(dealID, ArchiveScopeActiveOnly)
}

func (r *DocumentRepository) ListDocumentsByDealWithArchiveScope(dealID int64, scope ArchiveScope) ([]*models.Document, error) {
	filter := DocumentListFilter{DealID: &dealID}
	return r.ListDocumentsByDealWithFilterAndArchiveScope(dealID, filter, scope)
}

func (r *DocumentRepository) ListDocumentsByDealWithFilterAndArchiveScope(dealID int64, filter DocumentListFilter, scope ArchiveScope) ([]*models.Document, error) {
	filter.DealID = &dealID
	where, args := buildDocumentListWhere(filter, scope, 1)
	sortExpr, sortOrder := documentSortExpression(filter)
	query := documentBaseSelect + fmt.Sprintf(" WHERE %s ORDER BY %s %s", where, sortExpr, sortOrder)
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list by deal: %w", err)
	}
	defer rows.Close()
	var res []*models.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		res = append(res, d)
	}
	return res, rows.Err()
}

func (r *DocumentRepository) ListDocumentsByDealWithFilterAndArchiveScopePaginated(dealID int64, limit, offset int, filter DocumentListFilter, scope ArchiveScope) ([]*models.Document, error) {
	filter.DealID = &dealID
	items, err := r.ListDocumentsWithFilterAndArchiveScope(limit, offset, filter, scope)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = make([]*models.Document, 0)
	}
	return items, nil
}

func (r *DocumentRepository) UpdateStatus(id int64, status string) error {
	if status == "signed" {
		if _, err := r.db.Exec(`UPDATE documents SET status = $1, signed_at = NOW() WHERE id = $2`, status, id); err != nil {
			return fmt.Errorf("update status: %w", err)
		}
		return nil
	}
	if _, err := r.db.Exec(`UPDATE documents SET status = $1 WHERE id = $2`, status, id); err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	return nil
}

func (r *DocumentRepository) MarkSigned(id int64, signedBy string, signedAt time.Time) error {
	if _, err := r.db.Exec(`UPDATE documents SET status='signed', signed_at=$2, signed_by=NULLIF($3,'') WHERE id=$1`, id, signedAt, signedBy); err != nil {
		return fmt.Errorf("mark signed: %w", err)
	}
	return nil
}

func (r *DocumentRepository) ListDocuments(limit, offset int) ([]*models.Document, error) {
	return r.ListDocumentsWithArchiveScope(limit, offset, ArchiveScopeActiveOnly)
}

func (r *DocumentRepository) ListDocumentsWithArchiveScope(limit, offset int, scope ArchiveScope) ([]*models.Document, error) {
	return r.ListDocumentsWithFilterAndArchiveScope(limit, offset, DocumentListFilter{}, scope)
}

func (r *DocumentRepository) ListDocumentsWithFilterAndArchiveScope(limit, offset int, filter DocumentListFilter, scope ArchiveScope) ([]*models.Document, error) {
	where, args := buildDocumentListWhere(filter, scope, 1)
	sortExpr, sortOrder := documentSortExpression(filter)
	args = append(args, limit, offset)
	query := documentBaseSelect + fmt.Sprintf(" WHERE %s ORDER BY %s %s LIMIT $%d OFFSET $%d", where, sortExpr, sortOrder, len(args)-1, len(args))
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	defer rows.Close()
	var res []*models.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		res = append(res, d)
	}
	return res, rows.Err()
}

func (r *DocumentRepository) CountDocumentsWithFilterAndArchiveScope(filter DocumentListFilter, scope ArchiveScope) (int, error) {
	where, args := buildDocumentListWhere(filter, scope, 1)
	query := "SELECT COUNT(1) " + documentBaseFrom + fmt.Sprintf(" WHERE %s", where)
	var total int
	if err := r.db.QueryRow(query, args...).Scan(&total); err != nil {
		return 0, fmt.Errorf("count documents: %w", err)
	}
	return total, nil
}

func buildDocumentListWhere(filter DocumentListFilter, scope ArchiveScope, startAt int) (string, []any) {
	// Квалифицируем колонки алиасом dcm: в этом запросе джойнятся deals и
	// clients, у которых после миграции 067 тоже есть deleted_at, поэтому
	// неквалифицированный deleted_at даёт "column reference is ambiguous".
	archiveCond := documentArchiveWhere(scope)
	archiveCond = strings.ReplaceAll(archiveCond, "is_archived", "dcm.is_archived")
	archiveCond = strings.ReplaceAll(archiveCond, "deleted_at", "dcm.deleted_at")
	conditions := []string{archiveCond}
	args := make([]any, 0, 8)
	idx := startAt

	if filter.Status != "" {
		conditions = append(conditions, fmt.Sprintf("dcm.status = $%d", idx))
		args = append(args, filter.Status)
		idx++
	}
	if filter.DocType != "" {
		conditions = append(conditions, fmt.Sprintf("dcm.doc_type = $%d", idx))
		args = append(args, filter.DocType)
		idx++
	}
	if filter.DealID != nil {
		conditions = append(conditions, fmt.Sprintf("dcm.deal_id = $%d", idx))
		args = append(args, *filter.DealID)
		idx++
	}
	if filter.ClientID != nil {
		conditions = append(conditions, fmt.Sprintf("(d.client_id = $%d OR dcm.client_id = $%d)", idx, idx))
		args = append(args, *filter.ClientID)
		idx++
	}
	if filter.BranchID != nil {
		conditions = append(conditions, fmt.Sprintf("dcm.branch_id = $%d", idx))
		args = append(args, *filter.BranchID)
		idx++
	}
	if filter.ClientType != "" {
		conditions = append(conditions, fmt.Sprintf("c.client_type = $%d", idx))
		args = append(args, filter.ClientType)
		idx++
	}
	if filter.Query != "" {
		conditions = append(conditions, fmt.Sprintf(`(
			LOWER(COALESCE(dcm.doc_type, '')) LIKE $%d OR
			LOWER(COALESCE(dcm.file_path_docx, dcm.file_path_pdf, dcm.file_path, '')) LIKE $%d OR
			CAST(dcm.deal_id AS TEXT) LIKE $%d OR
			LOWER(COALESCE(c.display_name, c.name, '')) LIKE $%d
		)`, idx, idx, idx, idx))
		args = append(args, "%"+strings.ToLower(filter.Query)+"%")
		idx++
	}
	if filter.HiddenVisibilityUserID != nil {
		conditions = append(conditions, fmt.Sprintf("(dcm.is_hidden = FALSE OR dcm.created_by = $%d)", idx))
		args = append(args, *filter.HiddenVisibilityUserID)
		idx++
	}
	if len(filter.Scopes) > 0 {
		conditions = append(conditions, fmt.Sprintf("COALESCE(dcm.scope, 'deal') = ANY($%d)", idx))
		args = append(args, pq.Array(filter.Scopes))
		idx++
	} else if filter.Scope != "" {
		conditions = append(conditions, fmt.Sprintf("COALESCE(dcm.scope, 'deal') = $%d", idx))
		args = append(args, filter.Scope)
		idx++
	}
	if filter.SigningOnlyFor != nil {
		conditions = append(conditions, fmt.Sprintf("(dcm.status IN ('under_review', 'approved', 'returned', 'sent_for_signature') OR dcm.created_by = $%d)", idx))
		args = append(args, *filter.SigningOnlyFor)
		idx++
	}
	if filter.CreatorRoleID != nil {
		conditions = append(conditions, fmt.Sprintf("EXISTS (SELECT 1 FROM users u WHERE u.id = dcm.created_by AND u.role_id = $%d)", idx))
		args = append(args, *filter.CreatorRoleID)
		idx++
	}

	return strings.Join(conditions, " AND "), args
}

func documentSortExpression(filter DocumentListFilter) (string, string) {
	order := "DESC"
	if strings.EqualFold(filter.Order, "asc") {
		order = "ASC"
	}
	switch filter.SortBy {
	case "created_at":
		return "dcm.created_at", order
	case "status":
		return "dcm.status", order
	case "doc_type":
		return "dcm.doc_type", order
	case "name":
		return "LOWER(COALESCE(dcm.file_path_docx, dcm.file_path_pdf, dcm.file_path, ''))", order
	default:
		return "dcm.id", order
	}
}

func (r *DocumentRepository) UpdateSigningMeta(id int64, signMethod, signIP, signUserAgent, signMetadata string) error {
	_, err := r.db.Exec(`
		UPDATE documents
		SET sign_method = NULLIF($1, ''), sign_ip = NULLIF($2, ''), sign_user_agent = NULLIF($3, ''), sign_metadata = NULLIF($4, '')
		WHERE id = $5
	`, signMethod, signIP, signUserAgent, signMetadata, id)
	if err != nil {
		return fmt.Errorf("update signing meta: %w", err)
	}
	return nil
}

// ListByClientID returns documents for a client (via direct client_id column + deal client_id)
func (r *DocumentRepository) ListByClientID(clientID int64, scope ArchiveScope) ([]*models.Document, error) {
	filter := DocumentListFilter{ClientID: &clientID}
	return r.ListDocumentsWithFilterAndArchiveScope(1000, 0, filter, scope)
}

// SetClientID sets the client_id on a document
func (r *DocumentRepository) SetClientID(docID, clientID int64) error {
	_, err := r.db.Exec(`UPDATE documents SET client_id = $1 WHERE id = $2`, clientID, docID)
	if err != nil {
		return fmt.Errorf("set document client_id: %w", err)
	}
	return nil
}
