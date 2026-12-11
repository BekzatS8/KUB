package repositories

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/lib/pq"

	"turcompany/internal/models"
)

type WazzupRepository interface {
	GetIntegrationByToken(ctx context.Context, token string) (*models.WazzupIntegration, error)
	ListCRMUsers(ctx context.Context) ([]CRMUserDTO, error)
	GetCRMUserByID(ctx context.Context, id int) (*CRMUserDTO, error)
	// Подключение одно на аккаунт Wazzup (main — основной, child — дочерний).
	GetIntegrationByAccount(ctx context.Context, account string) (*models.WazzupIntegration, error)
	UpsertIntegrationByAccount(ctx context.Context, account string, ownerUserID int, apiKeyEnc, crmKeyHash, webhooksURI string, enabled bool) (integrationID int, webhookToken string, err error)
	AdoptLegacyIntegration(ctx context.Context, account string) (integrationID int, err error)
	GetStatus(ctx context.Context) (*models.WazzupStatus, error)
	UpsertChannels(ctx context.Context, integrationID int, channels []models.WazzupChannel) error
	ListChannels(ctx context.Context, integrationID int) ([]models.WazzupChannel, error)
	SetChannelBranch(ctx context.Context, channelID int64, branchID *int) error
	SetChannelDepartment(ctx context.Context, channelID int64, departmentID *int) error
	GetChannelDepartmentID(ctx context.Context, integrationID int, externalChannelID string) (*int, error)
	ListDepartments(ctx context.Context) ([]DepartmentDTO, error)
	DeleteChannel(ctx context.Context, channelID int64) error
	DeleteChannelsNotIn(ctx context.Context, integrationID int, keepExternalIDs []string) (int64, error)
	// Номера, удалённые вручную: синхронизация их пропускает, пока они не
	// заработают снова (см. миграцию 084).
	HideChannel(ctx context.Context, integrationID int, externalChannelID string) error
	UnhideChannel(ctx context.Context, integrationID int, externalChannelID string) error
	ListHiddenChannelIDs(ctx context.Context, integrationID int) ([]string, error)
	// Доступ к чатам номера, настроенный вручную (миграция 085).
	ListChannelRoles(ctx context.Context, channelID int64) ([]ChannelUserRole, error)
	ReplaceChannelRoles(ctx context.Context, channelID int64, roles []ChannelUserRole) error
	ResetChannelRoles(ctx context.Context, channelID int64) error
	ListRoleCandidates(ctx context.Context) ([]RoleCandidateDTO, error)
	GetChannelBranchID(ctx context.Context, integrationID int, externalChannelID string) (*int, error)
	RegisterDedup(ctx context.Context, integrationID int, externalID string) (isNew bool, err error)
	FindClientByPhone(ctx context.Context, phone string) (clientID int, err error)
	FindLeadByPhone(ctx context.Context, phone string) (leadID int, err error)
	FindLeadByExternalChatID(ctx context.Context, transport, externalChatID string) (leadID int, err error)
	GetChatChannelID(ctx context.Context, transport, externalChatID string) (channelID string, err error)
	CreateLeadFromInbound(ctx context.Context, ownerID int, branchID *int, departmentID *int, phone, source, firstMessage string) (leadID int, err error)
	UpdateLeadDescriptionIfEmpty(ctx context.Context, leadID int, firstMessage string) error
	GetLeadPhoneByID(ctx context.Context, leadID int) (string, error)
	GetClientPhoneByID(ctx context.Context, clientID int) (string, error)
	UpsertExternalChat(ctx context.Context, in ExternalChatUpsert) (*models.WazzupDialog, error)
	CreateExternalMessage(ctx context.Context, in ExternalMessageCreate) (*models.WazzupDialogMessage, bool, error)
	ListExternalDialogs(ctx context.Context, userID int, transport string) ([]models.WazzupDialog, error)
	GetExternalDialog(ctx context.Context, userID, chatID int) (*models.WazzupDialog, error)
	ListExternalMessages(ctx context.Context, userID, chatID int, limit, offset int) ([]models.WazzupDialogMessage, error)
}

type CRMUserDTO struct {
	ID     int
	Name   string
	Email  string
	Phone  string
	Active bool
	// RoleID — роль в CRM. Нужна, чтобы выдать сотруднику соответствующую роль
	// на канале Wazzup: без роли он вообще не видит чатов в мессенджере.
	RoleID int
}

type ExternalChatUpsert struct {
	OwnerUserID       int
	BranchID          *int
	Transport         string
	ExternalChatID    string
	ExternalChannelID string
	DisplayName       string
	Username          string
	Phone             string
	ClientID          *int
	LeadID            *int
	RawPayload        json.RawMessage
	LastMessageAt     time.Time
	Direction         string
}

type ExternalMessageCreate struct {
	ChatID            int
	SenderID          *int
	Transport         string
	ExternalMessageID string
	ExternalChannelID string
	Direction         string
	Status            string
	Text              string
	RawPayload        json.RawMessage
	CreatedAt         time.Time
}

type wazzupRepository struct {
	db *sql.DB
}

func NewWazzupRepository(db *sql.DB) WazzupRepository {
	return &wazzupRepository{db: db}
}

func (r *wazzupRepository) GetIntegrationByToken(ctx context.Context, token string) (*models.WazzupIntegration, error) {
	const q = `
		SELECT id, owner_user_id, api_key_enc, crm_key_hash, webhook_token, enabled, COALESCE(webhooks_uri, ''), created_at, updated_at, COALESCE(account, '')
		FROM wazzup_integrations
		WHERE webhook_token = $1
	`
	row := r.db.QueryRowContext(ctx, q, strings.TrimSpace(token))
	return scanWazzupIntegration(row)
}

func (r *wazzupRepository) GetIntegrationByAccount(ctx context.Context, account string) (*models.WazzupIntegration, error) {
	const q = `
		SELECT id, owner_user_id, api_key_enc, crm_key_hash, webhook_token, enabled, COALESCE(webhooks_uri, ''), created_at, updated_at, COALESCE(account, '')
		FROM wazzup_integrations
		WHERE account = $1
	`
	row := r.db.QueryRowContext(ctx, q, strings.TrimSpace(account))
	return scanWazzupIntegration(row)
}

func (r *wazzupRepository) ListCRMUsers(ctx context.Context) ([]CRMUserDTO, error) {
	nameExpr, err := r.crmUserNameExpr(ctx)
	if err != nil {
		return nil, err
	}
	q := fmt.Sprintf(`
		SELECT id, email, %s AS name, COALESCE(role_id, 0)
		FROM public.users
		WHERE COALESCE(is_active, TRUE) = TRUE
		ORDER BY id
	`, nameExpr)
	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list crm users: %w", err)
	}
	defer rows.Close()

	users := make([]CRMUserDTO, 0)
	for rows.Next() {
		var u CRMUserDTO
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.RoleID); err != nil {
			return nil, fmt.Errorf("scan crm users: %w", err)
		}
		u.Phone = ""
		u.Active = true
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate crm users: %w", err)
	}
	return users, nil
}

func (r *wazzupRepository) GetCRMUserByID(ctx context.Context, id int) (*CRMUserDTO, error) {
	nameExpr, err := r.crmUserNameExpr(ctx)
	if err != nil {
		return nil, err
	}
	q := fmt.Sprintf(`
		SELECT id, email, %s AS name
		FROM public.users
		WHERE id = $1
		  AND COALESCE(is_active, TRUE) = TRUE
	`, nameExpr)
	var u CRMUserDTO
	err = r.db.QueryRowContext(ctx, q, id).Scan(&u.ID, &u.Email, &u.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get crm user by id: %w", err)
	}
	u.Phone = ""
	u.Active = true
	return &u, nil
}

