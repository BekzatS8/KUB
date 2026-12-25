package services

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"turcompany/internal/models"
)

// Заявки на правку клиента, лида и сделки (25.12.2026). Форма присылает
// карточку целиком; сервер сравнивает её с тем, что сейчас в базе, и хранит
// рядом с формой список изменённых полей. При одобрении меняются только они —
// заявка не возвращает старые значения остальных полей.
//
// Служебные ключи внутри payload заявки. Приходящие от клиента ключи на «_»
// отбрасываются: их пишет только сервер.
const (
	feedKeyChanges  = "_changes"
	feedKeyRev      = "_rev"
	feedKeyEditedAt = "_edited_at"
)

// FeedChange — одно изменённое поле заявки. Старые и новые значения хранятся
// в исходном виде (их применяют) и словами (их показывают).
type FeedChange struct {
	Field   string `json:"field"`
	Label   string `json:"label"`
	Old     any    `json:"old"`
	New     any    `json:"new"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
	// Mirror — служебная копия другого поля (название компании в реквизитах
	// и т. п.): применяется, но в Ленте не показывается.
	Mirror bool `json:"mirror,omitempty"`
	// NowText — что стоит в карточке сейчас, если после отправки заявки поле
	// изменил кто-то ещё. Заполняется только при просмотре.
	NowText *string `json:"now_text,omitempty"`
}

var feedLeadFields = []string{"title", "description", "phone", "source", "status", "owner_id"}
var feedDealFields = []string{"lead_id", "client_id", "client_type", "owner_id", "amount", "prepayment", "currency", "status"}

// feedMirrors — поля реквизитов юрлица, которые форма заполняет копией общих
// полей. Сами по себе они не правка.
var feedMirrors = map[string]string{
	"legal_profile.company_name":         "name",
	"legal_profile.bin":                  "bin_iin",
	"legal_profile.contact_person_name":  "contact_info",
	"legal_profile.contact_person_phone": "phone",
	"legal_profile.legal_address":        "address",
	"actual_address":                     "legal_profile.actual_address",
	"client_type":                        "client_id", // в сделке тип идёт за клиентом
}

var feedPhoneFields = map[string]bool{
	"phone": true, "trusted_person_phone": true, "legal_profile.contact_person_phone": true,
}

var feedNameFields = map[string]bool{
	"last_name": true, "first_name": true, "middle_name": true, "previous_last_name": true,
}

func decodeFeedObject(raw json.RawMessage) (map[string]any, error) {
	m := map[string]any{}
	if len(raw) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// flattenFeedForm раскрывает реквизиты юрлица в плоские ключи
// «legal_profile.iban» — сравниваем и применяем их по одному.
func flattenFeedForm(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if strings.HasPrefix(k, "_") {
			continue
		}
		if k == "legal_profile" {
			if lp, ok := v.(map[string]any); ok {
				for lk, lv := range lp {
					out["legal_profile."+lk] = lv
				}
			}
			continue
		}
		out[k] = v
	}
	return out
}

// feedNorm приводит значение к строке для сравнения: пусто, 0, false и пустой
// список — одно и то же «не заполнено», у телефона важны только цифры, у даты —
// только день.
func feedNorm(field string, v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "true"
		}
		return ""
	case float64:
		if x == 0 {
			return ""
		}
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		s := strings.TrimSpace(x)
		switch {
		case s == "" || s == "[]" || s == "{}" || s == "null":
			return ""
		case feedPhoneFields[field]:
			d := normalizePhone(s)
			if len(d) <= 3 { // в форме остался один код страны
				return ""
			}
			return d
		case strings.HasSuffix(field, "_date"):
			if len(s) >= 10 {
				return s[:10]
			}
			return s
		case feedNameFields[field]:
			return CapitalizeName(s)
		}
		return s
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return feedNorm("", string(b))
	}
}

// diffFeedForm — какие поля формы отличаются от текущей карточки. Поля, которых
// карточка не знает, пропускаются.
func diffFeedForm(form, current map[string]any) []FeedChange {
	f, cur := flattenFeedForm(form), flattenFeedForm(current)
	individual := feedNorm("", cur["client_type"]) == models.ClientTypeIndividual
	hasFullName := feedNorm("", f["last_name"]) != "" || feedNorm("", f["first_name"]) != ""

	changed := map[string]FeedChange{}
	for k, v := range f {
		old, known := cur[k]
		if !known {
			continue
		}
		// Имя физлица сервер сам собирает из ФИО, отдельная правка ничего не даёт.
		if k == "name" && individual && hasFullName {
			continue
		}
		oldNorm, newNorm := feedNorm(k, old), feedNorm(k, v)
		if oldNorm == newNorm {
			continue
		}
		if newNorm == "" {
			v = emptyLike(v)
		}
		changed[k] = FeedChange{Field: k, Label: feedFieldLabel(k), Old: old, New: v}
	}
	for mirror, origin := range feedMirrors {
		ch, ok := changed[mirror]
		if !ok {
			continue
		}
		if _, originKnown := cur[origin]; !originKnown {
			continue // у физлица «Адрес проживания» — самостоятельное поле
		}
		if _, originChanged := changed[origin]; !originChanged {
			delete(changed, mirror)
			continue
		}
		ch.Mirror = true
		changed[mirror] = ch
	}
	out := make([]FeedChange, 0, len(changed))
	for _, ch := range changed {
		out = append(out, ch)
	}
	sortFeedChanges(out)
	return out
}

func emptyLike(v any) any {
	switch v.(type) {
	case bool:
		return false
	case float64:
		return float64(0)
	case string:
		return ""
	}
	return v
}

func sortFeedChanges(list []FeedChange) {
	sort.Slice(list, func(i, j int) bool {
		a, b := feedFieldOrder[list[i].Field], feedFieldOrder[list[j].Field]
		if a == 0 {
			a = 1 << 20
		}
		if b == 0 {
			b = 1 << 20
		}
		if a != b {
			return a < b
		}
		return list[i].Field < list[j].Field
	})
}

// changesFromPayload — сохранённый в заявке список. ok=false у заявок,
// отправленных до 25.12.2026: у них есть только форма целиком.
func changesFromPayload(payload map[string]any) (list []FeedChange, ok bool) {
	raw, exists := payload[feedKeyChanges]
	if !exists {
		return nil, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, false
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, false
	}
	return list, true
}

// changesPatch собирает из списка изменений частичную форму для применения.
func changesPatch(changes []FeedChange) map[string]any {
	out := map[string]any{}
	for _, ch := range changes {
		if sub, nested := strings.CutPrefix(ch.Field, "legal_profile."); nested {
			lp, _ := out["legal_profile"].(map[string]any)
			if lp == nil {
				lp = map[string]any{}
				out["legal_profile"] = lp
			}
			lp[sub] = ch.New
			continue
		}
		out[ch.Field] = ch.New
	}
	return out
}

// mergeFeedChanges накладывает новую правку на ещё не рассмотренную: поля,
// которых новая правка не касается, остаются из прежней.
func mergeFeedChanges(prev, next []FeedChange) []FeedChange {
	seen := map[string]bool{}
	out := append([]FeedChange(nil), next...)
	for _, ch := range next {
		seen[ch.Field] = true
	}
	for _, ch := range prev {
		if !seen[ch.Field] {
			out = append(out, ch)
		}
	}
	sortFeedChanges(out)
	return out
}

func sameFeedChanges(a, b []FeedChange) bool {
	if len(a) != len(b) {
		return false
	}
	want := map[string]string{}
	for _, ch := range a {
		want[ch.Field] = feedNorm(ch.Field, ch.New)
	}
	for _, ch := range b {
		if v, ok := want[ch.Field]; !ok || v != feedNorm(ch.Field, ch.New) {
			return false
		}
	}
	return true
}

// feedConflicts — поля, которые после отправки заявки изменил кто-то ещё.
func feedConflicts(changes []FeedChange, current map[string]any) []FeedChange {
	cur := flattenFeedForm(current)
	var out []FeedChange
	for _, ch := range changes {
		if ch.Mirror {
			continue
		}
		now := feedNorm(ch.Field, cur[ch.Field])
		if now != feedNorm(ch.Field, ch.Old) && now != feedNorm(ch.Field, ch.New) {
			out = append(out, ch)
		}
	}
	return out
}

// feedFieldList — подписи и порядок полей, как в формах.
var feedFieldList = [][2]string{
	{"title", "Название"}, {"description", "Описание"}, {"source", "Источник"},
	{"client_id", "Клиент"}, {"client_type", "Тип клиента"}, {"lead_id", "Лид"},
	{"amount", "Сумма"}, {"prepayment", "Первоначальный взнос"}, {"currency", "Валюта"},
	{"status", "Статус"}, {"owner_id", "Ответственный"},
	{"name", "Название / имя"}, {"bin_iin", "БИН"},
	{"country", "Страна"}, {"trip_purpose", "Цель поездки"},
	{"last_name", "Фамилия"}, {"first_name", "Имя"}, {"middle_name", "Отчество"},
	{"iin", "ИИН"}, {"previous_last_name", "Прежняя фамилия"}, {"birth_date", "Дата рождения"},
	{"sex", "Пол"}, {"citizenship", "Гражданство"}, {"birth_place", "Место рождения"},
	{"id_number", "Номер удостоверения"}, {"id_issue_date", "Удостоверение выдано"}, {"id_expire_date", "Удостоверение действует до"},
	{"passport_identity", "Серия и номер паспорта"}, {"passport_series", "Серия паспорта"}, {"passport_number", "Номер паспорта"},
	{"passport_issue_date", "Паспорт выдан"}, {"passport_expire_date", "Паспорт действует до"},
	{"driver_license_categories", "Категории ВУ"}, {"driver_license_number", "Номер ВУ"},
	{"driver_license_issue_date", "ВУ выдано"}, {"driver_license_expire_date", "ВУ действует до"},
	{"marital_status", "Гражданское состояние"}, {"has_children", "Есть ли дети"},
	{"spouse_name", "ФИО супруга(и)"}, {"spouse_contacts", "Телефон супруга(и)"}, {"children_list", "Дети"},
	{"trusted_person", "Доверенное лицо"}, {"trusted_person_phone", "Телефон доверенного лица"},
	{"registration_address", "Адрес прописки"}, {"actual_address", "Адрес проживания"},
	{"address", "Юридический адрес"}, {"legal_profile.actual_address", "Фактический адрес"},
	{"contact_info", "Контактное лицо"}, {"phone", "Телефон"}, {"email", "Email"},
	{"telegram_username", "Telegram"}, {"instagram_username", "Instagram"},
	{"education_level", "Образование"}, {"specialty", "Специальность"},
	{"education_institution_name", "Учебное заведение"}, {"education_institution_address", "Адрес учебного заведения"},
	{"job", "Место работы"}, {"position", "Должность"}, {"education", "Адрес работы"},
	{"trips_last5_years", "Поездки за 5 лет"}, {"visas_received", "Полученные визы"}, {"visa_refusals", "Отказы в визах"},
	{"relatives_in_destination", "Родственники за рубежом"},
	{"height", "Рост"}, {"weight", "Вес"}, {"therapist_name", "ФИО терапевта"}, {"clinic_name", "Клиника"},
	{"diseases_last3_years", "Болезни и травмы"}, {"additional_info", "Дополнительная информация"},
	{"legal_profile.bank_name", "Банк"}, {"legal_profile.iban", "IBAN"}, {"legal_profile.bik", "БИК"}, {"legal_profile.kbe", "КБЕ"},
	{"legal_profile.additional_info", "Дополнительная информация"},
}

var feedFieldLabels, feedFieldOrder = func() (map[string]string, map[string]int) {
	labels, order := map[string]string{}, map[string]int{}
	for i, f := range feedFieldList {
		labels[f[0]], order[f[0]] = f[1], i+1
	}
	return labels, order
}()

func feedFieldLabel(field string) string {
	if l, ok := feedFieldLabels[field]; ok {
		return l
	}
	return strings.TrimPrefix(field, "legal_profile.")
}

// feedValueLabels — значения списков формы словами.
var feedValueLabels = map[string]map[string]string{
	"client_type": {"individual": "Физическое лицо", "legal": "Юридическое лицо"},
	"sex":         {"male": "Мужской", "female": "Женский"},
	"status": {"new": "Новая", "in_progress": "В работе", "negotiation": "Переговоры", "won": "Выиграна",
		"lost": "Проиграна", "cancelled": "Отменена"},
	"country": {"south_korea": "Южная Корея", "japan": "Япония", "usa": "США", "uk": "Великобритания",
		"australia": "Австралия", "canada": "Канада", "poland": "Польша", "estonia": "Эстония", "lithuania": "Литва",
		"slovakia": "Словакия", "germany": "Германия", "italy": "Италия", "spain": "Испания", "czech_republic": "Чехия",
		"norway": "Норвегия", "sweden": "Швеция", "france": "Франция"},
	"trip_purpose": {"tourism": "Туризм", "business": "Бизнес", "study": "Учеба", "work": "Работа",
		"family_visit": "Посещение семьи/друзей", "medical": "Лечение", "residence_permit": "ВНЖ",
		"permanent_residence": "ПМЖ", "transit": "Транзит"},
	"marital_status": {"married": "В браке", "not_married": "Не в браке", "divorced": "В разводе", "widowed": "Вдова/Вдовец",
		"civil_marriage": "Гражданский брак"},
	"education_level": {"higher": "Высшее", "secondary_special": "Средне-специальное", "secondary": "Среднее",
		"primary": "Начальное", "incomplete_higher": "Неоконченное высшее"},
}

// feedValueText — значение поля для человека.
func feedValueText(field string, v any) string {
	s := feedNorm(field, v)
	if field == "has_children" {
		if s == "true" {
			return "Да"
		}
		return "Нет"
	}
	if s == "" {
		return ""
	}
	if l, ok := feedValueLabels[field][s]; ok {
		return l
	}
	switch {
	case strings.HasSuffix(field, "_date") && len(s) == 10 && s[4] == '-' && s[7] == '-':
		return s[8:] + "." + s[5:7] + "." + s[:4]
	case field == "client_id" || field == "lead_id" || field == "owner_id":
		return "№" + s
	case field == "amount" || field == "prepayment":
		return groupThousands(s)
	}
	if strings.HasPrefix(s, "[") {
		var parts []any
		if json.Unmarshal([]byte(s), &parts) == nil {
			words := make([]string, 0, len(parts))
			for _, p := range parts {
				if t, ok := p.(string); ok {
					words = append(words, t)
				} else {
					b, _ := json.Marshal(p)
					words = append(words, string(b))
				}
			}
			return strings.Join(words, ", ")
		}
	}
	return s
}

func groupThousands(s string) string {
	whole, frac, hasFrac := strings.Cut(s, ".")
	sign := ""
	if strings.HasPrefix(whole, "-") {
		sign, whole = "-", whole[1:]
	}
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	if hasFrac {
		return sign + b.String() + "," + frac
	}
	return sign + b.String()
}
