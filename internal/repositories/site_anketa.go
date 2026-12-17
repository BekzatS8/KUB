package repositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Анкета клиента с сайта kubvisa.kz (15.12.2026). Лид с анкетой создаётся
// сразу, карточка клиента — только после одобрения заявки в Ленте.

// SiteAnketa — поля анкеты, приведённые к полям карточки клиента. Даты —
// ГГГГ-ММ-ДД, пустая строка — поле не заполнено.
type SiteAnketa struct {
	MiddleName      string `json:"middle_name,omitempty"`
	PrevLastName    string `json:"prev_last_name,omitempty"`
	IIN             string `json:"iin,omitempty"`
	BirthDate       string `json:"birth_date,omitempty"`
	BirthPlace      string `json:"birth_place,omitempty"`
	Sex             string `json:"sex,omitempty"` // male | female
	Citizenship     string `json:"citizenship,omitempty"`
	IDNumber        string `json:"id_number,omitempty"`
	IDIssued        string `json:"id_issued,omitempty"`
	IDExpires       string `json:"id_expires,omitempty"`
	PassportNumber  string `json:"passport_number,omitempty"`
	PassportIssued  string `json:"passport_issued,omitempty"`
	PassportExpires string `json:"passport_expires,omitempty"`
	DLCategory      string `json:"dl_category,omitempty"`
	DLNumber        string `json:"dl_number,omitempty"`
	DLIssued        string `json:"dl_issued,omitempty"`
	DLExpires       string `json:"dl_expires,omitempty"`
	Marital         string `json:"marital,omitempty"` // код карточки: married, not_married, …
	SpouseName      string `json:"spouse_name,omitempty"`
	SpouseContacts  string `json:"spouse_contacts,omitempty"`
	Children        string `json:"children,omitempty"`
	HasChildren     *bool  `json:"has_children,omitempty"`
	RegAddress      string `json:"reg_address,omitempty"`
	LiveAddress     string `json:"live_address,omitempty"`
	Instagram       string `json:"instagram,omitempty"`
	EducationLevel  string `json:"education_level,omitempty"` // код карточки: higher, secondary, …
	Education       string `json:"education,omitempty"`
	School          string `json:"school,omitempty"`
	Profession      string `json:"profession,omitempty"`
	JobPlace        string `json:"job_place,omitempty"`
	JobPosition     string `json:"job_position,omitempty"`
	Trips           string `json:"trips,omitempty"`
	Visas           string `json:"visas,omitempty"`
	Refusals        string `json:"refusals,omitempty"`
	RelativesAbroad string `json:"relatives_abroad,omitempty"`
	Health          string `json:"health,omitempty"`
	Height          int    `json:"height,omitempty"`
	Weight          int    `json:"weight,omitempty"`
	// Extra — то, чему нет отдельного поля в карточке (стаж вождения, адрес и
	// контакты работы, …): строки «Название: значение» в «Доп. информацию».
	Extra []string `json:"extra,omitempty"`
}

// SiteAnketaField — строка анкеты для показа в Ленте.
type SiteAnketaField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// siteAnketaRecord — анкета вместе с данными заявки; хранится в
// site_lead_requests.anketa до одобрения.
type siteAnketaRecord struct {
	LastName  string     `json:"last_name"`
	FirstName string     `json:"first_name"`
	Phone     string     `json:"phone"`
	Email     string     `json:"email,omitempty"`
	City      string     `json:"city,omitempty"`
	BranchID  int        `json:"branch_id"`
	Profile   SiteAnketa `json:"profile"`
}

var (
	ErrSiteAnketaNotFound = errors.New("site anketa not found")
	ErrSiteAnketaResolved = errors.New("invalid status: site anketa already resolved")
)

