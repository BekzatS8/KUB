package models

import "time"

type Organization struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	LegalName string    `json:"legal_name,omitempty"`
	BIN       string    `json:"bin,omitempty"`
	Phone     string    `json:"phone,omitempty"`
	Email     string    `json:"email,omitempty"`
	Address   string    `json:"address,omitempty"`
	Website   string    `json:"website,omitempty"`
	WhatsApp  string    `json:"whatsapp,omitempty"`
	Telegram  string    `json:"telegram,omitempty"`
	Instagram string    `json:"instagram,omitempty"`
	TikTok    string    `json:"tiktok,omitempty"`
	LogoURL   string    `json:"logo_url,omitempty"`
	// Замечания 13.12.2026: логотип файлом, реквизиты руководителя и
	// контактного лица, дополнительные контакты.
	HasLogo            bool          `json:"has_logo"`
	LogoKey            string        `json:"-"`
	ActivityType       string        `json:"activity_type"`
	DirectorName       string        `json:"director_name"`
	ContactPersonName  string        `json:"contact_person_name"`
	ContactPersonPhone string        `json:"contact_person_phone"`
	ExtraContacts      ExtraContacts `json:"extra_contacts"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

type UpdateOrganizationRequest struct {
	Name      *string `json:"name"`
	LegalName *string `json:"legal_name"`
	BIN       *string `json:"bin"`
	Phone     *string `json:"phone"`
	Email     *string `json:"email"`
	Address   *string `json:"address"`
	Website   *string `json:"website"`
	WhatsApp  *string `json:"whatsapp"`
	Telegram  *string `json:"telegram"`
	Instagram *string `json:"instagram"`
	TikTok    *string `json:"tiktok"`
	LogoURL   *string `json:"logo_url"`

	ActivityType       *string        `json:"activity_type"`
	DirectorName       *string        `json:"director_name"`
	ContactPersonName  *string        `json:"contact_person_name"`
	ContactPersonPhone *string        `json:"contact_person_phone"`
	ExtraContacts      *ExtraContacts `json:"extra_contacts"`
}

// SocialLink — ссылка на соцсеть или мессенджер.
type SocialLink struct {
	Network string `json:"network"`
	Value   string `json:"value"`
}

// ExtraContacts — дополнительные телефоны, почты, сайты и соцсети организации.
type ExtraContacts struct {
	Phones   []string     `json:"phones"`
	Emails   []string     `json:"emails"`
	Websites []string     `json:"websites"`
	Socials  []SocialLink `json:"socials"`
}
