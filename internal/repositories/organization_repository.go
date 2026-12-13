package repositories

import (
	"database/sql"
	"encoding/json"
	"strings"

	"turcompany/internal/models"
)

type OrganizationRepository interface {
	Get() (*models.Organization, error)
	Update(req *models.UpdateOrganizationRequest) (*models.Organization, error)
	SetLogoKey(key string) error
}

type organizationRepository struct{ db *sql.DB }

func NewOrganizationRepository(db *sql.DB) OrganizationRepository {
	return &organizationRepository{db: db}
}

func (r *organizationRepository) Get() (*models.Organization, error) {
	o := &models.Organization{}
	var legalName, bin, phone, email, address, website, whatsapp, telegram, instagram, tiktok, logoURL sql.NullString
	var extra []byte
	err := r.db.QueryRow(`
		SELECT id, name, legal_name, bin, phone, email, address, website,
		       whatsapp, telegram, instagram, tiktok, logo_url, created_at, updated_at,
		       COALESCE(logo_key, ''), COALESCE(activity_type, ''), COALESCE(director_name, ''),
		       COALESCE(contact_person_name, ''), COALESCE(contact_person_phone, ''), COALESCE(extra_contacts, '{}'::jsonb)
		FROM organization WHERE id = 1
	`).Scan(
		&o.ID, &o.Name, &legalName, &bin, &phone, &email, &address, &website,
		&whatsapp, &telegram, &instagram, &tiktok, &logoURL, &o.CreatedAt, &o.UpdatedAt,
		&o.LogoKey, &o.ActivityType, &o.DirectorName, &o.ContactPersonName, &o.ContactPersonPhone, &extra,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(extra, &o.ExtraContacts)
	o.ExtraContacts = cleanExtraContacts(o.ExtraContacts)
	o.HasLogo = o.LogoKey != ""
	o.LegalName = legalName.String
	o.BIN = bin.String
	o.Phone = phone.String
	o.Email = email.String
	o.Address = address.String
	o.Website = website.String
	o.WhatsApp = whatsapp.String
	o.Telegram = telegram.String
	o.Instagram = instagram.String
	o.TikTok = tiktok.String
	o.LogoURL = logoURL.String
	return o, nil
}

func (r *organizationRepository) Update(req *models.UpdateOrganizationRequest) (*models.Organization, error) {
	_, err := r.db.Exec(`
		UPDATE organization SET
			name       = COALESCE($1,  name),
			legal_name = COALESCE($2,  legal_name),
			bin        = COALESCE($3,  bin),
			phone      = COALESCE($4,  phone),
			email      = COALESCE($5,  email),
			address    = COALESCE($6,  address),
			website    = COALESCE($7,  website),
			whatsapp   = COALESCE($8,  whatsapp),
			telegram   = COALESCE($9,  telegram),
			instagram  = COALESCE($10, instagram),
			tiktok     = COALESCE($11, tiktok),
			logo_url   = COALESCE($12, logo_url),
			activity_type        = COALESCE($13, activity_type),
			director_name        = COALESCE($14, director_name),
			contact_person_name  = COALESCE($15, contact_person_name),
			contact_person_phone = COALESCE($16, contact_person_phone),
			extra_contacts       = COALESCE($17::jsonb, extra_contacts),
			updated_at = NOW()
		WHERE id = 1
	`,
		nullableStringPtr(req.Name),
		nullableStringPtr(req.LegalName),
		nullableStringPtr(req.BIN),
		nullableStringPtr(req.Phone),
		nullableStringPtr(req.Email),
		nullableStringPtr(req.Address),
		nullableStringPtr(req.Website),
		nullableStringPtr(req.WhatsApp),
		nullableStringPtr(req.Telegram),
		nullableStringPtr(req.Instagram),
		nullableStringPtr(req.TikTok),
		nullableStringPtr(req.LogoURL),
		nullableStringPtr(req.ActivityType),
		nullableStringPtr(req.DirectorName),
		nullableStringPtr(req.ContactPersonName),
		nullableStringPtr(req.ContactPersonPhone),
		extraContactsArg(req.ExtraContacts),
	)
	if err != nil {
		return nil, err
	}
	return r.Get()
}

func nullableStringPtr(s *string) interface{} {
	if s == nil {
		return nil
	}
	return *s
}

// SetLogoKey — ключ файла логотипа в хранилище ("" — логотипа нет).
func (r *organizationRepository) SetLogoKey(key string) error {
	_, err := r.db.Exec(`UPDATE organization SET logo_key = NULLIF($1, ''), updated_at = NOW() WHERE id = 1`, key)
	return err
}

func extraContactsArg(ec *models.ExtraContacts) interface{} {
	if ec == nil {
		return nil
	}
	b, err := json.Marshal(cleanExtraContacts(*ec))
	if err != nil {
		return nil
	}
	return string(b)
}

// cleanExtraContacts убирает пустые строки и гарантирует массивы вместо null.
func cleanExtraContacts(ec models.ExtraContacts) models.ExtraContacts {
	clean := func(in []string) []string {
		out := []string{}
		for _, s := range in {
			if s = strings.TrimSpace(s); s != "" && len(out) < 20 {
				out = append(out, s)
			}
		}
		return out
	}
	socials := []models.SocialLink{}
	for _, s := range ec.Socials {
		s.Network = strings.TrimSpace(s.Network)
		s.Value = strings.TrimSpace(s.Value)
		if s.Value != "" && len(socials) < 30 {
			socials = append(socials, s)
		}
	}
	return models.ExtraContacts{Phones: clean(ec.Phones), Emails: clean(ec.Emails), Websites: clean(ec.Websites), Socials: socials}
}