func (r *wazzupRepository) crmUserNameExpr(ctx context.Context) (string, error) {
	const q = `
		SELECT column_name
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name = 'users'
		  AND column_name IN ('fullname', 'name')
		ORDER BY CASE column_name WHEN 'fullname' THEN 0 ELSE 1 END
		LIMIT 1
	`
	// ФИО из first_name/last_name — основная схема users. Раньше при
	// отсутствии колонок fullname/name падали на email, и в мессенджере
	// вместо имени сотрудника показывалась почта (ТЗ 04.07.2026, п.5.3).
	const fioExpr = `COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', last_name, first_name)), ''), email)`
	var col string
	err := r.db.QueryRowContext(ctx, q).Scan(&col)
	if errors.Is(err, sql.ErrNoRows) {
		return fioExpr, nil
	}
	if err != nil {
		return "", fmt.Errorf("detect crm user name column: %w", err)
	}
	return fmt.Sprintf("COALESCE(NULLIF(BTRIM(%s), ''), %s)", col, fioExpr), nil
}

// UpsertIntegrationByAccount создаёт или обновляет подключение аккаунта.
//
// Webhook-токен при обновлении сохраняется: он входит в URL, на который
// Wazzup шлёт вебхуки, и смена токена молча отрезала бы входящие.
// owner_user_id тоже не перезаписывается — это «кто подключил», от него
// зависит филиал входящего лида по умолчанию, и он не должен меняться от того,
// какой админ последним нажал «Подключить».
func (r *wazzupRepository) UpsertIntegrationByAccount(ctx context.Context, account string, ownerUserID int, apiKeyEnc, crmKeyHash, webhooksURI string, enabled bool) (int, string, error) {
	account = strings.TrimSpace(account)
	if account == "" {
		return 0, "", fmt.Errorf("upsert integration: account is required")
	}
	newToken, err := newWebhookToken()
	if err != nil {
		return 0, "", err
	}
	const q = `
		INSERT INTO wazzup_integrations (account, owner_user_id, api_key_enc, crm_key_hash, webhook_token, enabled, webhooks_uri)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''))
		ON CONFLICT (account) WHERE account IS NOT NULL DO UPDATE
		SET api_key_enc  = EXCLUDED.api_key_enc,
		    crm_key_hash = EXCLUDED.crm_key_hash,
		    enabled      = EXCLUDED.enabled,
		    webhooks_uri = COALESCE(EXCLUDED.webhooks_uri, wazzup_integrations.webhooks_uri),
		    updated_at   = NOW()
		RETURNING id, webhook_token
	`
	var (
		id    int
		token string
	)
	if err := r.db.QueryRowContext(ctx, q, account, ownerUserID, apiKeyEnc, crmKeyHash, newToken, enabled, strings.TrimSpace(webhooksURI)).Scan(&id, &token); err != nil {
		return 0, "", fmt.Errorf("upsert integration: %w", err)
	}
	return id, token, nil
}

// AdoptLegacyIntegration закрепляет за аккаунтом подключение, созданное до
// появления аккаунтов (account IS NULL).
//
// Берётся то, что система реально использовала: включённое и обновлявшееся
// последним — ровно его раньше выбирал фоллбэк «любое включённое». Так после
// обновления текущий аккаунт продолжает работать без изменений: те же каналы,
// привязки к филиалам и тот же webhook-токен, на который уже шлёт Wazzup.
// Если за аккаунтом уже есть подключение — ничего не делает. Возвращает id
// закреплённого подключения или 0.
func (r *wazzupRepository) AdoptLegacyIntegration(ctx context.Context, account string) (int, error) {
	const q = `
		UPDATE wazzup_integrations
		SET account = $1
		WHERE id = (
		    SELECT id FROM wazzup_integrations
		    WHERE account IS NULL AND enabled = TRUE
		    ORDER BY updated_at DESC, id DESC
		    LIMIT 1
		)
		  AND NOT EXISTS (SELECT 1 FROM wazzup_integrations WHERE account = $1)
		RETURNING id
	`
	var id int
	err := r.db.QueryRowContext(ctx, q, strings.TrimSpace(account)).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, nil
	case IsSQLState(err, SQLStateUniqueViolation):
		// Параллельный старт второго экземпляра уже закрепил — это не ошибка.
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("adopt legacy integration: %w", err)
	}
	return id, nil
}

func (r *wazzupRepository) GetStatus(ctx context.Context) (*models.WazzupStatus, error) {
	status := &models.WazzupStatus{Provider: "wazzup"}
	const q = `
		SELECT
			EXISTS(SELECT 1 FROM wazzup_integrations) AS configured,
			EXISTS(SELECT 1 FROM wazzup_integrations WHERE enabled = TRUE) AS enabled,
			EXISTS(SELECT 1 FROM wazzup_integrations WHERE enabled = TRUE) AS iframe_available,
			(SELECT COUNT(*) FROM wazzup_channels)::INT AS channels_count,
			(SELECT MAX(received_at) FROM wazzup_dedup) AS last_webhook_at
	`
	var lastWebhook sql.NullTime
	if err := r.db.QueryRowContext(ctx, q).Scan(&status.Configured, &status.Enabled, &status.IframeAvailable, &status.ChannelsCount, &lastWebhook); err != nil {
		return nil, fmt.Errorf("get wazzup status: %w", err)
	}
	if lastWebhook.Valid {
		t := lastWebhook.Time
		status.LastWebhookAt = &t
	}
	return status, nil
}

func (r *wazzupRepository) UpsertChannels(ctx context.Context, integrationID int, channels []models.WazzupChannel) error {
	if len(channels) == 0 {
		return nil
	}
	const q = `
		INSERT INTO wazzup_channels (
			integration_id, external_channel_id, transport, name, username, phone, status, provider, raw_payload, updated_at
		)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), 'wazzup', COALESCE($8::jsonb, '{}'::jsonb), NOW())
		ON CONFLICT (integration_id, external_channel_id) DO UPDATE
		SET transport = EXCLUDED.transport,
		    name = EXCLUDED.name,
		    username = EXCLUDED.username,
		    phone = EXCLUDED.phone,
		    status = EXCLUDED.status,
		    provider = EXCLUDED.provider,
		    raw_payload = EXCLUDED.raw_payload,
		    updated_at = NOW()
	`
	for _, ch := range channels {
		raw := ch.RawPayload
		if len(raw) == 0 {
			raw = json.RawMessage(`{}`)
		}
		if _, err := r.db.ExecContext(ctx, q,
			integrationID,
			strings.TrimSpace(ch.ExternalChannelID),
			strings.ToLower(strings.TrimSpace(ch.Transport)),
			strings.TrimSpace(ch.Name),
			strings.TrimSpace(ch.Username),
			normalizePhone(ch.Phone),
			strings.ToLower(strings.TrimSpace(ch.Status)),
			string(raw),
		); err != nil {
			return fmt.Errorf("upsert wazzup channel: %w", err)
		}
	}
	return nil
}

