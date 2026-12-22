package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Интеграция сайта kubvisa.kz (07.12.2026). Сайт создаёт заявки и обращения,
// читает этапы оформления визы своих клиентов и получает события. Таблицы —
// миграция 110, настройки — в crm_settings с префиксом "site.".

const (
	SiteSettingAPIKeyHash    = "site.api_key_hash"
	SiteSettingAPIKeyHint    = "site.api_key_hint"
	SiteSettingWebhookURL    = "site.webhook_url"
	SiteSettingWebhookSecret = "site.webhook_secret"
	SiteSettingBranchIDs     = "site.branch_ids"
	SiteSettingFunnels       = "site.funnels"
	// Анкета по ссылке из CRM (15.12.2026): адрес API анкет на сайте и ключ,
	// которым CRM подписывает запросы к нему (выдаёт сайт).
	SiteSettingAnketaAPIURL = "site.anketa_api_url"
	SiteSettingAnketaKey    = "site.anketa_key"
)

// SiteAnketaAPIDefault — адрес API анкет, если в настройках не задан другой.
const SiteAnketaAPIDefault = "https://kubvisa.kz/api/crm/anketa"

// Статусы обращений.
const (
	SiteTicketNew        = "new"
	SiteTicketInProgress = "in_progress"
	SiteTicketAnswered   = "answered"
	SiteTicketClosed     = "closed"
)

var (
	// ErrSiteIdempotencyConflict — тот же ключ идемпотентности с другими данными.
	ErrSiteIdempotencyConflict = errors.New("site: idempotency key reused with different data")
	ErrSiteNotFound            = errors.New("site: not found")
	ErrSiteNoOwner             = errors.New("site: no active administrator to own new client cards")
)

// SiteSettings — настройки интеграции.
type SiteSettings struct {
	APIKeyHash    string
	APIKeyHint    string
	WebhookURL    string
	WebhookSecret string
	// BranchIDs — филиалы, доступные сайту; пусто — все активные.
	BranchIDs []int
	// Funnels — воронка по типу заявки (visa, vacancy, consultation); нет
	// записи — входящий маршрут CRM (колл-центр или продажи).
	Funnels map[string]int
	// AnketaAPIURL, AnketaKey — запрос ссылки на анкету у сайта.
	AnketaAPIURL string
	AnketaKey    string
}

type SiteIntegrationRepository struct {
	db *sql.DB
}

func NewSiteIntegrationRepository(db *sql.DB) *SiteIntegrationRepository {
	return &SiteIntegrationRepository{db: db}
}

func (r *SiteIntegrationRepository) DB() *sql.DB { return r.db }

// ---------------------------------------------------------------- настройки

func (r *SiteIntegrationRepository) LoadSettings(ctx context.Context) (*SiteSettings, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT key, value FROM crm_settings WHERE key LIKE 'site.%'`)
	if err != nil {
		return nil, fmt.Errorf("load site settings: %w", err)
	}
	defer rows.Close()
	s := &SiteSettings{Funnels: map[string]int{}}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		switch k {
		case SiteSettingAPIKeyHash:
			s.APIKeyHash = v
		case SiteSettingAPIKeyHint:
			s.APIKeyHint = v
		case SiteSettingWebhookURL:
			s.WebhookURL = v
		case SiteSettingWebhookSecret:
			s.WebhookSecret = v
		case SiteSettingBranchIDs:
			_ = json.Unmarshal([]byte(v), &s.BranchIDs)
		case SiteSettingFunnels:
			_ = json.Unmarshal([]byte(v), &s.Funnels)
		case SiteSettingAnketaAPIURL:
			s.AnketaAPIURL = v
		case SiteSettingAnketaKey:
			s.AnketaKey = v
		}
	}
	return s, rows.Err()
}

// SaveSettings сохраняет несколько ключей одной транзакцией.
func (r *SiteIntegrationRepository) SaveSettings(ctx context.Context, values map[string]string, userID int) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range values {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO crm_settings (key, value, updated_at, updated_by)
			VALUES ($1, $2, NOW(), NULLIF($3, 0))
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW(), updated_by = EXCLUDED.updated_by`,
			k, v, userID); err != nil {
			return fmt.Errorf("save site setting %s: %w", k, err)
		}
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- справочники

type SiteBranch struct {
	ID   int
	Name string
	Code string
}

