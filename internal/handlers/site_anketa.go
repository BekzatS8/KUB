package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"turcompany/internal/repositories"
)

// Анкета клиента с сайта kubvisa.kz (contact.profile, 15.12.2026).

// siteText — строка анкеты: сайт может прислать строку, число, список или
// объект (например, список детей) — всё приводится к тексту.
type siteText string

func (t *siteText) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*t = ""
		return nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return err
	}
	*t = siteText(clean(siteTextOf(v)))
	return nil
}

func siteTextOf(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "да"
		}
		return "нет"
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			if s := strings.TrimSpace(siteTextOf(it)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "; ")
	case map[string]any:
		// Объект (ребёнок, поездка, родственник): «Али, дата рождения: 2022-03-01».
		parts := []string{}
		if s := strings.TrimSpace(siteTextOf(x["name"])); s != "" {
			parts = append(parts, s)
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			if k != "name" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s := strings.TrimSpace(siteTextOf(x[k])); s != "" {
				label := k
				if l, ok := siteKeyLabels[k]; ok {
					label = l
				}
				parts = append(parts, label+": "+s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprint(v)
}

var siteKeyLabels = map[string]string{
	"birth_date": "дата рождения", "age": "возраст", "sex": "пол", "relation": "кем приходится",
	"phone": "телефон", "country": "страна", "city": "город", "year": "год", "purpose": "цель",
	"date": "дата", "from": "с", "to": "по", "type": "тип", "reason": "причина", "iin": "ИИН",
}

type siteDriverLicense struct {
	Category   siteText `json:"category"`
	Number     siteText `json:"number"`
	Issued     siteText `json:"issued"`
	Expires    siteText `json:"expires"`
	Experience siteText `json:"experience"`
}

// siteProfile — contact.profile: анкета визового центра.
type siteProfile struct {
	MiddleName      siteText           `json:"middle_name"`
	PrevLastName    siteText           `json:"prev_last_name"`
	IIN             siteText           `json:"iin"`
	BirthDate       siteText           `json:"birth_date"`
	BirthPlace      siteText           `json:"birth_place"`
	Sex             siteText           `json:"sex"`
	Citizenship     siteText           `json:"citizenship"`
	IDNumber        siteText           `json:"id_number"`
	IDIssued        siteText           `json:"id_issued"`
	IDExpires       siteText           `json:"id_expires"`
	PassportNumber  siteText           `json:"passport_number"`
	PassportIssued  siteText           `json:"passport_issued"`
	PassportExpires siteText           `json:"passport_expires"`
	DriverLicense   *siteDriverLicense `json:"driver_license"`
	Marital         siteText           `json:"marital"`
	SpouseName      siteText           `json:"spouse_name"`
	SpouseContacts  siteText           `json:"spouse_contacts"`
	Children        siteText           `json:"children"`
	RegAddress      siteText           `json:"reg_address"`
	LiveAddress     siteText           `json:"live_address"`
	Instagram       siteText           `json:"instagram"`
	Education       siteText           `json:"education"`
	School          siteText           `json:"school"`
	Profession      siteText           `json:"profession"`
	JobPlace        siteText           `json:"job_place"`
	JobPosition     siteText           `json:"job_position"`
	JobAddress      siteText           `json:"job_address"`
	JobContacts     siteText           `json:"job_contacts"`
	Trips           siteText           `json:"trips"`
	Visas           siteText           `json:"visas"`
	Refusals        siteText           `json:"refusals"`
	RelativesAbroad siteText           `json:"relatives_abroad"`
	Health          siteText           `json:"health"`
	Height          siteText           `json:"height"`
	Weight          siteText           `json:"weight"`
}

var siteDateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func siteNorm(s siteText) string { return strings.ToLower(strings.Join(strings.Fields(string(s)), " ")) }

var siteSexCodes = map[string]string{
	"male": "male", "m": "male", "м": "male", "муж": "male", "мужской": "male", "мужчина": "male", "ер": "male",
	"female": "female", "f": "female", "ж": "female", "жен": "female", "женский": "female", "женщина": "female", "әйел": "female",
}

// siteMaritalCode — код семейного положения карточки или "" (тогда текст идёт в доп. информацию).
func siteMaritalCode(s siteText) string {
	n := siteNorm(s)
	switch {
	case n == "":
		return ""
	case strings.Contains(n, "граждан") || n == "civil_marriage":
		return "civil_marriage"
	case strings.Contains(n, "развед") || strings.Contains(n, "развод") || n == "divorced":
		return "divorced"
	case strings.Contains(n, "вдов") || n == "widowed":
		return "widowed"
	case strings.HasPrefix(n, "не ") || strings.Contains(n, "холост") || n == "single" || n == "not_married":
		return "not_married"
	case strings.Contains(n, "женат") || strings.Contains(n, "замуж") || strings.Contains(n, "в браке") || n == "married":
		return "married"
	}
	return ""
}

// siteEducationCode — код уровня образования карточки или "".
func siteEducationCode(s siteText) string {
	n := siteNorm(s)
	switch {
	case n == "":
		return ""
	case strings.Contains(n, "неоконч") || strings.Contains(n, "незакончен") || n == "incomplete_higher":
		return "incomplete_higher"
	case strings.Contains(n, "высш") || n == "higher":
		return "higher"
	case strings.Contains(n, "спец") || n == "secondary_special":
		return "secondary_special"
	case strings.Contains(n, "средн") || n == "secondary":
		return "secondary"
	case strings.Contains(n, "началь") || n == "primary":
		return "primary"
	}
	return ""
}

// parseSiteProfile проверяет анкету и приводит её к полям карточки. Возвращает
// ещё строки анкеты для показа в Ленте.
func parseSiteProfile(p *siteProfile, contactIIN string, add func(f, r string)) (*repositories.SiteAnketa, []repositories.SiteAnketaField) {
	a := &repositories.SiteAnketa{}
	var fields []repositories.SiteAnketaField
	show := func(label string, v siteText) {
		if v != "" {
			fields = append(fields, repositories.SiteAnketaField{Label: label, Value: string(v)})
		}
	}
	text := func(name string, v siteText, max int) string {
		if runeLen(string(v)) > max {
			add("contact.profile."+name, fmt.Sprintf("не длиннее %d символов", max))
		}
		return string(v)
	}
	date := func(name string, v siteText) string {
		s := string(v)
		if s == "" {
			return ""
		}
		if !siteDateRe.MatchString(s) {
			add("contact.profile."+name, "дата ГГГГ-ММ-ДД")
			return ""
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			add("contact.profile."+name, "дата ГГГГ-ММ-ДД")
			return ""
		}
		return s
	}
	num := func(name string, v siteText) int {
		if v == "" {
			return 0
		}
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(siteNorm(v), "см"), "кг")))
		if err != nil || n <= 0 || n > 400 {
			add("contact.profile."+name, "число")
			return 0
		}
		return n
	}

	a.MiddleName = text("middle_name", p.MiddleName, 100)
	a.PrevLastName = text("prev_last_name", p.PrevLastName, 100)
	iin := sitePhoneDigits.ReplaceAllString(string(p.IIN), "")
	if iin != "" && !siteIINRe.MatchString(iin) {
		add("contact.profile.iin", "ИИН — 12 цифр")
	}
	if iin != "" && contactIIN != "" && iin != contactIIN {
		add("contact.profile.iin", "не совпадает с contact.iin")
	}
	if iin == "" {
		iin = contactIIN
	}
	a.IIN = iin
	a.BirthDate = date("birth_date", p.BirthDate)
	a.BirthPlace = text("birth_place", p.BirthPlace, 200)
	if p.Sex != "" {
		if code, ok := siteSexCodes[siteNorm(p.Sex)]; ok {
			a.Sex = code
		} else {
			add("contact.profile.sex", "Мужской или Женский")
		}
	}
	a.Citizenship = text("citizenship", p.Citizenship, 100)
	a.IDNumber = text("id_number", p.IDNumber, 50)
	a.IDIssued = date("id_issued", p.IDIssued)
	a.IDExpires = date("id_expires", p.IDExpires)
	a.PassportNumber = text("passport_number", p.PassportNumber, 50)
	a.PassportIssued = date("passport_issued", p.PassportIssued)
	a.PassportExpires = date("passport_expires", p.PassportExpires)
	if dl := p.DriverLicense; dl != nil {
		a.DLCategory = text("driver_license.category", dl.Category, 30)
		a.DLNumber = text("driver_license.number", dl.Number, 50)
		a.DLIssued = date("driver_license.issued", dl.Issued)
		a.DLExpires = date("driver_license.expires", dl.Expires)
		if dl.Experience != "" {
			a.Extra = append(a.Extra, "Стаж вождения: "+text("driver_license.experience", dl.Experience, 100))
		}
	}
	a.Marital = siteMaritalCode(p.Marital)
	if p.Marital != "" && a.Marital == "" {
		a.Extra = append(a.Extra, "Семейное положение: "+text("marital", p.Marital, 200))
	}
	a.SpouseName = text("spouse_name", p.SpouseName, 300)
	a.SpouseContacts = text("spouse_contacts", p.SpouseContacts, 500)
	a.Children = text("children", p.Children, 2000)
	if n := siteNorm(p.Children); n != "" {
		has := !(n == "нет" || n == "0" || n == "no" || n == "-" || strings.HasPrefix(n, "нет "))
		a.HasChildren = &has
		if !has {
			a.Children = ""
		}
	}
	a.RegAddress = text("reg_address", p.RegAddress, 500)
	a.LiveAddress = text("live_address", p.LiveAddress, 500)
	a.Instagram = strings.TrimPrefix(text("instagram", p.Instagram, 200), "@")
	a.EducationLevel = siteEducationCode(p.Education)
	if a.EducationLevel == "" {
		a.Education = text("education", p.Education, 500)
	}
	a.School = text("school", p.School, 500)
	a.Profession = text("profession", p.Profession, 300)
	a.JobPlace = text("job_place", p.JobPlace, 500)
	a.JobPosition = text("job_position", p.JobPosition, 300)
	if p.JobAddress != "" {
		a.Extra = append(a.Extra, "Адрес работы: "+text("job_address", p.JobAddress, 500))
	}
	if p.JobContacts != "" {
		a.Extra = append(a.Extra, "Контакты работы: "+text("job_contacts", p.JobContacts, 500))
	}
	a.Trips = text("trips", p.Trips, 4000)
	a.Visas = text("visas", p.Visas, 4000)
	a.Refusals = text("refusals", p.Refusals, 4000)
	a.RelativesAbroad = text("relatives_abroad", p.RelativesAbroad, 2000)
	a.Health = text("health", p.Health, 2000)
	a.Height = num("height", p.Height)
	a.Weight = num("weight", p.Weight)

	show("Отчество", p.MiddleName)
	show("Прежняя фамилия", p.PrevLastName)
	show("ИИН", siteText(iin))
	show("Дата рождения", p.BirthDate)
	show("Место рождения", p.BirthPlace)
	show("Пол", p.Sex)
	show("Гражданство", p.Citizenship)
	show("Удостоверение личности", siteText(strings.TrimSpace(strings.Join(nonEmpty(string(p.IDNumber),
		prefixed("выдано ", string(p.IDIssued)), prefixed("до ", string(p.IDExpires))), ", "))))
	show("Загранпаспорт", siteText(strings.TrimSpace(strings.Join(nonEmpty(string(p.PassportNumber),
		prefixed("выдан ", string(p.PassportIssued)), prefixed("до ", string(p.PassportExpires))), ", "))))
	if dl := p.DriverLicense; dl != nil {
		show("Водительское удостоверение", siteText(strings.Join(nonEmpty(prefixed("кат. ", string(dl.Category)), string(dl.Number),
			prefixed("выдано ", string(dl.Issued)), prefixed("до ", string(dl.Expires)), prefixed("стаж ", string(dl.Experience))), ", ")))
	}
	show("Семейное положение", p.Marital)
	show("Супруг(а)", p.SpouseName)
	show("Контакты супруга(и)", p.SpouseContacts)
	show("Дети", p.Children)
	show("Адрес прописки", p.RegAddress)
	show("Адрес проживания", p.LiveAddress)
	show("Instagram", p.Instagram)
	show("Образование", p.Education)
	show("Учебное заведение", p.School)
	show("Профессия", p.Profession)
	show("Место работы", p.JobPlace)
	show("Должность", p.JobPosition)
	show("Адрес работы", p.JobAddress)
	show("Контакты работы", p.JobContacts)
	show("Поездки", p.Trips)
	show("Визы", p.Visas)
	show("Отказы", p.Refusals)
	show("Родственники за границей", p.RelativesAbroad)
	show("Здоровье", p.Health)
	show("Рост", p.Height)
	show("Вес", p.Weight)
	return a, fields
}

func nonEmpty(xs ...string) []string {
	out := xs[:0]
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			out = append(out, x)
		}
	}
	return out
}

func prefixed(p, v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return p + v
}