func (r *wazzupRepository) ListChannels(ctx context.Context, integrationID int) ([]models.WazzupChannel, error) {
	args := []any{}
	where := ""
	if integrationID > 0 {
		where = "WHERE integration_id = $1"
		args = append(args, integrationID)
	}
	q := fmt.Sprintf(`
		SELECT wc.id, wc.integration_id, wc.external_channel_id, wc.transport, COALESCE(wc.name, ''), COALESCE(wc.username, ''),
		       COALESCE(wc.phone, ''), COALESCE(wc.status, ''), wc.provider, wc.branch_id, COALESCE(b.name, ''),
		       wc.department_id, COALESCE(d.name, ''),
		       -- reason объясняет, ПОЧЕМУ канал не активен (qridle, unauthorized,
		       -- not_enough_money…). Провайдер кладёт его в payload канала, своей
		       -- колонки не заводим — читаем из уже сохранённого raw_payload.
		       COALESCE(wc.raw_payload->>'reason', ''),
		       wc.roles_configured,
		       COALESCE(wc.raw_payload->>'url', ''),
		       wc.raw_payload, wc.created_at, wc.updated_at
		FROM wazzup_channels wc
		LEFT JOIN branches b ON b.id = wc.branch_id
		LEFT JOIN departments d ON d.id = wc.department_id
		%s
		ORDER BY wc.transport, wc.name, wc.external_channel_id
	`, strings.ReplaceAll(where, "integration_id", "wc.integration_id"))
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list wazzup channels: %w", err)
	}
	defer rows.Close()
	var out []models.WazzupChannel
	for rows.Next() {
		var ch models.WazzupChannel
		var raw []byte
		var branchID sql.NullInt64
		var branchName sql.NullString
		var departmentID sql.NullInt64
		var departmentName sql.NullString
		if err := rows.Scan(
			&ch.ID,
			&ch.IntegrationID,
			&ch.ExternalChannelID,
			&ch.Transport,
			&ch.Name,
			&ch.Username,
			&ch.Phone,
			&ch.Status,
			&ch.Provider,
			&branchID,
			&branchName,
			&departmentID,
			&departmentName,
			&ch.StatusReason,
			&ch.RolesConfigured,
			&ch.URL,
			&raw,
			&ch.CreatedAt,
			&ch.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan wazzup channel: %w", err)
		}
		if branchID.Valid {
			id := int(branchID.Int64)
			ch.BranchID = &id
			ch.BranchName = branchName.String
		}
		if departmentID.Valid {
			id := int(departmentID.Int64)
			ch.DepartmentID = &id
			ch.DepartmentName = departmentName.String
		}
		ch.RawPayload = append(json.RawMessage(nil), raw...)
		out = append(out, ch)
	}
	return out, rows.Err()
}