// createAnketaRequestTx сохраняет анкету у заявки и ставит заявку в Ленту.
// Заявку в Ленте «подаёт» первый активный администратор (у feed_events автор
// обязателен), в имени автора — сайт.
func createAnketaRequestTx(ctx context.Context, tx *sql.Tx, reqID int64, leadID int, in SiteLeadInput) error {
	rec := siteAnketaRecord{LastName: in.LastName, FirstName: in.FirstName, Phone: in.Phone, Email: in.Email,
		City: in.City, BranchID: in.BranchID, Profile: *in.Anketa}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	var ownerID int
	if err := tx.QueryRowContext(ctx, `
		SELECT id FROM users WHERE role_id = 50 AND COALESCE(is_active, TRUE)
		ORDER BY id LIMIT 1`).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSiteNoOwner
		}
		return fmt.Errorf("site anketa requester: %w", err)
	}
	name := strings.TrimSpace(strings.Join([]string{in.LastName, in.FirstName, in.Anketa.MiddleName}, " "))
	payload, _ := json.Marshal(map[string]any{
		"site_request_id": reqID,
		"lead_id":         leadID,
		"last_name":       in.LastName,
		"first_name":      in.FirstName,
		"middle_name":     in.Anketa.MiddleName,
		"name":            name,
		"phone":           in.Phone,
		"email":           in.Email,
		"iin":             in.Anketa.IIN,
		"fields":          in.AnketaFields,
	})
	var eventID int
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO feed_events (event_type, status, requester_id, requester_name, payload, resource_id)
		VALUES ('pending_site_client', 'pending', $1, 'Сайт kubvisa.kz — анкета', $2, $3)
		RETURNING id`, ownerID, payload, leadID).Scan(&eventID); err != nil {
		return fmt.Errorf("site anketa feed event: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE site_lead_requests SET anketa = $2, anketa_status = 'pending', feed_event_id = $3 WHERE id = $1`,
		reqID, raw, eventID); err != nil {
		return fmt.Errorf("site anketa save: %w", err)
	}
	return nil
}