func (r *SiteIntegrationRepository) ActiveBranches(ctx context.Context) ([]SiteBranch, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, code FROM branches WHERE is_active = TRUE ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("site branches: %w", err)
	}
	defer rows.Close()
	var out []SiteBranch
	for rows.Next() {
		var b SiteBranch
		if err := rows.Scan(&b.ID, &b.Name, &b.Code); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// FunnelExists — воронка есть и активна.
func (r *SiteIntegrationRepository) FunnelExists(ctx context.Context, id int) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM funnels WHERE id = $1 AND is_active = TRUE)`, id).Scan(&ok)
	return ok, err
}

type SiteFunnel struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func (r *SiteIntegrationRepository) ActiveFunnels(ctx context.Context) ([]SiteFunnel, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name FROM funnels WHERE is_active = TRUE ORDER BY sort_order, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SiteFunnel{}
	for rows.Next() {
		var f SiteFunnel
		if err := rows.Scan(&f.ID, &f.Name); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// PublicStages — все тексты этапов, которые может увидеть клиент.
func (r *SiteIntegrationRepository) PublicStages(ctx context.Context) ([]string, error) {
	codes, err := r.PublicCodes(ctx, "case")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		out = append(out, c.Name)
	}
	return out, nil
}

// SitePublicCode — этап визы или статус заявки так, как его видит клиент
// (справочник site_public_codes, миграция 116).
type SitePublicCode struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	IsFinal bool   `json:"is_final"`
}

// PublicCodes — справочник по области: case — этапы визы, lead — статусы заявки.
func (r *SiteIntegrationRepository) PublicCodes(ctx context.Context, scope string) ([]SitePublicCode, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT code, name, is_final FROM site_public_codes WHERE scope = $1 ORDER BY position, code`, scope)
	if err != nil {
		return nil, fmt.Errorf("site public codes: %w", err)
	}
	defer rows.Close()
	out := []SitePublicCode{}
	for rows.Next() {
		var c SitePublicCode
		if err := rows.Scan(&c.Code, &c.Name, &c.IsFinal); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SiteStageTitle — этап воронки и то, как его видит клиент: код этапа визы
// (для сделок) и код статуса заявки (для лидов). Пустой код — автоматически;
// CaseEffective — какой этап визы клиент видит сейчас.
type SiteStageTitle struct {
	StageID       int    `json:"stage_id"`
	StageName     string `json:"stage_name"`
	FunnelID      int    `json:"funnel_id"`
	FunnelName    string `json:"funnel_name"`
	CaseCode      string `json:"case_code"`
	LeadCode      string `json:"lead_code"`
	CaseEffective string `json:"case_effective"`
}

func (r *SiteIntegrationRepository) StageTitles(ctx context.Context) ([]SiteStageTitle, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT fs.id, fs.name, f.id, f.name, COALESCE(st.case_code, ''), COALESCE(st.lead_code, ''),
		       site_case_stage_code(fs.id, NULL)
		FROM funnel_stages fs
		JOIN funnels f ON f.id = fs.funnel_id
		LEFT JOIN site_stage_titles st ON st.stage_id = fs.id
		WHERE fs.is_active = TRUE AND f.is_active = TRUE
		ORDER BY f.sort_order, f.id, fs.position, fs.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SiteStageTitle{}
	for rows.Next() {
		var s SiteStageTitle
		if err := rows.Scan(&s.StageID, &s.StageName, &s.FunnelID, &s.FunnelName, &s.CaseCode, &s.LeadCode, &s.CaseEffective); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SiteStageCodes — коды этапа для клиента; пустой — автоматически.
type SiteStageCodes struct {
	CaseCode string
	LeadCode string
}

// SaveStageTitles сохраняет коды этапов. Оба кода пустые — настройка этапа
// убирается и коды подбираются автоматически.
func (r *SiteIntegrationRepository) SaveStageTitles(ctx context.Context, codes map[int]SiteStageCodes) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, c := range codes {
		if c.CaseCode == "" && c.LeadCode == "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM site_stage_titles WHERE stage_id = $1`, id); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO site_stage_titles (stage_id, case_code, lead_code, updated_at)
			SELECT $1, NULLIF($2, ''), NULLIF($3, ''), NOW() WHERE EXISTS (SELECT 1 FROM funnel_stages WHERE id = $1)
			ON CONFLICT (stage_id) DO UPDATE SET case_code = EXCLUDED.case_code, lead_code = EXCLUDED.lead_code, updated_at = NOW()`,
			id, c.CaseCode, c.LeadCode); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Смена кодов меняет то, что видят клиенты: статусы их заявок пересчитываем
	// сразу (события уйдут сайту), этапы сделок — при следующем движении.
	if _, err := r.db.ExecContext(ctx, `
		SELECT site_refresh_lead_status(lead_id) FROM site_lead_requests WHERE lead_id IS NOT NULL`); err != nil {
		return fmt.Errorf("site refresh lead statuses: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------- поиск карточки

// phoneTail — последние 10 цифр телефона: в карточках номера записаны
// по-разному (+7 (701) 123-45-67, 77011234567, 8701…).
func phoneTail(phone string) string {
	d := normalizePhone(phone)
	if len(d) > 10 {
		d = d[len(d)-10:]
	}
	return d
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

const siteClientBase = `
	SELECT c.id
	FROM clients c
	LEFT JOIN client_individual_profiles p ON p.client_id = c.id
	WHERE c.deleted_at IS NULL AND `

const siteClientOrder = ` ORDER BY c.updated_at DESC, c.id DESC LIMIT 20`

func scanIDs(rows *sql.Rows, err error) ([]int, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func clientsByIIN(ctx context.Context, q queryer, iin string) ([]int, error) {
	if iin == "" {
		return nil, nil
	}
	return scanIDs(q.QueryContext(ctx, siteClientBase+
		`(p.iin = $1 OR c.iin = $1 OR c.bin_iin = $1)`+siteClientOrder, iin))
}

const sitePhoneCond = `(RIGHT(regexp_replace(COALESCE(c.primary_phone, ''), '\D', '', 'g'), 10) = $1
	OR RIGHT(regexp_replace(COALESCE(c.phone, ''), '\D', '', 'g'), 10) = $1)`

func clientsByPhone(ctx context.Context, q queryer, phone string) ([]int, error) {
	tail := phoneTail(phone)
	if len(tail) != 10 {
		return nil, nil
	}
	return scanIDs(q.QueryContext(ctx, siteClientBase+sitePhoneCond+siteClientOrder, tail))
}

func clientsByEmail(ctx context.Context, q queryer, email string) ([]int, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, nil
	}
	return scanIDs(q.QueryContext(ctx, siteClientBase+
		`(LOWER(BTRIM(COALESCE(c.primary_email, ''))) = $1 OR LOWER(BTRIM(COALESCE(c.email, ''))) = $1)`+siteClientOrder, email))
}

// SiteLookupResult — ответ поиска карточки по подтверждённому телефону.
type SiteLookupResult struct {
	Match     string // found, not_found, mismatch
	ContactID int
}

// Lookup ищет карточку по телефону и, если передан, по ИИН. Найденная
// карточка становится карточкой сайта: по ней сайт видит услуги и события.
func (r *SiteIntegrationRepository) Lookup(ctx context.Context, phone, iin string) (*SiteLookupResult, error) {
	tail := phoneTail(phone)
	if iin != "" {
		ids, err := clientsByIIN(ctx, r.db, iin)
		if err != nil {
			return nil, fmt.Errorf("site lookup by iin: %w", err)
		}
		if len(ids) > 0 {
			match, err := scanIDs(r.db.QueryContext(ctx, `
				SELECT c.id FROM clients c WHERE c.id = ANY($2) AND `+sitePhoneCond+`
				ORDER BY c.updated_at DESC, c.id DESC LIMIT 1`, tail, pq.Array(ids)))
			if err != nil {
				return nil, fmt.Errorf("site lookup iin phone: %w", err)
			}
			if len(match) == 0 {
				return &SiteLookupResult{Match: "mismatch"}, nil
			}
			return r.linkFound(ctx, match[0])
		}
	}
	ids, err := clientsByPhone(ctx, r.db, phone)
	if err != nil {
		return nil, fmt.Errorf("site lookup by phone: %w", err)
	}
	if len(ids) == 0 {
		return &SiteLookupResult{Match: "not_found"}, nil
	}
	return r.linkFound(ctx, ids[0])
}

func (r *SiteIntegrationRepository) linkFound(ctx context.Context, clientID int) (*SiteLookupResult, error) {
	if _, err := r.db.ExecContext(ctx,
		`INSERT INTO site_contacts (client_id, created_by_site) VALUES ($1, FALSE) ON CONFLICT (client_id) DO NOTHING`,
		clientID); err != nil {
		return nil, fmt.Errorf("site link contact: %w", err)
	}
	return &SiteLookupResult{Match: "found", ContactID: clientID}, nil
}

// IsSiteContact — карточка известна сайту (создана заявкой или найдена поиском).
func (r *SiteIntegrationRepository) IsSiteContact(ctx context.Context, clientID int) (bool, error) {
	var ok bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM site_contacts sc JOIN clients c ON c.id = sc.client_id
		               WHERE sc.client_id = $1 AND c.deleted_at IS NULL)`, clientID).Scan(&ok)
	return ok, err
}

// ---------------------------------------------------------------- заявки

// SiteLeadInput — проверенная заявка с сайта.
type SiteLeadInput struct {
	IdempotencyKey string
	RequestHash    string

	LastName  string
	FirstName string
	Phone     string // +7XXXXXXXXXX
	Email     string
	City      string
	IIN       string

	Kind          string
	VisaType      string
	Country       string
	VisaTypeTitle string
	Comment       string
	BranchID      int
	FunnelID      *int
	// Franchise — данные заявки на франшизу (JSON), только для kind=franchise.
	Franchise []byte
	// Anketa — полная анкета клиента (contact.profile). С ней карточка клиента
	// создаётся только после одобрения заявки в Ленте.
	Anketa       *SiteAnketa
	AnketaFields []SiteAnketaField

	Title       string
	Description string
}

// SiteLeadResult — ответ на заявку; сохраняется и отдаётся при повторах.
type SiteLeadResult struct {
	ContactID         int  `json:"contact_id"`
	LeadID            int  `json:"lead_id"`
	ContactCreated    bool `json:"contact_created"`
	PossibleDuplicate bool `json:"possible_duplicate"`
	// ContactPending — анкета ждёт проверки в CRM: карточки ещё нет,
	// contact_id = null; после одобрения придёт событие anketa.approved.
	ContactPending bool `json:"-"`
	// ContactRejected — анкету отклонили в CRM: карточка не создана.
	ContactRejected bool `json:"-"`
}

// MarshalJSON: пока анкета на проверке, contact_id — null и contact_status = pending_approval.
func (r SiteLeadResult) MarshalJSON() ([]byte, error) {
	out := map[string]any{"contact_id": r.ContactID, "lead_id": r.LeadID,
		"contact_created": r.ContactCreated, "possible_duplicate": r.PossibleDuplicate}
	switch {
	case r.ContactRejected:
		out["contact_id"] = nil
		out["contact_status"] = "rejected"
	case r.ContactPending:
		out["contact_id"] = nil
		out["contact_status"] = "pending_approval"
	}
	return json.Marshal(out)
}

// UnmarshalJSON — сохранённый ответ (повтор заявки).
func (r *SiteLeadResult) UnmarshalJSON(b []byte) error {
	var in struct {
		ContactID         *int   `json:"contact_id"`
		LeadID            int    `json:"lead_id"`
		ContactCreated    bool   `json:"contact_created"`
		PossibleDuplicate bool   `json:"possible_duplicate"`
		ContactStatus     string `json:"contact_status"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*r = SiteLeadResult{LeadID: in.LeadID, ContactCreated: in.ContactCreated, PossibleDuplicate: in.PossibleDuplicate,
		ContactPending: in.ContactStatus == "pending_approval", ContactRejected: in.ContactStatus == "rejected"}
	if in.ContactID != nil {
		r.ContactID = *in.ContactID
	}
	return nil
}

// CreateLead находит или создаёт карточку клиента и создаёт лид — одной
// транзакцией. Повтор с тем же ключом возвращает сохранённый ответ (replay),
// тот же ключ с другими данными — ErrSiteIdempotencyConflict.
func (r *SiteIntegrationRepository) CreateLead(ctx context.Context, in SiteLeadInput) (res *SiteLeadResult, replay bool, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var reqID int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO site_lead_requests (idempotency_key, request_hash, kind, visa_type)
		VALUES ($1, $2, $3, NULLIF($4, ''))
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id`, in.IdempotencyKey, in.RequestHash, in.Kind, in.VisaType).Scan(&reqID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		err = nil
		var hash string
		var raw []byte
		if qerr := r.db.QueryRowContext(ctx,
			`SELECT request_hash, response FROM site_lead_requests WHERE idempotency_key = $1`,
			in.IdempotencyKey).Scan(&hash, &raw); qerr != nil {
			return nil, false, fmt.Errorf("site lead replay: %w", qerr)
		}
		if hash != in.RequestHash {
			return nil, false, ErrSiteIdempotencyConflict
		}
		out := &SiteLeadResult{}
		if uerr := json.Unmarshal(raw, out); uerr != nil || out.LeadID == 0 {
			return nil, false, fmt.Errorf("site lead replay: stored response is empty")
		}
		return out, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("site lead request: %w", err)
	}

	if in.Anketa != nil {
		return r.createAnketaLeadTx(ctx, tx, reqID, in)
	}

	// Поиск карточки: ИИН → телефон → почта. Несколько карточек — берём
	// самую свежую и помечаем лид как возможный дубль; карточки не объединяем.
	var ids []int
	foundBy := ""
	if ids, err = clientsByIIN(ctx, tx, in.IIN); err != nil {
		return nil, false, fmt.Errorf("site find client by iin: %w", err)
	}
	if len(ids) > 0 {
		foundBy = "по ИИН"
	} else {
		if ids, err = clientsByPhone(ctx, tx, in.Phone); err != nil {
			return nil, false, fmt.Errorf("site find client by phone: %w", err)
		}
		if len(ids) > 0 {
			foundBy = "по телефону"
		} else {
			if ids, err = clientsByEmail(ctx, tx, in.Email); err != nil {
				return nil, false, fmt.Errorf("site find client by email: %w", err)
			}
			if len(ids) > 0 {
				foundBy = "по почте"
			}
		}
	}

	res = &SiteLeadResult{}
	if len(ids) > 0 {
		res.ContactID = ids[0]
		res.PossibleDuplicate = len(ids) > 1
	} else {
		res.ContactID, err = createSiteClientTx(ctx, tx, in)
		if err != nil {
			return nil, false, err
		}
		res.ContactCreated = true
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO site_contacts (client_id, created_by_site) VALUES ($1, $2)
		ON CONFLICT (client_id) DO NOTHING`, res.ContactID, res.ContactCreated); err != nil {
		return nil, false, fmt.Errorf("site link contact: %w", err)
	}

	desc := strings.TrimSpace(in.Description)
	if res.ContactCreated {
		desc += fmt.Sprintf("\nКарточка клиента: №%d (создана по заявке с сайта)", res.ContactID)
	} else {
		desc += fmt.Sprintf("\nКарточка клиента: №%d (найдена %s)", res.ContactID, foundBy)
	}
	if res.PossibleDuplicate {
		others := make([]string, 0, len(ids))
		for _, id := range ids {
			others = append(others, "№"+strconv.Itoa(id))
		}
		desc += fmt.Sprintf("\nВозможный дубль: подходят %d карточки (%s), лид привязан к самой свежей", len(ids), strings.Join(others, ", "))
	}

	if res.LeadID, err = insertSiteLeadTx(ctx, tx, in, desc); err != nil {
		return nil, false, err
	}

	raw, _ := json.Marshal(res)
	if _, err = tx.ExecContext(ctx, `
		UPDATE site_lead_requests
		SET lead_id = $2, client_id = $3, contact_created = $4, possible_duplicate = $5, response = $6,
		    franchise = $7::jsonb, last_status = site_lead_status_code($2)
		WHERE id = $1`, reqID, res.LeadID, res.ContactID, res.ContactCreated, res.PossibleDuplicate, raw,
		nullJSON(in.Franchise)); err != nil {
		return nil, false, fmt.Errorf("site lead request update: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return res, false, nil
}

// createAnketaLeadTx — заявка с анкетой: лид создаётся сразу, а анкета уходит
// в Ленту; карточку клиента создаёт (или дополняет) одобрение анкеты.
func (r *SiteIntegrationRepository) createAnketaLeadTx(ctx context.Context, tx *sql.Tx, reqID int64, in SiteLeadInput) (res *SiteLeadResult, replay bool, err error) {
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	res = &SiteLeadResult{ContactPending: true}
	desc := strings.TrimSpace(in.Description) + "\n" + siteAnketaPendingNote
	if res.LeadID, err = insertSiteLeadTx(ctx, tx, in, desc); err != nil {
		return nil, false, err
	}
	raw, _ := json.Marshal(res)
	if _, err = tx.ExecContext(ctx, `
		UPDATE site_lead_requests
		SET lead_id = $2, response = $3, last_status = site_lead_status_code($2)
		WHERE id = $1`, reqID, res.LeadID, raw); err != nil {
		return nil, false, fmt.Errorf("site lead request update: %w", err)
	}
	if err = createAnketaRequestTx(ctx, tx, reqID, res.LeadID, in); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return res, false, nil
}

// insertSiteLeadTx — лид по заявке с сайта.
func insertSiteLeadTx(ctx context.Context, tx *sql.Tx, in SiteLeadInput, desc string) (int, error) {
	var funnelArg any
	if in.FunnelID != nil {
		funnelArg = *in.FunnelID
	}
	funnelExpr := `COALESCE($5::int, ` + inboundFunnelIDSQL("") + `)`
	fullName := strings.TrimSpace(in.LastName + " " + in.FirstName)
	var leadID int
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO leads (title, description, phone, source, owner_id, branch_id, department_id, status,
		                   funnel_id, stage_id, brief_full_name, brief_country, brief_visa_type, brief_city, brief_comment)
		VALUES ($1, $2, NULLIF($3, ''), 'website', NULL, $4,
		        (SELECT department_id FROM funnels WHERE id = `+funnelExpr+`),
		        'new', `+funnelExpr+`, `+inboundFirstStageSQL(funnelExpr)+`,
		        NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''))
		RETURNING id`,
		in.Title, desc, normalizePhone(in.Phone), in.BranchID, funnelArg,
		fullName, in.Country, in.VisaTypeTitle, in.City, cutRunes(in.Comment, 4000),
	).Scan(&leadID); err != nil {
		return 0, fmt.Errorf("site create lead: %w", err)
	}
	return leadID, nil
}

// createSiteClientTx — новая карточка физлица. Ответственный у карточки
// обязателен: карточка «паркуется» на первом активном администраторе, как
// это сделано для лидов без ответственного; менеджер забирает её себе при
// работе с лидом.
func createSiteClientTx(ctx context.Context, tx *sql.Tx, in SiteLeadInput) (int, error) {
	var ownerID int
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM users WHERE role_id = 50 AND COALESCE(is_active, TRUE)
		ORDER BY id LIMIT 1`).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrSiteNoOwner
	}
	if err != nil {
		return 0, fmt.Errorf("site client owner: %w", err)
	}
	name := strings.TrimSpace(in.LastName + " " + in.FirstName)
	var id int
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO clients (owner_id, branch_id, client_type, display_name, name, last_name, first_name,
		                     primary_phone, phone, primary_email, email, iin, address, contact_info,
		                     actual_address, created_at, updated_at)
		VALUES ($1, $2, 'individual', $3::text, $3::text, $4, $5, $6::text, $6::text, NULLIF($7::text, ''), NULLIF($7::text, ''), NULLIF($8, ''),
		        '', 'Создан по заявке с сайта kubvisa.kz', NULLIF($9, ''), NOW(), NOW())
		RETURNING id`,
		ownerID, in.BranchID, name, in.LastName, in.FirstName, in.Phone, in.Email, in.IIN, in.City,
	).Scan(&id); err != nil {
		return 0, fmt.Errorf("site create client: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO client_individual_profiles (client_id, last_name, first_name, iin, actual_address, updated_at)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NOW())
		ON CONFLICT (client_id) DO NOTHING`,
		id, in.LastName, in.FirstName, in.IIN, in.City); err != nil {
		return 0, fmt.Errorf("site create client profile: %w", err)
	}
	return id, nil
}

// nullJSON — пустой JSON как NULL.
func nullJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// ContactLeads — заявки клиента с сайта в виде для сайта, свежие первыми.
func (r *SiteIntegrationRepository) ContactLeads(ctx context.Context, clientID int) ([]json.RawMessage, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT site_lead_json(r.lead_id) FROM site_lead_requests r
		WHERE r.client_id = $1 AND r.lead_id IS NOT NULL
		ORDER BY r.created_at DESC, r.id DESC`, clientID)
	if err != nil {
		return nil, fmt.Errorf("site contact leads: %w", err)
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			out = append(out, json.RawMessage(raw))
		}
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- услуги

// Cases — визовые услуги (сделки) клиента в виде для сайта.
func (r *SiteIntegrationRepository) Cases(ctx context.Context, clientID int) ([]json.RawMessage, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT site_case_json(d.id) FROM deals d
		WHERE d.client_id = $1 AND d.deleted_at IS NULL
		ORDER BY d.created_at DESC, d.id DESC`, clientID)
	if err != nil {
		return nil, fmt.Errorf("site cases: %w", err)
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- обращения

type SiteTicketMessage struct {
	ID         int64     `json:"id"`
	Author     string    `json:"author"`
	AuthorName string    `json:"author_name,omitempty"`
	Text       string    `json:"text"`
	CreatedAt  time.Time `json:"created_at"`
}

type SiteTicket struct {
	ID            int                 `json:"ticket_id"`
	SiteTicketID  string              `json:"site_ticket_id"`
	ContactID     int                 `json:"contact_id"`
	ContactName   string              `json:"contact_name,omitempty"`
	Subject       string              `json:"subject"`
	Status        string              `json:"status"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`
	LastMessageAt time.Time           `json:"last_message_at"`
	AwaitingReply bool                `json:"awaiting_reply"`
	LastMessage   string              `json:"last_message,omitempty"`
	Messages      []SiteTicketMessage `json:"messages,omitempty"`
}

const siteTicketSelect = `
	SELECT t.id, t.site_ticket_id, t.client_id, COALESCE(NULLIF(c.display_name, ''), c.name, ''),
	       t.subject, t.status, t.created_at, t.updated_at, t.last_message_at,
	       COALESCE((SELECT m.author = 'client' FROM site_ticket_messages m WHERE m.ticket_id = t.id ORDER BY m.id DESC LIMIT 1), FALSE),
	       COALESCE((SELECT m.text FROM site_ticket_messages m WHERE m.ticket_id = t.id ORDER BY m.id DESC LIMIT 1), '')
	FROM site_tickets t
	JOIN clients c ON c.id = t.client_id `

func scanTicket(sc interface{ Scan(...any) error }) (*SiteTicket, error) {
	t := &SiteTicket{}
	err := sc.Scan(&t.ID, &t.SiteTicketID, &t.ContactID, &t.ContactName, &t.Subject, &t.Status,
		&t.CreatedAt, &t.UpdatedAt, &t.LastMessageAt, &t.AwaitingReply, &t.LastMessage)
	return t, err
}

func (r *SiteIntegrationRepository) ticketMessages(ctx context.Context, ids []int) (map[int][]SiteTicketMessage, error) {
	out := map[int][]SiteTicketMessage{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT m.ticket_id, m.id, m.author,
		       COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email, ''),
		       m.text, m.created_at
		FROM site_ticket_messages m
		LEFT JOIN users u ON u.id = m.user_id
		WHERE m.ticket_id = ANY($1)
		ORDER BY m.ticket_id, m.id`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("site ticket messages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tid int
		var m SiteTicketMessage
		if err := rows.Scan(&tid, &m.ID, &m.Author, &m.AuthorName, &m.Text, &m.CreatedAt); err != nil {
			return nil, err
		}
		if m.Author != "staff" {
			m.AuthorName = ""
		}
		out[tid] = append(out[tid], m)
	}
	return out, rows.Err()
}

// GetTicket — обращение с перепиской.
func (r *SiteIntegrationRepository) GetTicket(ctx context.Context, id int) (*SiteTicket, error) {
	t, err := scanTicket(r.db.QueryRowContext(ctx, siteTicketSelect+`WHERE t.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSiteNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("site ticket: %w", err)
	}
	msgs, err := r.ticketMessages(ctx, []int{id})
	if err != nil {
		return nil, err
	}
	t.Messages = msgs[id]
	return t, nil
}

// ListClientTickets — обращения клиента с перепиской, новые сверху.
func (r *SiteIntegrationRepository) ListClientTickets(ctx context.Context, clientID int) ([]*SiteTicket, error) {
	rows, err := r.db.QueryContext(ctx, siteTicketSelect+`WHERE t.client_id = $1 ORDER BY t.last_message_at DESC, t.id DESC`, clientID)
	if err != nil {
		return nil, fmt.Errorf("site client tickets: %w", err)
	}
	defer rows.Close()
	out := []*SiteTicket{}
	var ids []int
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
		ids = append(ids, t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	msgs, err := r.ticketMessages(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, t := range out {
		t.Messages = msgs[t.ID]
		if t.Messages == nil {
			t.Messages = []SiteTicketMessage{}
		}
	}
	return out, nil
}

// CreateTicket — новое обращение с первым сообщением клиента. Повтор с тем же
// site_ticket_id возвращает уже созданное обращение (created=false).
func (r *SiteIntegrationRepository) CreateTicket(ctx context.Context, clientID int, siteTicketID, subject, text string) (t *SiteTicket, created bool, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var id int
	err = tx.QueryRowContext(ctx, `
		INSERT INTO site_tickets (client_id, site_ticket_id, subject)
		VALUES ($1, $2, $3)
		ON CONFLICT (site_ticket_id) DO NOTHING
		RETURNING id`, clientID, siteTicketID, subject).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		var existingClient int
		var existingSubject string
		if qerr := r.db.QueryRowContext(ctx, `SELECT id, client_id, subject FROM site_tickets WHERE site_ticket_id = $1`,
			siteTicketID).Scan(&id, &existingClient, &existingSubject); qerr != nil {
			return nil, false, fmt.Errorf("site ticket replay: %w", qerr)
		}
		if existingClient != clientID || existingSubject != subject {
			return nil, false, ErrSiteIdempotencyConflict
		}
		t, err = r.GetTicket(ctx, id)
		return t, false, err
	}
	if err != nil {
		return nil, false, fmt.Errorf("site create ticket: %w", err)
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO site_ticket_messages (ticket_id, author, text) VALUES ($1, 'client', $2)`, id, text); err != nil {
		return nil, false, fmt.Errorf("site ticket first message: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	t, err = r.GetTicket(ctx, id)
	return t, true, err
}

// AddClientMessage — дополнение клиента. Отвеченное или закрытое обращение
// снова становится новым — его увидят как ждущее ответа.
func (r *SiteIntegrationRepository) AddClientMessage(ctx context.Context, ticketID int, text, idemKey string) (*SiteTicketMessage, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status string
	var clientID int
	var siteTicketID string
	if err := tx.QueryRowContext(ctx, `SELECT status, client_id, site_ticket_id FROM site_tickets WHERE id = $1 FOR UPDATE`, ticketID).
		Scan(&status, &clientID, &siteTicketID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSiteNotFound
		}
		return nil, err
	}
	m := &SiteTicketMessage{Author: "client", Text: text}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO site_ticket_messages (ticket_id, author, text, idempotency_key)
		VALUES ($1, 'client', $2, NULLIF($3, ''))
		ON CONFLICT (ticket_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING id, created_at`, ticketID, text, idemKey).Scan(&m.ID, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		var existingText string
		if qerr := r.db.QueryRowContext(ctx, `
			SELECT id, text, created_at FROM site_ticket_messages WHERE ticket_id = $1 AND idempotency_key = $2`,
			ticketID, idemKey).Scan(&m.ID, &existingText, &m.CreatedAt); qerr != nil {
			return nil, qerr
		}
		if existingText != text {
			return nil, ErrSiteIdempotencyConflict
		}
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("site client message: %w", err)
	}
	newStatus := status
	if status == SiteTicketAnswered || status == SiteTicketClosed {
		newStatus = SiteTicketNew
	}
	// Клиент написал снова — убранное обращение возвращается в раздел.
	if _, err := tx.ExecContext(ctx, `
		UPDATE site_tickets SET status = $2, updated_at = NOW(), last_message_at = NOW(),
		       hidden_at = NULL, hidden_by = NULL
		WHERE id = $1`,
		ticketID, newStatus); err != nil {
		return nil, err
	}
	if newStatus != status {
		if err := insertSiteEventTx(ctx, tx, "ticket.status_changed", clientID, map[string]any{
			"contact_id": clientID, "ticket_id": ticketID, "site_ticket_id": siteTicketID, "status": newStatus,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return m, nil
}

// AddStaffReply — ответ сотрудника. Статус после ответа — status (по
// умолчанию «answered»). Сайту уходит событие ticket.replied с новым статусом.
func (r *SiteIntegrationRepository) AddStaffReply(ctx context.Context, ticketID, userID int, text, status string) (*SiteTicketMessage, error) {
	if status == "" {
		status = SiteTicketAnswered
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var clientID int
	var siteTicketID string
	if err := tx.QueryRowContext(ctx, `SELECT client_id, site_ticket_id FROM site_tickets WHERE id = $1 FOR UPDATE`, ticketID).
		Scan(&clientID, &siteTicketID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSiteNotFound
		}
		return nil, err
	}
	m := &SiteTicketMessage{Author: "staff", Text: text}
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO site_ticket_messages (ticket_id, author, user_id, text)
		VALUES ($1, 'staff', NULLIF($2, 0), $3) RETURNING id, created_at`, ticketID, userID, text).Scan(&m.ID, &m.CreatedAt); err != nil {
		return nil, fmt.Errorf("site staff reply: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE site_tickets SET status = $2, updated_at = NOW(), last_message_at = NOW() WHERE id = $1`,
		ticketID, status); err != nil {
		return nil, err
	}
	if err := insertSiteEventTx(ctx, tx, "ticket.replied", clientID, map[string]any{
		"contact_id": clientID, "ticket_id": ticketID, "site_ticket_id": siteTicketID, "status": status,
		"message": map[string]any{"id": m.ID, "author": "staff", "text": text, "created_at": m.CreatedAt},
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return m, nil
}

// SetTicketStatus меняет статус; сайту — событие ticket.status_changed.
func (r *SiteIntegrationRepository) SetTicketStatus(ctx context.Context, ticketID int, status string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old, siteTicketID string
	var clientID int
	if err := tx.QueryRowContext(ctx, `SELECT status, client_id, site_ticket_id FROM site_tickets WHERE id = $1 FOR UPDATE`, ticketID).
		Scan(&old, &clientID, &siteTicketID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSiteNotFound
		}
		return err
	}
	if old == status {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_tickets SET status = $2, updated_at = NOW() WHERE id = $1`, ticketID, status); err != nil {
		return err
	}
	if err := insertSiteEventTx(ctx, tx, "ticket.status_changed", clientID, map[string]any{
		"contact_id": clientID, "ticket_id": ticketID, "site_ticket_id": siteTicketID, "status": status,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// SiteTicketFilter — список обращений для сотрудников.
type SiteTicketFilter struct {
	Status string // new, in_progress, answered, closed, open (всё, кроме закрытых)
	// Ограничение видимости для рядовых сотрудников: карточки своего филиала
	// или свои. Nil — видно всё (админ, руководство, ОКК).
	BranchID *int
	OwnerID  int
	Limited  bool
}

func (f SiteTicketFilter) where(args []any) (string, []any) {
	// Убранные из раздела обращения не показываем (22.12.2026).
	conds := []string{"c.deleted_at IS NULL", "t.hidden_at IS NULL"}
	switch f.Status {
	case "":
	case "open":
		conds = append(conds, "t.status <> 'closed'")
	default:
		args = append(args, f.Status)
		conds = append(conds, fmt.Sprintf("t.status = $%d", len(args)))
	}
	if f.Limited {
		args = append(args, f.OwnerID)
		cond := fmt.Sprintf("(c.owner_id = $%d", len(args))
		if f.BranchID != nil {
			args = append(args, *f.BranchID)
			cond += fmt.Sprintf(" OR c.branch_id = $%d", len(args))
		}
		conds = append(conds, cond+")")
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func (r *SiteIntegrationRepository) ListTicketsForStaff(ctx context.Context, f SiteTicketFilter, limit, offset int) ([]*SiteTicket, int, error) {
	where, args := f.where(nil)
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM site_tickets t JOIN clients c ON c.id = t.client_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("site tickets count: %w", err)
	}
	args = append(args, limit, offset)
	rows, err := r.db.QueryContext(ctx, siteTicketSelect+where+
		fmt.Sprintf(` ORDER BY (t.status = 'new') DESC, t.last_message_at DESC, t.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("site tickets list: %w", err)
	}
	defer rows.Close()
	out := []*SiteTicket{}
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// CountNewTickets — обращения, ждущие ответа (статус «new»).
func (r *SiteIntegrationRepository) CountNewTickets(ctx context.Context, f SiteTicketFilter) (int, error) {
	f.Status = SiteTicketNew
	where, args := f.where(nil)
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM site_tickets t JOIN clients c ON c.id = t.client_id`+where, args...).Scan(&n)
	return n, err
}

// UserBranch — филиал сотрудника.
func (r *SiteIntegrationRepository) UserBranch(ctx context.Context, userID int) (*int, error) {
	var b sql.NullInt64
	if err := r.db.QueryRowContext(ctx, `SELECT branch_id FROM users WHERE id = $1`, userID).Scan(&b); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if !b.Valid {
		return nil, nil
	}
	v := int(b.Int64)
	return &v, nil
}

// TicketNotifyChats — Telegram ответственного по карточке (если привязан).
func (r *SiteIntegrationRepository) TicketNotifyChats(ctx context.Context, clientID int) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT u.telegram_chat_id FROM clients c JOIN users u ON u.id = c.owner_id
		WHERE c.id = $1 AND u.telegram_chat_id IS NOT NULL AND COALESCE(u.is_active, TRUE)`, clientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- события

type SiteEvent struct {
	ID          int64
	Type        string
	ContactID   int
	Payload     json.RawMessage
	OccurredAt  time.Time
	DeliveredAt *time.Time
	Attempts    int
	NextAttempt *time.Time
	LastError   string
}

// EventID — номер события для сайта: evt_<id>.
func (e SiteEvent) EventID() string { return "evt_" + strconv.FormatInt(e.ID, 10) }

// Body — тело события: поля события + event_id, type, occurred_at.
func (e SiteEvent) Body() ([]byte, error) {
	m := map[string]any{}
	if len(e.Payload) > 0 {
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			return nil, err
		}
	}
	m["event_id"] = e.EventID()
	m["type"] = e.Type
	m["occurred_at"] = e.OccurredAt
	return json.Marshal(m)
}

func insertSiteEventTx(ctx context.Context, tx *sql.Tx, typ string, contactID int, payload map[string]any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO site_events (type, contact_id, payload) VALUES ($1, $2, $3)`, typ, contactID, raw); err != nil {
		return fmt.Errorf("site event: %w", err)
	}
	return nil
}

const siteEventCols = `id, type, COALESCE(contact_id, 0), payload, occurred_at, delivered_at, attempts, next_attempt_at, COALESCE(last_error, '')`

func scanEvents(rows *sql.Rows, err error) ([]SiteEvent, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SiteEvent{}
	for rows.Next() {
		var e SiteEvent
		var raw []byte
		var delivered, next sql.NullTime
		if err := rows.Scan(&e.ID, &e.Type, &e.ContactID, &raw, &e.OccurredAt, &delivered, &e.Attempts, &next, &e.LastError); err != nil {
			return nil, err
		}
		e.Payload = raw
		if delivered.Valid {
			t := delivered.Time
			e.DeliveredAt = &t
		}
		if next.Valid {
			t := next.Time
			e.NextAttempt = &t
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EventsAfter — события после afterID по порядку (для опроса сайтом).
func (r *SiteIntegrationRepository) EventsAfter(ctx context.Context, afterID int64, limit int) ([]SiteEvent, error) {
	return scanEvents(r.db.QueryContext(ctx,
		`SELECT `+siteEventCols+` FROM site_events WHERE id > $1 ORDER BY id LIMIT $2`, afterID, limit))
}

// RecentEvents — журнал для настроек интеграции.
func (r *SiteIntegrationRepository) RecentEvents(ctx context.Context, limit int) ([]SiteEvent, error) {
	return scanEvents(r.db.QueryContext(ctx,
		`SELECT `+siteEventCols+` FROM site_events ORDER BY id DESC LIMIT $1`, limit))
}

// DueDeliveries — события, которые пора отправить вебхуком. Старше maxAge не
// отправляются (сайт заберёт их запросом событий).
func (r *SiteIntegrationRepository) DueDeliveries(ctx context.Context, maxAge time.Duration, limit int) ([]SiteEvent, error) {
	return scanEvents(r.db.QueryContext(ctx, `
		SELECT `+siteEventCols+` FROM site_events
		WHERE delivered_at IS NULL AND next_attempt_at IS NOT NULL AND next_attempt_at <= NOW()
		  AND occurred_at > NOW() - make_interval(secs => $1)
		ORDER BY id LIMIT $2`, maxAge.Seconds(), limit))
}

func (r *SiteIntegrationRepository) MarkDelivered(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE site_events SET delivered_at = NOW(), attempts = attempts + 1, last_error = NULL WHERE id = $1`, id)
	return err
}

// MarkFailed — неудачная попытка; next == nil — попытки исчерпаны.
func (r *SiteIntegrationRepository) MarkFailed(ctx context.Context, id int64, next *time.Time, errText string) error {
	if len(errText) > 500 {
		errText = errText[:500]
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE site_events SET attempts = attempts + 1, next_attempt_at = $2, last_error = $3 WHERE id = $1`,
		id, next, errText)
	return err
}

// SiteLeadRequestRow — заявка с сайта в разделе «Обращения с сайта» (замечания
// 13.12.2026: заявки приходят сюда, а не в раздел «Клиенты»).
type SiteLeadRequestRow struct {
	ID            int64     `json:"id"`
	CreatedAt     time.Time `json:"created_at"`
	Kind          string    `json:"kind"`
	LeadID        *int      `json:"lead_id,omitempty"`
	LeadTitle     string    `json:"lead_title"`
	FullName      string    `json:"full_name"`
	Phone         string    `json:"phone"`
	Country       string    `json:"country"`
	City          string    `json:"city"`
	BranchName    string    `json:"branch_name"`
	OwnerName     string    `json:"owner_name"`
	StatusCode    string    `json:"status_code"`
	StatusName    string    `json:"status_name"`
	HasDeal       bool      `json:"has_deal"`
	ClientID      *int      `json:"client_id,omitempty"`
	PossibleDuple bool      `json:"possible_duplicate"`
}

// HideLeadRequests — убрать заявки с сайта из раздела «Обращения с сайта».
func (r *SiteIntegrationRepository) HideLeadRequests(ctx context.Context, ids []int64, userID int) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE site_lead_requests SET hidden_at = NOW(), hidden_by = $2
		WHERE id = ANY($1) AND hidden_at IS NULL`, pq.Array(ids), userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// HideTickets — убрать вопросы из кабинета из раздела «Обращения с сайта».
func (r *SiteIntegrationRepository) HideTickets(ctx context.Context, ids []int64, userID int) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE site_tickets SET hidden_at = NOW(), hidden_by = $2
		WHERE id = ANY($1) AND hidden_at IS NULL`, pq.Array(ids), userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListLeadRequestsForStaff — заявки с сайта, свежие первыми. Рядовым
// сотрудникам — заявки своего филиала или свои лиды.
func (r *SiteIntegrationRepository) ListLeadRequestsForStaff(ctx context.Context, f SiteTicketFilter, query string, limit, offset int) ([]SiteLeadRequestRow, int, error) {
	// Убранные из раздела заявки и заявки, чей лид удалён в корзину, не показываем (22.12.2026).
	conds := []string{"r.lead_id IS NOT NULL", "r.hidden_at IS NULL", "l.deleted_at IS NULL"}
	args := []any{}
	if f.Limited {
		args = append(args, f.OwnerID)
		cond := fmt.Sprintf("(l.owner_id = $%d", len(args))
		if f.BranchID != nil {
			args = append(args, *f.BranchID)
			cond += fmt.Sprintf(" OR l.branch_id = $%d", len(args))
		}
		conds = append(conds, cond+")")
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "%"+strings.ToLower(q)+"%")
		n := len(args)
		cond := fmt.Sprintf("(LOWER(COALESCE(l.brief_full_name, '')) LIKE $%d OR LOWER(COALESCE(l.title, '')) LIKE $%d", n, n)
		if digits := normalizePhone(q); len(digits) >= 4 {
			args = append(args, "%"+digits+"%")
			cond += fmt.Sprintf(" OR regexp_replace(COALESCE(l.phone, ''), '\\D', '', 'g') LIKE $%d", len(args))
		}
		conds = append(conds, cond+")")
	}
	where := " WHERE " + strings.Join(conds, " AND ")
	from := `
		FROM site_lead_requests r
		JOIN leads l ON l.id = r.lead_id
		LEFT JOIN branches b ON b.id = l.branch_id
		LEFT JOIN users u ON u.id = l.owner_id
		LEFT JOIN site_public_codes pc ON pc.code = r.last_status AND pc.scope = 'lead'`
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*)`+from+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count site lead requests: %w", err)
	}
	args = append(args, limit, offset)
	rows, err := r.db.QueryContext(ctx, `
		SELECT r.id, r.created_at, COALESCE(r.kind, ''), r.lead_id, COALESCE(l.title, ''),
		       COALESCE(l.brief_full_name, ''), COALESCE(l.phone, ''), COALESCE(l.brief_country, ''), COALESCE(l.brief_city, ''),
		       COALESCE(b.name, ''), COALESCE(NULLIF(TRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email, ''),
		       COALESCE(r.last_status, ''), COALESCE(pc.name, ''),
		       EXISTS (SELECT 1 FROM deals d WHERE d.lead_id = l.id AND d.deleted_at IS NULL),
		       r.client_id, r.possible_duplicate`+from+where+
		fmt.Sprintf(" ORDER BY r.created_at DESC, r.id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list site lead requests: %w", err)
	}
	defer rows.Close()
	out := []SiteLeadRequestRow{}
	for rows.Next() {
		var x SiteLeadRequestRow
		var leadID, clientID sql.NullInt64
		if err := rows.Scan(&x.ID, &x.CreatedAt, &x.Kind, &leadID, &x.LeadTitle, &x.FullName, &x.Phone, &x.Country, &x.City,
			&x.BranchName, &x.OwnerName, &x.StatusCode, &x.StatusName, &x.HasDeal, &clientID, &x.PossibleDuple); err != nil {
			return nil, 0, err
		}
		if leadID.Valid {
			v := int(leadID.Int64)
			x.LeadID = &v
		}
		if clientID.Valid {
			v := int(clientID.Int64)
			x.ClientID = &v
		}
		out = append(out, x)
	}
	return out, total, rows.Err()
}

// cutRunes — строка не длиннее n символов.
func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// StaffName — ФИО сотрудника для подписи (кто создал ссылку на анкету).
func (r *SiteIntegrationRepository) StaffName(ctx context.Context, userID int) string {
	var name string
	_ = r.db.QueryRowContext(ctx, `
		SELECT COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', last_name, first_name)), ''), NULLIF(company_name, ''), email, '')
		FROM users WHERE id = $1`, userID).Scan(&name)
	return name
}

// StaffBranch — филиал сотрудника (nil — без филиала).
func (r *SiteIntegrationRepository) StaffBranch(ctx context.Context, userID int) *int {
	var b sql.NullInt64
	if err := r.db.QueryRowContext(ctx, `SELECT branch_id FROM users WHERE id = $1`, userID).Scan(&b); err != nil || !b.Valid {
		return nil
	}
	v := int(b.Int64)
	return &v
}