// SetChannelBranch привязывает канал к филиалу (branchID=nil снимает привязку).
// Используется админом в настройках мессенджера.
func (r *wazzupRepository) SetChannelBranch(ctx context.Context, channelID int64, branchID *int) error {
	var branchArg any
	if branchID != nil {
		branchArg = *branchID
	}
	res, err := r.db.ExecContext(ctx, `UPDATE wazzup_channels SET branch_id = $1::int, updated_at = NOW() WHERE id = $2`, branchArg, channelID)
	if err != nil {
		return fmt.Errorf("set channel branch: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set channel branch: %w", err)
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DepartmentDTO — строка справочника отделов для выбора в настройках каналов.
type DepartmentDTO struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	IsPrivate bool   `json:"is_private"`
}

// ListDepartments возвращает активные отделы. Нужен для выпадающего списка
// «канал → отдел» в настройках мессенджера.
func (r *wazzupRepository) ListDepartments(ctx context.Context) ([]DepartmentDTO, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, code, COALESCE(is_private, FALSE)
		FROM departments
		WHERE COALESCE(is_active, TRUE) = TRUE
		ORDER BY name
	`)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	defer rows.Close()
	out := make([]DepartmentDTO, 0)
	for rows.Next() {
		var d DepartmentDTO
		if err := rows.Scan(&d.ID, &d.Name, &d.Code, &d.IsPrivate); err != nil {
			return nil, fmt.Errorf("scan department: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetChannelDepartment привязывает канал к отделу (departmentID=nil снимает
// привязку). Входящие с этого канала становятся лидами этого отдела.
func (r *wazzupRepository) SetChannelDepartment(ctx context.Context, channelID int64, departmentID *int) error {
	var arg any
	if departmentID != nil {
		arg = *departmentID
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE wazzup_channels SET department_id = $1::int, updated_at = NOW() WHERE id = $2`, arg, channelID)
	if err != nil {
		return fmt.Errorf("set channel department: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set channel department: %w", err)
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetChannelDepartmentID возвращает отдел канала по внешнему ID (для входящего
// лида). nil без ошибки — канал не найден или не привязан к отделу.
func (r *wazzupRepository) GetChannelDepartmentID(ctx context.Context, integrationID int, externalChannelID string) (*int, error) {
	externalChannelID = strings.TrimSpace(externalChannelID)
	if externalChannelID == "" {
		return nil, nil
	}
	var departmentID sql.NullInt64
	err := r.db.QueryRowContext(ctx, `
		SELECT department_id FROM wazzup_channels
		WHERE integration_id = $1 AND external_channel_id = $2
		LIMIT 1
	`, integrationID, externalChannelID).Scan(&departmentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get channel department: %w", err)
	}
	if !departmentID.Valid {
		return nil, nil
	}
	id := int(departmentID.Int64)
	return &id, nil
}

// DeleteChannel убирает канал из справочника CRM. Нужен для «мусорных» строк:
// канал отключили на стороне Wazzup, а у нас он остался навсегда — синхронизация
// только добавляет и обновляет записи (UpsertChannels).
//
// Удаление затрагивает только справочник: переписка в chats хранит
// external_channel_id текстом и не ломается. Пропадает лишь привязка канала к
// филиалу и сам канал в выпадающих списках.
func (r *wazzupRepository) DeleteChannel(ctx context.Context, channelID int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM wazzup_channels WHERE id = $1`, channelID)
	if err != nil {
		return fmt.Errorf("delete wazzup channel: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete wazzup channel: %w", err)
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteChannelsNotIn вычищает каналы, которых больше нет у провайдера.
// keepExternalIDs — список, пришедший из Wazzup при синхронизации. Пустой
// список игнорируется: это защита от вычистки всего справочника, если провайдер
// вернул пустой ответ.
func (r *wazzupRepository) DeleteChannelsNotIn(ctx context.Context, integrationID int, keepExternalIDs []string) (int64, error) {
	if integrationID <= 0 || len(keepExternalIDs) == 0 {
		return 0, nil
	}
	keep := make([]string, 0, len(keepExternalIDs))
	for _, id := range keepExternalIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			keep = append(keep, trimmed)
		}
	}
	if len(keep) == 0 {
		return 0, nil
	}
	res, err := r.db.ExecContext(ctx, `
		DELETE FROM wazzup_channels
		WHERE integration_id = $1
		  AND external_channel_id <> ALL($2)
	`, integrationID, pq.Array(keep))
	if err != nil {
		return 0, fmt.Errorf("prune wazzup channels: %w", err)
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

func (r *wazzupRepository) HideChannel(ctx context.Context, integrationID int, externalChannelID string) error {
	externalChannelID = strings.TrimSpace(externalChannelID)
	if integrationID <= 0 || externalChannelID == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO wazzup_hidden_channels (integration_id, external_channel_id)
		VALUES ($1, $2)
		ON CONFLICT (integration_id, external_channel_id) DO UPDATE SET hidden_at = NOW()
	`, integrationID, externalChannelID)
	if err != nil {
		return fmt.Errorf("hide wazzup channel: %w", err)
	}
	return nil
}

func (r *wazzupRepository) UnhideChannel(ctx context.Context, integrationID int, externalChannelID string) error {
	_, err := r.db.ExecContext(ctx, `
		DELETE FROM wazzup_hidden_channels WHERE integration_id = $1 AND external_channel_id = $2
	`, integrationID, strings.TrimSpace(externalChannelID))
	if err != nil {
		return fmt.Errorf("unhide wazzup channel: %w", err)
	}
	return nil
}

func (r *wazzupRepository) ListHiddenChannelIDs(ctx context.Context, integrationID int) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT external_channel_id FROM wazzup_hidden_channels WHERE integration_id = $1
	`, integrationID)
	if err != nil {
		return nil, fmt.Errorf("list hidden wazzup channels: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list hidden wazzup channels: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GetChannelBranchID возвращает филиал канала по внешнему ID (для входящего лида).
// nil без ошибки — канал не найден или не привязан к филиалу.
func (r *wazzupRepository) GetChannelBranchID(ctx context.Context, integrationID int, externalChannelID string) (*int, error) {
	externalChannelID = strings.TrimSpace(externalChannelID)
	if externalChannelID == "" {
		return nil, nil
	}
	var branchID sql.NullInt64
	err := r.db.QueryRowContext(ctx, `
		SELECT branch_id FROM wazzup_channels
		WHERE integration_id = $1 AND external_channel_id = $2
		LIMIT 1
	`, integrationID, externalChannelID).Scan(&branchID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get channel branch: %w", err)
	}
	if !branchID.Valid {
		return nil, nil
	}
	id := int(branchID.Int64)
	return &id, nil
}

func (r *wazzupRepository) RegisterDedup(ctx context.Context, integrationID int, externalID string) (bool, error) {
	const q = `
		INSERT INTO wazzup_dedup (integration_id, external_id)
		VALUES ($1, $2)
		ON CONFLICT (integration_id, external_id) DO NOTHING
	`
	res, err := r.db.ExecContext(ctx, q, integrationID, strings.TrimSpace(externalID))
	if err != nil {
		return false, fmt.Errorf("register dedup: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("register dedup rows affected: %w", err)
	}
	return affected > 0, nil
}

func (r *wazzupRepository) FindClientByPhone(ctx context.Context, phone string) (int, error) {
	normalizedPhone := normalizePhone(phone)
	if normalizedPhone == "" {
		return 0, nil
	}
	const q = `
		SELECT id
		FROM clients
		WHERE regexp_replace(COALESCE(primary_phone, phone, ''), '\D', '', 'g') = $1
		ORDER BY id
		LIMIT 1
	`
	var clientID int
	err := r.db.QueryRowContext(ctx, q, normalizedPhone).Scan(&clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("find client by phone: %w", err)
	}
	return clientID, nil
}

func (r *wazzupRepository) FindLeadByPhone(ctx context.Context, phone string) (int, error) {
	normalizedPhone := normalizePhone(phone)
	if normalizedPhone == "" {
		return 0, nil
	}
	// Матчим по ПОСЛЕДНИМ 10 цифрам (абонентский номер без кода страны/префикса),
	// чтобы разные представления одного номера — 77.., 87.., 7.. — склеивались в
	// ОДИН лид (Binotel + WhatsApp с одного номера = одна карточка). Для коротких
	// номеров (<10 цифр) — точное совпадение цифр.
	var q string
	if len(normalizedPhone) >= 10 {
		q = `
			SELECT id FROM leads
			WHERE deleted_at IS NULL
			  AND length(regexp_replace(COALESCE(phone, ''), '\D', '', 'g')) >= 10
			  AND RIGHT(regexp_replace(COALESCE(phone, ''), '\D', '', 'g'), 10) = RIGHT($1, 10)
			ORDER BY id
			LIMIT 1
		`
	} else {
		q = `
			SELECT id FROM leads
			WHERE deleted_at IS NULL
			  AND regexp_replace(COALESCE(phone, ''), '\D', '', 'g') = $1
			ORDER BY id
			LIMIT 1
		`
	}
	var leadID int
	err := r.db.QueryRowContext(ctx, q, normalizedPhone).Scan(&leadID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("find lead by phone: %w", err)
	}
	return leadID, nil
}

func (r *wazzupRepository) FindLeadByExternalChatID(ctx context.Context, transport, externalChatID string) (int, error) {
	const q = `
		SELECT c.lead_ref_id
		FROM chats c
		WHERE c.external_provider = 'wazzup'
		  AND c.external_transport = $1
		  AND c.external_chat_id = $2
		  AND c.lead_ref_id IS NOT NULL
		ORDER BY c.id
		LIMIT 1
	`
	var leadID int
	err := r.db.QueryRowContext(ctx, q, strings.ToLower(strings.TrimSpace(transport)), strings.TrimSpace(externalChatID)).Scan(&leadID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("find lead by external chat id: %w", err)
	}
	return leadID, nil
}

// GetChatChannelID возвращает external_channel_id чата по (транспорт, chat_id).
// Нужен, чтобы deep-link «Переписка» открывал iframe на КАНАЛЕ самого чата, а не
// на «первом активном» (иначе переписка открывается от имени чужого/пустого
// канала нового филиала).
// ChatLeadOwner — ответственный в CRM за лид этой переписки (0 — лида нет или
// он ничей). Последний по времени лид чата.
func (r *wazzupRepository) ChatLeadOwner(ctx context.Context, transport, externalChatID string) (int, error) {
	const q = `
		SELECT COALESCE(l.owner_id, 0)
		FROM chats c
		JOIN leads l ON l.id = c.lead_ref_id
		WHERE c.external_provider = 'wazzup'
		  AND c.external_transport = $1
		  AND c.external_chat_id = $2
		  AND l.deleted_at IS NULL
		ORDER BY l.id DESC
		LIMIT 1
	`
	var owner int
	err := r.db.QueryRowContext(ctx, q, strings.ToLower(strings.TrimSpace(transport)), strings.TrimSpace(externalChatID)).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get chat lead owner: %w", err)
	}
	return owner, nil
}

func (r *wazzupRepository) GetChatChannelID(ctx context.Context, transport, externalChatID string) (string, error) {
	const q = `
		SELECT COALESCE(external_channel_id, '')
		FROM chats
		WHERE external_provider = 'wazzup'
		  AND external_transport = $1
		  AND external_chat_id = $2
		  AND COALESCE(external_channel_id, '') <> ''
		ORDER BY id DESC
		LIMIT 1
	`
	var channelID string
	err := r.db.QueryRowContext(ctx, q, strings.ToLower(strings.TrimSpace(transport)), strings.TrimSpace(externalChatID)).Scan(&channelID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get chat channel id: %w", err)
	}
	return channelID, nil
}

// GetChatChannelIDs — все номера (external_channel_id), через которые шла
// переписка с этим чатом, от свежего к старому. Один клиент может писать на
// номера разных филиалов и разных аккаунтов Wazzup.
func (r *wazzupRepository) GetChatChannelIDs(ctx context.Context, transport, externalChatID string) ([]string, error) {
	const q = `
		SELECT external_channel_id
		FROM chats
		WHERE external_provider = 'wazzup'
		  AND external_transport = $1
		  AND external_chat_id = $2
		  AND COALESCE(external_channel_id, '') <> ''
		GROUP BY external_channel_id
		ORDER BY MAX(id) DESC
	`
	rows, err := r.db.QueryContext(ctx, q, strings.ToLower(strings.TrimSpace(transport)), strings.TrimSpace(externalChatID))
	if err != nil {
		return nil, fmt.Errorf("get chat channel ids: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("get chat channel ids: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *wazzupRepository) CreateLeadFromInbound(ctx context.Context, ownerID int, branchID *int, departmentID *int, phone, source, firstMessage string) (int, error) {
	description := strings.TrimSpace(firstMessage)
	normalizedPhone := normalizePhone(phone)
	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		source = "whatsapp"
	}

	var title string
	switch source {
	case "telegram":
		if phone != "" {
			title = fmt.Sprintf("Лид из Telegram +%s", normalizedPhone)
		} else {
			title = "Лид из Telegram"
		}
	case "instagram":
		if phone != "" {
			title = fmt.Sprintf("Лид из Instagram +%s", normalizedPhone)
		} else {
			title = "Лид из Instagram"
		}
	default:
		title = fmt.Sprintf("Лид из WhatsApp +%s", normalizedPhone)
	}

	resolvedOwner, err := resolveAutoLeadOwner(ctx, r.db, ownerID)
	if err != nil {
		return 0, fmt.Errorf("create lead from inbound: %w", err)
	}

	// branch_id: филиал канала Wazzup (разделение по филиалам), с откатом на филиал
	// владельца интеграции, если канал не привязан к филиалу.
	var branchArg any
	if branchID != nil {
		branchArg = *branchID
	}

	// department_id: отдел канала (выделенная линия — напр. жалобы ОКК), с
	// откатом на отдел владельца интеграции / воронки продаж, как было раньше.
	var departmentArg any
	if departmentID != nil {
		departmentArg = *departmentID
	}

	// Inbound leads land on the first stage of the default sales funnel so they
	// show up as "Новая заявка" cards on the kanban board (ТЗ 04.07.2026, п.1.1).
	//
	// Ответственного у входящего лида НЕТ (ТЗ «доработки CRM КУБ», п.9: «убрать
	// привязку к Админичу, все лиды — в общий список»). Раньше лид записывался
	// на владельца интеграции Wazzup (аккаунт админа) и «парковался» на нём.
	// От владельца интеграции берём только филиал — для каналов, не привязанных
	// к филиалу, как было раньше. Отдел — канала, иначе отдел воронки продаж
	// (отдел админа «Администрация» входящему лиду не подходит).
	// Воронка — колл-центр, если включён маршрут «входящие сначала в
	// колл-центр» (замечания 13.11.2026), иначе воронка продаж. Отдел лида в
	// колл-центре — отдел колл-центра; оператор передаёт лид в продажи.
	funnelExpr := inboundFunnelIDSQL("$8")
	q := `
		INSERT INTO leads (title, description, phone, source, owner_id, branch_id, department_id, status, funnel_id, stage_id)
		VALUES ($1, $2, NULLIF($3, ''), $4, NULL,
			COALESCE($7::int, (SELECT branch_id FROM users WHERE $5 > 0 AND id = $5)),
			CASE WHEN ` + funnelExpr + ` = (SELECT id FROM funnels WHERE code = '` + CallcenterFunnelCode + `')
			     THEN (SELECT department_id FROM funnels WHERE code = '` + CallcenterFunnelCode + `')
			     ELSE COALESCE($8::int, (SELECT f.department_id FROM funnels f WHERE f.code = 'sales_default'))
			END,
			$6,
			` + funnelExpr + `,
			` + inboundFirstStageSQL(funnelExpr) + `)
		RETURNING id
	`
	var leadID int
	if err := r.db.QueryRowContext(ctx, q, title, description, normalizedPhone, source, resolvedOwner, "new", branchArg, departmentArg).Scan(&leadID); err != nil {
		return 0, fmt.Errorf("create lead from inbound: %w", err)
	}
	return leadID, nil
}

func (r *wazzupRepository) UpdateLeadDescriptionIfEmpty(ctx context.Context, leadID int, firstMessage string) error {
	const q = `
		UPDATE leads
		SET description = $1
		WHERE id = $2
		  AND (description IS NULL OR BTRIM(description) = '')
	`
	_, err := r.db.ExecContext(ctx, q, strings.TrimSpace(firstMessage), leadID)
	if err != nil {
		return fmt.Errorf("update lead description if empty: %w", err)
	}
	return nil
}

func (r *wazzupRepository) GetLeadPhoneByID(ctx context.Context, leadID int) (string, error) {
	const q = `SELECT COALESCE(phone, '') FROM leads WHERE id = $1`
	var phone string
	err := r.db.QueryRowContext(ctx, q, leadID).Scan(&phone)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get lead phone by id: %w", err)
	}
	return phone, nil
}

func (r *wazzupRepository) GetClientPhoneByID(ctx context.Context, clientID int) (string, error) {
	const q = `SELECT COALESCE(primary_phone, phone, '') FROM clients WHERE id = $1`
	var phone string
	err := r.db.QueryRowContext(ctx, q, clientID).Scan(&phone)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get client phone by id: %w", err)
	}
	return phone, nil
}

func (r *wazzupRepository) UpsertExternalChat(ctx context.Context, in ExternalChatUpsert) (dialog *models.WazzupDialog, err error) {
	in.Transport = strings.ToLower(strings.TrimSpace(in.Transport))
	in.ExternalChatID = strings.TrimSpace(in.ExternalChatID)
	in.ExternalChannelID = strings.TrimSpace(in.ExternalChannelID)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if in.DisplayName == "" {
		in.DisplayName = firstNonEmptyString(in.Username, in.Phone, in.ExternalChatID)
	}
	if in.LastMessageAt.IsZero() {
		in.LastMessageAt = time.Now()
	}
	raw := in.RawPayload
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin external chat tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	const findQ = `
		SELECT id
		FROM chats
		WHERE external_provider = 'wazzup'
		  AND external_transport = $1
		  AND external_chat_id = $2
		  AND COALESCE(external_channel_id, '') = $3
		ORDER BY id
		LIMIT 1
	`
	var chatID int
	findErr := tx.QueryRowContext(ctx, findQ, in.Transport, in.ExternalChatID, in.ExternalChannelID).Scan(&chatID)
	if findErr != nil && !errors.Is(findErr, sql.ErrNoRows) {
		return nil, fmt.Errorf("find external chat: %w", findErr)
	}

	var branchID sql.NullInt64
	if in.BranchID != nil {
		branchID = sql.NullInt64{Int64: int64(*in.BranchID), Valid: true}
	}
	var clientID sql.NullInt64
	if in.ClientID != nil {
		clientID = sql.NullInt64{Int64: int64(*in.ClientID), Valid: true}
	}
	var leadID sql.NullInt64
	if in.LeadID != nil {
		leadID = sql.NullInt64{Int64: int64(*in.LeadID), Valid: true}
	}

	if errors.Is(findErr, sql.ErrNoRows) {
		const insertQ = `
			INSERT INTO chats (
				name, creator_id, is_group, branch_id,
				external_provider, external_transport, external_chat_id, external_channel_id,
				external_display_name, external_username, external_phone, external_raw_payload,
				external_last_message_at, external_last_inbound_at, external_last_outbound_at,
				client_ref_id, lead_ref_id
			)
			VALUES (
				$1, $2, FALSE, COALESCE($3, (SELECT branch_id FROM users WHERE id = $2)),
				'wazzup', $4, $5, NULLIF($6, ''),
				NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''), $10::jsonb,
				$11::timestamptz,
				CASE WHEN $12 = 'incoming' THEN $11::timestamptz ELSE NULL END,
				CASE WHEN $12 = 'outgoing' THEN $11::timestamptz ELSE NULL END,
				$13, $14
			)
			RETURNING id
		`
		if err = tx.QueryRowContext(ctx, insertQ,
			in.DisplayName,
			in.OwnerUserID,
			branchID,
			in.Transport,
			in.ExternalChatID,
			in.ExternalChannelID,
			in.DisplayName,
			strings.TrimSpace(in.Username),
			normalizePhone(in.Phone),
			string(raw),
			in.LastMessageAt,
			strings.ToLower(strings.TrimSpace(in.Direction)),
			clientID,
			leadID,
		).Scan(&chatID); err != nil {
			return nil, fmt.Errorf("insert external chat: %w", err)
		}
	} else {
		const updateQ = `
			UPDATE chats
			SET name = COALESCE(NULLIF($1, ''), name),
			    branch_id = COALESCE($2, branch_id, (SELECT branch_id FROM users WHERE id = $11)),
			    external_display_name = COALESCE(NULLIF($1, ''), external_display_name),
			    external_username = COALESCE(NULLIF($3, ''), external_username),
			    external_phone = COALESCE(NULLIF($4, ''), external_phone),
			    external_raw_payload = $5::jsonb,
			    external_last_message_at = GREATEST(COALESCE(external_last_message_at, $6), $6),
			    external_last_inbound_at = CASE WHEN $7 = 'incoming' THEN GREATEST(COALESCE(external_last_inbound_at, $6), $6) ELSE external_last_inbound_at END,
			    external_last_outbound_at = CASE WHEN $7 = 'outgoing' THEN GREATEST(COALESCE(external_last_outbound_at, $6), $6) ELSE external_last_outbound_at END,
			    client_ref_id = COALESCE($8, client_ref_id),
			    lead_ref_id = COALESCE($9, lead_ref_id)
			WHERE id = $10
		`
		if _, err = tx.ExecContext(ctx, updateQ,
			in.DisplayName,
			branchID,
			strings.TrimSpace(in.Username),
			normalizePhone(in.Phone),
			string(raw),
			in.LastMessageAt,
			strings.ToLower(strings.TrimSpace(in.Direction)),
			clientID,
			leadID,
			chatID,
			in.OwnerUserID,
		); err != nil {
			return nil, fmt.Errorf("update external chat: %w", err)
		}
	}

	const memberQ = `
		INSERT INTO chat_members (chat_id, user_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT (chat_id, user_id) DO NOTHING
	`
	if _, err = tx.ExecContext(ctx, memberQ, chatID, in.OwnerUserID); err != nil {
		return nil, fmt.Errorf("insert external chat member: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit external chat tx: %w", err)
	}

	return r.getExternalDialogByID(ctx, chatID)
}

func (r *wazzupRepository) CreateExternalMessage(ctx context.Context, in ExternalMessageCreate) (*models.WazzupDialogMessage, bool, error) {
	in.ExternalMessageID = strings.TrimSpace(in.ExternalMessageID)
	in.Transport = strings.ToLower(strings.TrimSpace(in.Transport))
	in.Direction = strings.ToLower(strings.TrimSpace(in.Direction))
	if in.Direction == "" {
		in.Direction = "incoming"
	}
	if in.Status == "" {
		if in.Direction == "outgoing" {
			in.Status = "sent"
		} else {
			in.Status = "received"
		}
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now()
	}
	raw := in.RawPayload
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if in.ExternalMessageID != "" {
		const findQ = `
			SELECT id, chat_id, sender_id, text, external_direction, external_status, external_transport,
			       COALESCE(external_message_id, ''), COALESCE(external_channel_id, ''), external_raw_payload, created_at
			FROM messages
			WHERE external_provider = 'wazzup'
			  AND external_message_id = $1
			LIMIT 1
		`
		rows, err := r.db.QueryContext(ctx, findQ, in.ExternalMessageID)
		if err != nil {
			return nil, false, fmt.Errorf("find external message: %w", err)
		}
		msgs, scanErr := scanWazzupDialogMessages(rows)
		_ = rows.Close()
		if scanErr != nil {
			return nil, false, scanErr
		}
		if len(msgs) > 0 {
			return &msgs[0], false, nil
		}
	}

	var senderID sql.NullInt64
	if in.SenderID != nil {
		senderID = sql.NullInt64{Int64: int64(*in.SenderID), Valid: true}
	}
	const insertQ = `
		INSERT INTO messages (
			chat_id, sender_id, text, attachments, created_at,
			external_provider, external_transport, external_message_id, external_channel_id,
			external_direction, external_status, external_raw_payload
		)
		VALUES ($1, $2, $3, '[]'::jsonb, $4, 'wazzup', $5, NULLIF($6, ''), NULLIF($7, ''), $8, $9, $10::jsonb)
		RETURNING id, chat_id, sender_id, text, external_direction, external_status, external_transport,
		          COALESCE(external_message_id, ''), COALESCE(external_channel_id, ''), external_raw_payload, created_at
	`
	rows, err := r.db.QueryContext(ctx, insertQ,
		in.ChatID,
		senderID,
		strings.TrimSpace(in.Text),
		in.CreatedAt,
		in.Transport,
		in.ExternalMessageID,
		strings.TrimSpace(in.ExternalChannelID),
		in.Direction,
		strings.ToLower(strings.TrimSpace(in.Status)),
		string(raw),
	)
	if err != nil {
		if IsSQLState(err, SQLStateUniqueViolation) && in.ExternalMessageID != "" {
			return r.CreateExternalMessage(ctx, in)
		}
		return nil, false, fmt.Errorf("insert external message: %w", err)
	}
	msgs, scanErr := scanWazzupDialogMessages(rows)
	_ = rows.Close()
	if scanErr != nil {
		return nil, false, scanErr
	}
	if len(msgs) == 0 {
		return nil, false, sql.ErrNoRows
	}
	return &msgs[0], true, nil
}

func (r *wazzupRepository) ListExternalDialogs(ctx context.Context, userID int, transport string) ([]models.WazzupDialog, error) {
	transport = strings.ToLower(strings.TrimSpace(transport))
	args := []any{userID}
	where := "c.external_provider = 'wazzup' AND EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = c.id AND cm.user_id = $1)"
	if transport != "" {
		args = append(args, transport)
		where += fmt.Sprintf(" AND c.external_transport = $%d", len(args))
	}
	q := fmt.Sprintf(`
		SELECT c.id, c.external_provider, c.external_transport, c.external_chat_id, COALESCE(c.external_channel_id, ''),
		       COALESCE(c.external_display_name, c.name), COALESCE(c.external_username, ''), COALESCE(c.external_phone, ''),
		       COALESCE(lm.text, ''), lm.created_at,
		       COALESCE(unread.unread_count, 0),
		       c.client_ref_id, c.lead_ref_id, c.branch_id
		FROM chats c
		LEFT JOIN LATERAL (
			SELECT text, created_at
			FROM messages m
			WHERE m.chat_id = c.id
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		) lm ON TRUE
		LEFT JOIN LATERAL (
			SELECT COUNT(*) AS unread_count
			FROM messages m
			LEFT JOIN chat_read_state crs ON crs.chat_id = m.chat_id AND crs.user_id = $1
			WHERE m.chat_id = c.id
			  AND m.external_direction = 'incoming'
			  AND m.id > COALESCE(crs.last_read_message_id, 0)
		) unread ON TRUE
		WHERE %s
		ORDER BY COALESCE(lm.created_at, c.external_last_message_at, c.created_at) DESC, c.id DESC
	`, where)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list external dialogs: %w", err)
	}
	defer rows.Close()
	return scanWazzupDialogs(rows)
}

func (r *wazzupRepository) GetExternalDialog(ctx context.Context, userID, chatID int) (*models.WazzupDialog, error) {
	const q = `
		SELECT c.id, c.external_provider, c.external_transport, c.external_chat_id, COALESCE(c.external_channel_id, ''),
		       COALESCE(c.external_display_name, c.name), COALESCE(c.external_username, ''), COALESCE(c.external_phone, ''),
		       COALESCE(lm.text, ''), lm.created_at,
		       COALESCE(unread.unread_count, 0),
		       c.client_ref_id, c.lead_ref_id, c.branch_id
		FROM chats c
		LEFT JOIN LATERAL (
			SELECT text, created_at
			FROM messages m
			WHERE m.chat_id = c.id
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		) lm ON TRUE
		LEFT JOIN LATERAL (
			SELECT COUNT(*) AS unread_count
			FROM messages m
			LEFT JOIN chat_read_state crs ON crs.chat_id = m.chat_id AND crs.user_id = $1
			WHERE m.chat_id = c.id
			  AND m.external_direction = 'incoming'
			  AND m.id > COALESCE(crs.last_read_message_id, 0)
		) unread ON TRUE
		WHERE c.id = $2
		  AND c.external_provider = 'wazzup'
		  AND EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = c.id AND cm.user_id = $1)
	`
	rows, err := r.db.QueryContext(ctx, q, userID, chatID)
	if err != nil {
		return nil, fmt.Errorf("get external dialog: %w", err)
	}
	defer rows.Close()
	dialogs, err := scanWazzupDialogs(rows)
	if err != nil {
		return nil, err
	}
	if len(dialogs) == 0 {
		return nil, nil
	}
	return &dialogs[0], nil
}

func (r *wazzupRepository) ListExternalMessages(ctx context.Context, userID, chatID int, limit, offset int) ([]models.WazzupDialogMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	const q = `
		SELECT m.id, m.chat_id, m.sender_id, m.text, m.external_direction, m.external_status, m.external_transport,
		       COALESCE(m.external_message_id, ''), COALESCE(m.external_channel_id, ''), m.external_raw_payload, m.created_at
		FROM messages m
		JOIN chats c ON c.id = m.chat_id
		WHERE m.chat_id = $1
		  AND c.external_provider = 'wazzup'
		  AND EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = m.chat_id AND cm.user_id = $2)
		ORDER BY m.created_at ASC, m.id ASC
		LIMIT $3 OFFSET $4
	`
	rows, err := r.db.QueryContext(ctx, q, chatID, userID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list external messages: %w", err)
	}
	msgs, scanErr := scanWazzupDialogMessages(rows)
	_ = rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if len(msgs) > 0 {
		lastID := msgs[len(msgs)-1].ID
		const readQ = `
			INSERT INTO chat_read_state (chat_id, user_id, last_read_message_id, read_at)
			VALUES ($1, $2, $3, NOW())
			ON CONFLICT (chat_id, user_id) DO UPDATE
			SET last_read_message_id = GREATEST(COALESCE(chat_read_state.last_read_message_id, 0), EXCLUDED.last_read_message_id),
			    read_at = NOW()
		`
		if _, err := r.db.ExecContext(ctx, readQ, chatID, userID, lastID); err != nil {
			return nil, fmt.Errorf("mark external messages read: %w", err)
		}
	}
	return msgs, nil
}

func (r *wazzupRepository) getExternalDialogByID(ctx context.Context, chatID int) (*models.WazzupDialog, error) {
	const q = `
		SELECT c.id, c.external_provider, c.external_transport, c.external_chat_id, COALESCE(c.external_channel_id, ''),
		       COALESCE(c.external_display_name, c.name), COALESCE(c.external_username, ''), COALESCE(c.external_phone, ''),
		       COALESCE(lm.text, ''), lm.created_at,
		       0,
		       c.client_ref_id, c.lead_ref_id, c.branch_id
		FROM chats c
		LEFT JOIN LATERAL (
			SELECT text, created_at
			FROM messages m
			WHERE m.chat_id = c.id
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		) lm ON TRUE
		WHERE c.id = $1
		  AND c.external_provider = 'wazzup'
	`
	rows, err := r.db.QueryContext(ctx, q, chatID)
	if err != nil {
		return nil, fmt.Errorf("get external dialog by id: %w", err)
	}
	defer rows.Close()
	dialogs, err := scanWazzupDialogs(rows)
	if err != nil {
		return nil, err
	}
	if len(dialogs) == 0 {
		return nil, nil
	}
	return &dialogs[0], nil
}

func scanWazzupDialogs(rows *sql.Rows) ([]models.WazzupDialog, error) {
	var out []models.WazzupDialog
	for rows.Next() {
		var d models.WazzupDialog
		var lastAt sql.NullTime
		var clientID, leadID, branchID sql.NullInt64
		if err := rows.Scan(
			&d.ID,
			&d.Provider,
			&d.Transport,
			&d.ExternalChatID,
			&d.ExternalChannelID,
			&d.DisplayName,
			&d.Username,
			&d.Phone,
			&d.LastMessageText,
			&lastAt,
			&d.UnreadCount,
			&clientID,
			&leadID,
			&branchID,
		); err != nil {
			return nil, fmt.Errorf("scan wazzup dialog: %w", err)
		}
		if lastAt.Valid {
			t := lastAt.Time
			d.LastMessageAt = &t
		}
		if clientID.Valid {
			v := int(clientID.Int64)
			d.ClientID = &v
		}
		if leadID.Valid {
			v := int(leadID.Int64)
			d.LeadID = &v
		}
		if branchID.Valid {
			v := int(branchID.Int64)
			d.BranchID = &v
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanWazzupDialogMessages(rows *sql.Rows) ([]models.WazzupDialogMessage, error) {
	var out []models.WazzupDialogMessage
	for rows.Next() {
		var m models.WazzupDialogMessage
		var senderID sql.NullInt64
		var raw []byte
		if err := rows.Scan(
			&m.ID,
			&m.ChatID,
			&senderID,
			&m.Text,
			&m.Direction,
			&m.Status,
			&m.Transport,
			&m.ExternalMessageID,
			&m.ExternalChannelID,
			&raw,
			&m.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan wazzup dialog message: %w", err)
		}
		if senderID.Valid {
			v := int(senderID.Int64)
			m.SenderID = &v
		}
		if len(raw) > 0 {
			m.RawPayload = append(json.RawMessage(nil), raw...)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func normalizePhone(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	b := strings.Builder{}
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func newWebhookToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate webhook token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func scanWazzupIntegration(scanner interface{ Scan(dest ...any) error }) (*models.WazzupIntegration, error) {
	integration := &models.WazzupIntegration{}
	if err := scanner.Scan(
		&integration.ID,
		&integration.OwnerUserID,
		&integration.APIKeyEnc,
		&integration.CRMKeyHash,
		&integration.WebhookToken,
		&integration.Enabled,
		&integration.WebhooksURI,
		&integration.CreatedAt,
		&integration.UpdatedAt,
		&integration.Account,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return integration, nil
}

// ChatLeadContact — переписка Wazzup и её последний лид с ответственным.
type ChatLeadContact struct {
	Transport  string
	ChatID     string
	Name       string
	OwnerID    int
	OwnerName  string
	LeadID     int
	LeadTitle  string
	LeadClosed bool
}

// chatLeadContactSQL — последний лид каждой переписки (как ChatLeadOwner и
// кнопка «Профиль») и только переписки номеров этого аккаунта Wazzup. Лид без
// ответственного (или с уволенным) — OwnerID 0: сделка в шапке чата нужна и
// ему (замечание 20.11.2026: из Instagram-чата нельзя перейти к лиду).
const chatLeadContactSQL = `
	SELECT x.transport, x.chat_id, x.name, COALESCE(u.id, 0),
	       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email, ''),
	       x.lead_id, x.lead_title, x.lead_closed
	FROM (
		SELECT DISTINCT ON (c.external_transport, c.external_chat_id)
		       c.external_transport AS transport, c.external_chat_id AS chat_id,
		       COALESCE(NULLIF(BTRIM(c.external_display_name), ''), NULLIF(BTRIM(l.brief_full_name), ''), '') AS name,
		       COALESCE(l.owner_id, 0) AS owner_id,
		       l.id AS lead_id, COALESCE(l.title, '') AS lead_title,
		       COALESCE(l.status, '') IN ('converted', 'cancelled') AS lead_closed
		FROM chats c
		JOIN leads l ON l.id = c.lead_ref_id
		WHERE c.external_provider = 'wazzup'
		  AND c.external_transport IN ('whatsapp', 'instagram', 'telegram')
		  AND COALESCE(c.external_chat_id, '') <> ''
		  AND l.deleted_at IS NULL
		  AND l.is_archived = FALSE
		  -- Переписка номера этого аккаунта. Номер не найден (удалён, старая
		  -- переписка) — только основной аккаунт: дочерний знает лишь свои номера.
		  AND (
		      EXISTS (
		          SELECT 1 FROM wazzup_channels wc
		          JOIN wazzup_integrations wi ON wi.id = wc.integration_id
		          WHERE wc.external_channel_id = c.external_channel_id
		            AND wi.account = $1)
		      OR ($1 = 'main' AND NOT EXISTS (
		          SELECT 1 FROM wazzup_channels wc
		          WHERE wc.external_channel_id = c.external_channel_id))
		  )
		ORDER BY c.external_transport, c.external_chat_id, l.id DESC
	) x
	LEFT JOIN users u ON u.id = x.owner_id AND COALESCE(u.is_active, TRUE) = TRUE
	ORDER BY x.transport, x.chat_id`

// ListChatLeadContacts — переписки аккаунта с их последним лидом (выгрузка
// контактов и сделок со ссылкой на лид в Wazzup).
func (r *wazzupRepository) ListChatLeadContacts(ctx context.Context, account string) ([]ChatLeadContact, error) {
	rows, err := r.db.QueryContext(ctx, chatLeadContactSQL, strings.TrimSpace(account))
	if err != nil {
		return nil, fmt.Errorf("list chat lead contacts: %w", err)
	}
	defer rows.Close()
	out := make([]ChatLeadContact, 0)
	for rows.Next() {
		var c ChatLeadContact
		if err := rows.Scan(&c.Transport, &c.ChatID, &c.Name, &c.OwnerID, &c.OwnerName, &c.LeadID, &c.LeadTitle, &c.LeadClosed); err != nil {
			return nil, fmt.Errorf("scan chat lead contact: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ChatLead — последний лид переписки для контакта и сделки Wazzup: имя
// клиента (из мессенджера, иначе ФИО из брифа), лид и его ответственный.
// nil — у переписки нет лида.
func (r *wazzupRepository) ChatLead(ctx context.Context, transport, externalChatID string) (*ChatLeadContact, error) {
	const q = `
		SELECT c.external_transport, c.external_chat_id,
		       COALESCE(NULLIF(BTRIM(c.external_display_name), ''), NULLIF(BTRIM(l.brief_full_name), ''), ''),
		       COALESCE(l.owner_id, 0), l.id, COALESCE(l.title, ''),
		       COALESCE(l.status, '') IN ('converted', 'cancelled')
		FROM chats c
		JOIN leads l ON l.id = c.lead_ref_id
		WHERE c.external_provider = 'wazzup'
		  AND c.external_transport = $1
		  AND c.external_chat_id = $2
		  AND l.deleted_at IS NULL
		  AND l.is_archived = FALSE
		ORDER BY l.id DESC
		LIMIT 1`
	var c ChatLeadContact
	err := r.db.QueryRowContext(ctx, q, strings.ToLower(strings.TrimSpace(transport)), strings.TrimSpace(externalChatID)).
		Scan(&c.Transport, &c.ChatID, &c.Name, &c.OwnerID, &c.LeadID, &c.LeadTitle, &c.LeadClosed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get chat lead: %w", err)
	}
	return &c, nil
}

// chatAccountCond — переписка (алиас c) с номера аккаунта Wazzup $n. Номер не
// найден (удалён, старая переписка) — только основной аккаунт.
func chatAccountCond(n int) string {
	return fmt.Sprintf(`(
		EXISTS (
			SELECT 1 FROM wazzup_channels wc
			JOIN wazzup_integrations wi ON wi.id = wc.integration_id
			WHERE wc.external_channel_id = c.external_channel_id
			  AND wi.account = $%[1]d)
		OR ($%[1]d = 'main' AND NOT EXISTS (
			SELECT 1 FROM wazzup_channels wc
			WHERE wc.external_channel_id = c.external_channel_id))
	)`, n)
}

// LeadChats — все переписки лида с номеров аккаунта Wazzup (после объединения
// лидов их несколько: WhatsApp и Instagram). Для контактов и сделки Wazzup.
func (r *wazzupRepository) LeadChats(ctx context.Context, leadID int, account string) ([]ChatLeadContact, error) {
	q := `
		SELECT DISTINCT ON (c.external_transport, c.external_chat_id)
		       c.external_transport, c.external_chat_id,
		       COALESCE(NULLIF(BTRIM(c.external_display_name), ''), NULLIF(BTRIM(l.brief_full_name), ''), ''),
		       COALESCE(l.owner_id, 0), l.id, COALESCE(l.title, ''),
		       COALESCE(l.status, '') IN ('converted', 'cancelled')
		FROM chats c
		JOIN leads l ON l.id = c.lead_ref_id
		WHERE c.external_provider = 'wazzup'
		  AND c.lead_ref_id = $1
		  AND c.external_transport IN ('whatsapp', 'instagram', 'telegram')
		  AND COALESCE(c.external_chat_id, '') <> ''
		  AND ` + chatAccountCond(2) + `
		ORDER BY c.external_transport, c.external_chat_id, c.id`
	rows, err := r.db.QueryContext(ctx, q, leadID, strings.TrimSpace(account))
	if err != nil {
		return nil, fmt.Errorf("list lead chats: %w", err)
	}
	defer rows.Close()
	out := make([]ChatLeadContact, 0)
	for rows.Next() {
		var c ChatLeadContact
		if err := rows.Scan(&c.Transport, &c.ChatID, &c.Name, &c.OwnerID, &c.LeadID, &c.LeadTitle, &c.LeadClosed); err != nil {
			return nil, fmt.Errorf("scan lead chat: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MergedLead — лид, объединённый с другим (ушёл в корзину), и куда влит.
type MergedLead struct {
	SourceID int
	TargetID int
}

// ListMergedLeads — объединённые лиды: их сделки в Wazzup надо перенаправить
// на основной лид, иначе ссылка в шапке чата ведёт на удалённую карточку.
func (r *wazzupRepository) ListMergedLeads(ctx context.Context) ([]MergedLead, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, merged_into_id FROM leads
		WHERE merged_into_id IS NOT NULL AND deleted_at IS NOT NULL
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list merged leads: %w", err)
	}
	defer rows.Close()
	out := make([]MergedLead, 0)
	for rows.Next() {
		var m MergedLead
		if err := rows.Scan(&m.SourceID, &m.TargetID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