func nullStr(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nullPosInt(n int) any {
	if n <= 0 {
		return nil
	}
	return n
}

func nullJSONText(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// siteAnketaPendingNote — пометка в описании лида до проверки анкеты.
const siteAnketaPendingNote = "Карточка клиента: появится после проверки анкеты в Ленте"

// ApproveSiteAnketa — одобрение анкеты в Ленте: карточка клиента находится
// (ИИН → телефон → почта) и дополняется анкетой или создаётся заново; лид и
// заявка сайта привязываются к карточке, сайту уходит событие anketa.approved.
func (r *SiteIntegrationRepository) ApproveSiteAnketa(ctx context.Context, reqID int64) (clientID int, created bool, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var raw []byte
	var status sql.NullString
	var leadID sql.NullInt64
	if err = tx.QueryRowContext(ctx, `
		SELECT anketa, anketa_status, lead_id FROM site_lead_requests WHERE id = $1 FOR UPDATE`, reqID).
		Scan(&raw, &status, &leadID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, ErrSiteAnketaNotFound
		}
		return 0, false, err
	}
	if status.String != "pending" || len(raw) == 0 {
		return 0, false, ErrSiteAnketaResolved
	}
	var rec siteAnketaRecord
	if err = json.Unmarshal(raw, &rec); err != nil {
		return 0, false, fmt.Errorf("site anketa decode: %w", err)
	}
	a := rec.Profile

	var ids []int
	foundBy := ""
	if ids, err = clientsByIIN(ctx, tx, a.IIN); err != nil {
		return 0, false, err
	}
	if len(ids) > 0 {
		foundBy = "по ИИН"
	} else if ids, err = clientsByPhone(ctx, tx, rec.Phone); err != nil {
		return 0, false, err
	} else if len(ids) > 0 {
		foundBy = "по телефону"
	} else if ids, err = clientsByEmail(ctx, tx, rec.Email); err != nil {
		return 0, false, err
	} else if len(ids) > 0 {
		foundBy = "по почте"
	}
	duplicate := len(ids) > 1
	if len(ids) > 0 {
		clientID = ids[0]
	} else {
		clientID, err = createSiteClientTx(ctx, tx, SiteLeadInput{LastName: rec.LastName, FirstName: rec.FirstName,
			Phone: rec.Phone, Email: rec.Email, City: rec.City, IIN: a.IIN, BranchID: rec.BranchID})
		if err != nil {
			return 0, false, err
		}
		created = true
	}
	if err = applySiteAnketaTx(ctx, tx, clientID, rec); err != nil {
		return 0, false, err
	}

	if _, err = tx.ExecContext(ctx, `
		INSERT INTO site_contacts (client_id, created_by_site) VALUES ($1, $2)
		ON CONFLICT (client_id) DO NOTHING`, clientID, created); err != nil {
		return 0, false, fmt.Errorf("site link contact: %w", err)
	}
	resp, _ := json.Marshal(map[string]any{"contact_id": clientID, "lead_id": leadID.Int64,
		"contact_created": created, "possible_duplicate": duplicate})
	if _, err = tx.ExecContext(ctx, `
		UPDATE site_lead_requests
		SET client_id = $2, contact_created = $3, possible_duplicate = $4, response = $5, anketa_status = 'approved'
		WHERE id = $1`, reqID, clientID, created, duplicate, resp); err != nil {
		return 0, false, fmt.Errorf("site anketa request update: %w", err)
	}
	if leadID.Valid {
		note := fmt.Sprintf("\nКарточка клиента: №%d (создана по анкете с сайта)", clientID)
		if !created {
			note = fmt.Sprintf("\nКарточка клиента: №%d (найдена %s, дополнена анкетой)", clientID, foundBy)
		}
		// Строку «появится после проверки» заменяем итогом проверки.
		if _, err = tx.ExecContext(ctx, `
			UPDATE leads SET description = REPLACE(COALESCE(description, ''), $3, '') || $2 WHERE id = $1`,
			leadID.Int64, note, "\n"+siteAnketaPendingNote); err != nil {
			return 0, false, fmt.Errorf("site anketa lead note: %w", err)
		}
	}
	// В записи Ленты — номер карточки: ссылка из Ленты ведёт на клиента.
	if _, err = tx.ExecContext(ctx, `
		UPDATE feed_events
		SET payload = payload || jsonb_build_object('client_id', $2::int, 'client_created', $3::bool)
		WHERE id = (SELECT feed_event_id FROM site_lead_requests WHERE id = $1)`, reqID, clientID, created); err != nil {
		return 0, false, fmt.Errorf("site anketa feed payload: %w", err)
	}
	if err = insertSiteEventTx(ctx, tx, "anketa.approved", clientID, map[string]any{
		"contact_id": clientID, "lead_id": leadID.Int64, "contact_created": created}); err != nil {
		return 0, false, err
	}
	if err = tx.Commit(); err != nil {
		return 0, false, err
	}
	return clientID, created, nil
}

// RejectSiteAnketa — анкету отклонили в Ленте: карточка не создаётся, лид
// остаётся; сайту уходит событие anketa.rejected (без карточки).
func (r *SiteIntegrationRepository) RejectSiteAnketa(ctx context.Context, reqID int64, reason string) error {
	var leadID sql.NullInt64
	err := r.db.QueryRowContext(ctx, `
		UPDATE site_lead_requests SET anketa_status = 'rejected',
		       response = response || '{"contact_status": "rejected"}'::jsonb
		WHERE id = $1 AND anketa_status = 'pending'
		RETURNING lead_id`, reqID).Scan(&leadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = r.db.ExecContext(ctx, `
		UPDATE feed_events SET payload = payload || '{"anketa_rejected": true}'::jsonb
		WHERE id = (SELECT feed_event_id FROM site_lead_requests WHERE id = $1)`, reqID); err != nil {
		return fmt.Errorf("site anketa feed payload: %w", err)
	}
	if leadID.Valid {
		note := "Карточка клиента: не заведена — анкета отклонена в Ленте"
		if strings.TrimSpace(reason) != "" {
			note += " (" + strings.TrimSpace(reason) + ")"
		}
		if _, err = r.db.ExecContext(ctx, `UPDATE leads SET description = REPLACE(COALESCE(description, ''), $2, $3) WHERE id = $1`,
			leadID.Int64, siteAnketaPendingNote, note); err != nil {
			return fmt.Errorf("site anketa lead note: %w", err)
		}
	}
	raw, _ := json.Marshal(map[string]any{"lead_id": leadID.Int64, "reason": reason})
	_, err = r.db.ExecContext(ctx, `INSERT INTO site_events (type, contact_id, payload) VALUES ('anketa.rejected', NULL, $1)`, raw)
	return err
}

// applySiteAnketaTx записывает анкету в карточку: заполненные поля анкеты
// заменяют прежние значения, пустые — не трогают карточку.
func applySiteAnketaTx(ctx context.Context, tx *sql.Tx, clientID int, rec siteAnketaRecord) error {
	a := rec.Profile
	extra := strings.Join(a.Extra, "\n")
	if extra != "" {
		extra = "Из анкеты с сайта:\n" + extra
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE clients SET
			middle_name = COALESCE($2, middle_name),
			iin = COALESCE($3, iin),
			primary_email = COALESCE(primary_email, $4), email = COALESCE(email, $4),
			instagram_username = COALESCE($5, instagram_username),
			registration_address = COALESCE($6, registration_address),
			actual_address = COALESCE($7, actual_address),
			display_name = CASE WHEN $2::text IS NOT NULL AND COALESCE(middle_name, '') = ''
			                    THEN BTRIM(COALESCE(last_name, '') || ' ' || COALESCE(first_name, '') || ' ' || $2::text)
			                    ELSE display_name END,
			updated_at = NOW()
		WHERE id = $1`,
		clientID, nullStr(a.MiddleName), nullStr(a.IIN), nullStr(rec.Email), nullStr(a.Instagram),
		nullStr(a.RegAddress), nullStr(a.LiveAddress)); err != nil {
		return fmt.Errorf("site anketa client: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO client_individual_profiles (client_id, last_name, first_name, updated_at)
		SELECT id, COALESCE(last_name, ''), COALESCE(first_name, ''), NOW() FROM clients WHERE id = $1
		ON CONFLICT (client_id) DO NOTHING`, clientID); err != nil {
		return fmt.Errorf("site anketa profile row: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE client_individual_profiles SET
			middle_name = COALESCE($2, middle_name),
			previous_last_name = COALESCE($3, previous_last_name),
			iin = COALESCE($4, iin),
			birth_date = COALESCE($5::date, birth_date),
			birth_place = COALESCE($6, birth_place),
			sex = COALESCE($7, sex),
			citizenship = COALESCE($8, citizenship),
			id_number = COALESCE($9, id_number),
			id_issue_date = COALESCE($10::date, id_issue_date),
			id_expire_date = COALESCE($11::date, id_expire_date),
			passport_number = COALESCE($12, passport_number),
			passport_issue_date = COALESCE($13::date, passport_issue_date),
			passport_expire_date = COALESCE($14::date, passport_expire_date),
			driver_license_categories = COALESCE($15::jsonb, driver_license_categories),
			driver_license_number = COALESCE($16, driver_license_number),
			driver_license_issue_date = COALESCE($17::date, driver_license_issue_date),
			driver_license_expire_date = COALESCE($18::date, driver_license_expire_date),
			marital_status = COALESCE($19, marital_status),
			spouse_name = COALESCE($20, spouse_name),
			spouse_contacts = COALESCE($21, spouse_contacts),
			children_list = COALESCE($22::jsonb, children_list),
			has_children = COALESCE($23, has_children),
			registration_address = COALESCE($24, registration_address),
			actual_address = COALESCE($25, actual_address),
			education_level = COALESCE($26, education_level),
			education = COALESCE($27, education),
			education_institution_name = COALESCE($28, education_institution_name),
			specialty = COALESCE($29, specialty),
			job = COALESCE($30, job),
			position = COALESCE($31, position),
			trips_last5_years = COALESCE($32, trips_last5_years),
			visas_received = COALESCE($33, visas_received),
			visa_refusals = COALESCE($34, visa_refusals),
			relatives_in_destination = COALESCE($35, relatives_in_destination),
			diseases_last3_years = COALESCE($36, diseases_last3_years),
			height = COALESCE($37, height),
			weight = COALESCE($38, weight),
			additional_info = CASE WHEN $39::text IS NULL THEN additional_info
			                       WHEN COALESCE(additional_info, '') = '' THEN $39::text
			                       ELSE additional_info || E'\n\n' || $39::text END,
			updated_at = NOW()
		WHERE client_id = $1`,
		clientID, nullStr(a.MiddleName), nullStr(a.PrevLastName), nullStr(a.IIN),
		nullStr(a.BirthDate), nullStr(a.BirthPlace), nullStr(a.Sex), nullStr(a.Citizenship),
		nullStr(a.IDNumber), nullStr(a.IDIssued), nullStr(a.IDExpires),
		nullStr(a.PassportNumber), nullStr(a.PassportIssued), nullStr(a.PassportExpires),
		nullJSONText(a.DLCategory), nullStr(a.DLNumber), nullStr(a.DLIssued), nullStr(a.DLExpires),
		nullStr(a.Marital), nullStr(a.SpouseName), nullStr(a.SpouseContacts),
		nullJSONText(a.Children), a.HasChildren,
		nullStr(a.RegAddress), nullStr(a.LiveAddress),
		nullStr(a.EducationLevel), nullStr(a.Education), nullStr(a.School), nullStr(a.Profession),
		nullStr(a.JobPlace), nullStr(a.JobPosition),
		nullStr(a.Trips), nullStr(a.Visas), nullStr(a.Refusals), nullStr(a.RelativesAbroad), nullStr(a.Health),
		nullPosInt(a.Height), nullPosInt(a.Weight), nullStr(extra)); err != nil {
		return fmt.Errorf("site anketa profile: %w", err)
	}
	return nil
}
