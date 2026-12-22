package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/repositories"
	"turcompany/internal/services"
)

// Интеграция сайта kubvisa.kz (07.12.2026).
//
// /site/v1/* — запросы сервера сайта, по ключу доступа (Authorization: Bearer).
// /integrations/site/* — настройки интеграции (админ, руководство).
// /site-tickets, /clients/:id/site-tickets — обращения клиентов для сотрудников.

type SiteIntegrationHandler struct {
	repo       *repositories.SiteIntegrationRepository
	clients    *services.ClientService
	dispatcher *services.SiteWebhookDispatcher
	// notify — сообщение в Telegram (nil — бот не подключён).
	notify      func(chatID int64, text string) error
	frontendURL string
	publicAPI   string
	limiter     *siteRateLimiter
}

func NewSiteIntegrationHandler(repo *repositories.SiteIntegrationRepository, clients *services.ClientService,
	dispatcher *services.SiteWebhookDispatcher, notify func(chatID int64, text string) error, frontendURL, publicAPI string) *SiteIntegrationHandler {
	return &SiteIntegrationHandler{
		repo: repo, clients: clients, dispatcher: dispatcher, notify: notify,
		frontendURL: strings.TrimRight(frontendURL, "/"), publicAPI: strings.TrimRight(publicAPI, "/"),
		limiter: newSiteRateLimiter(300, time.Minute),
	}
}

// ================================================================ ошибки

type siteFieldError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type siteErrorBody struct {
	Error   string           `json:"error"`
	Message string           `json:"message"`
	Fields  []siteFieldError `json:"fields,omitempty"`
}

func siteError(c *gin.Context, status int, code, msg string, fields ...siteFieldError) {
	c.AbortWithStatusJSON(status, siteErrorBody{Error: code, Message: msg, Fields: fields})
}

func siteValidation(c *gin.Context, fields []siteFieldError) {
	siteError(c, http.StatusUnprocessableEntity, "validation_failed", "Неверные данные", fields...)
}

// ================================================================ доступ

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Auth проверяет ключ доступа сайта и ограничение частоты запросов.
func (h *SiteIntegrationHandler) Auth() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := strings.TrimSpace(c.GetHeader("Authorization"))
		key := ""
		if len(raw) > 7 && strings.EqualFold(raw[:7], "bearer ") {
			key = strings.TrimSpace(raw[7:])
		}
		if key == "" {
			siteError(c, http.StatusUnauthorized, "unauthorized", "Нужен заголовок Authorization с ключом доступа (Bearer)")
			return
		}
		s, err := h.repo.LoadSettings(c.Request.Context())
		if err != nil {
			siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
			return
		}
		if s.APIKeyHash == "" || subtle.ConstantTimeCompare([]byte(sha256Hex(key)), []byte(s.APIKeyHash)) != 1 {
			siteError(c, http.StatusUnauthorized, "unauthorized", "Неверный ключ доступа")
			return
		}
		if wait, ok := h.limiter.allow(); !ok {
			c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			siteError(c, http.StatusTooManyRequests, "rate_limited", "Слишком много запросов, повторите позже")
			return
		}
		c.Set("site_settings", s)
		c.Next()
	}
}

func siteSettingsFrom(c *gin.Context) *repositories.SiteSettings {
	if v, ok := c.Get("site_settings"); ok {
		if s, ok := v.(*repositories.SiteSettings); ok {
			return s
		}
	}
	return &repositories.SiteSettings{}
}

// siteRateLimiter — простое окно: не больше limit запросов за window.
type siteRateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	start  time.Time
	count  int
}

func newSiteRateLimiter(limit int, window time.Duration) *siteRateLimiter {
	return &siteRateLimiter{limit: limit, window: window}
}

func (l *siteRateLimiter) allow() (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Sub(l.start) >= l.window {
		l.start, l.count = now, 0
	}
	if l.count >= l.limit {
		return l.window - now.Sub(l.start), false
	}
	l.count++
	return 0, true
}

// ================================================================ справочники

var siteKinds = []struct{ Code, Name string }{
	{"visa", "Виза"}, {"vacancy", "Вакансия"}, {"consultation", "Консультация"}, {"franchise", "Франшиза"},
}

// Поля заявки на франшизу (13.12.2026).
var (
	siteFranchiseBudgets = []struct{ Code, Name string }{
		{"3-5", "3–5 млн ₸"}, {"5-7", "5–7 млн ₸"}, {"7-10", "7–10 млн ₸"}, {"10+", "больше 10 млн ₸"},
	}
	siteFranchisePremises = []struct{ Code, Name string }{
		{"own", "своё"}, {"rent", "аренда"}, {"none", "нет"},
	}
	siteFranchiseLaunch = []struct{ Code, Name string }{
		{"3m", "через 3 месяца"}, {"6m", "через 6 месяцев"}, {"12m", "через 12 месяцев"}, {"later", "позже"},
	}
)

func siteCodeNameOf(list []struct{ Code, Name string }, code string) string {
	for _, v := range list {
		if v.Code == code {
			return v.Name
		}
	}
	return ""
}

func siteCodes(list []struct{ Code, Name string }) string {
	codes := make([]string, 0, len(list))
	for _, v := range list {
		codes = append(codes, v.Code)
	}
	return strings.Join(codes, ", ")
}

// siteFranchise — данные заявки на франшизу.
type siteFranchise struct {
	Country            string `json:"country,omitempty"`
	City               string `json:"city,omitempty"`
	Budget             string `json:"budget,omitempty"`
	BusinessExperience *bool  `json:"business_experience,omitempty"`
	Premises           string `json:"premises,omitempty"`
	Launch             string `json:"launch,omitempty"`
}

// lines — строки для описания лида.
func (f *siteFranchise) lines() []string {
	var out []string
	place := strings.Trim(strings.Join([]string{f.City, f.Country}, ", "), ", ")
	if place != "" {
		out = append(out, "Где открыть: "+place)
	}
	if f.Budget != "" {
		out = append(out, "Бюджет: "+siteCodeNameOf(siteFranchiseBudgets, f.Budget))
	}
	if f.BusinessExperience != nil {
		v := "нет"
		if *f.BusinessExperience {
			v = "да"
		}
		out = append(out, "Опыт в бизнесе: "+v)
	}
	if f.Premises != "" {
		out = append(out, "Помещение: "+siteCodeNameOf(siteFranchisePremises, f.Premises))
	}
	if f.Launch != "" {
		out = append(out, "Запуск: "+siteCodeNameOf(siteFranchiseLaunch, f.Launch))
	}
	return out
}

var siteVisaTypes = []struct{ Code, Name string }{
	{"tourist", "Туристическая"}, {"work", "Рабочая"}, {"study", "Учебная"}, {"business", "Бизнес"},
	{"medical", "Лечение"}, {"guest", "Гостевая"}, {"other", "Другая"},
}

var siteTicketStatuses = []struct{ Code, Name string }{
	{repositories.SiteTicketNew, "Новое"}, {repositories.SiteTicketInProgress, "В работе"},
	{repositories.SiteTicketAnswered, "Ответ дан"}, {repositories.SiteTicketClosed, "Закрыто"},
}

func siteKindName(code string) string {
	for _, k := range siteKinds {
		if k.Code == code {
			return k.Name
		}
	}
	return ""
}

func siteVisaTypeName(code string) string {
	for _, v := range siteVisaTypes {
		if v.Code == code {
			return v.Name
		}
	}
	return ""
}

func validTicketStatus(s string) bool {
	for _, v := range siteTicketStatuses {
		if v.Code == s {
			return true
		}
	}
	return false
}

var siteTranslit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i",
	'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t",
	'у': "u", 'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ъ': "", 'ы': "y",
	'ь': "", 'э': "e", 'ю': "yu", 'я': "ya", 'ә': "a", 'ғ': "g", 'қ': "k", 'ң': "n", 'ө': "o", 'ұ': "u",
	'ү': "u", 'һ': "h", 'і': "i",
}

// siteBranchCode — код филиала для сайта из названия: «Шымкент» → shymkent,
// «VISARIO Шымкент» → visario-shymkent.
func siteBranchCode(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case siteTranslit[r] != "" || (r >= 'а' && r <= 'я'):
			b.WriteString(siteTranslit[r])
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

type siteBranchView struct {
	ID      int    `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	CRMCode string `json:"crm_code,omitempty"`
}

// siteBranches — активные филиалы, доступные сайту.
func (h *SiteIntegrationHandler) siteBranches(ctx context.Context, s *repositories.SiteSettings) ([]siteBranchView, error) {
	all, err := h.repo.ActiveBranches(ctx)
	if err != nil {
		return nil, err
	}
	allowed := map[int]bool{}
	for _, id := range s.BranchIDs {
		allowed[id] = true
	}
	out := []siteBranchView{}
	for _, b := range all {
		if len(allowed) > 0 && !allowed[b.ID] {
			continue
		}
		code := siteBranchCode(b.Name)
		if code == "" {
			code = strings.ToLower(b.Code)
		}
		out = append(out, siteBranchView{ID: b.ID, Code: code, Name: b.Name, CRMCode: b.Code})
	}
	return out, nil
}

type siteCodeName struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// GET /site/v1/dictionaries
func (h *SiteIntegrationHandler) Dictionaries(c *gin.Context) {
	ctx := c.Request.Context()
	branches, err := h.siteBranches(ctx, siteSettingsFrom(c))
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	stages, err := h.repo.PublicStages(ctx)
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	caseStages, err := h.repo.PublicCodes(ctx, "case")
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	leadStatuses, err := h.repo.PublicCodes(ctx, "lead")
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	for i := range branches {
		branches[i].CRMCode = ""
	}
	conv := func(list []struct{ Code, Name string }) []siteCodeName {
		out := make([]siteCodeName, 0, len(list))
		for _, v := range list {
			out = append(out, siteCodeName{v.Code, v.Name})
		}
		return out
	}
	c.JSON(http.StatusOK, gin.H{
		"branches":        branches,
		"lead_kinds":      conv(siteKinds),
		"visa_types":      conv(siteVisaTypes),
		"public_stages":   stages,
		"case_stages":     caseStages,
		"lead_statuses":   leadStatuses,
		"ticket_statuses": conv(siteTicketStatuses),
		"franchise": gin.H{
			"budgets":  conv(siteFranchiseBudgets),
			"premises": conv(siteFranchisePremises),
			"launch":   conv(siteFranchiseLaunch),
		},
	})
}

// ================================================================ общие проверки

var (
	sitePhoneDigits = regexp.MustCompile(`\D`)
	siteEmailRe     = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	siteIINRe       = regexp.MustCompile(`^\d{12}$`)
)

// sitePhone приводит телефон к +7XXXXXXXXXX. Принимает и 8XXXXXXXXXX.
func sitePhone(raw string) (string, bool) {
	d := sitePhoneDigits.ReplaceAllString(raw, "")
	switch {
	case len(d) == 11 && (d[0] == '7' || d[0] == '8'):
		d = d[1:]
	case len(d) == 10:
	default:
		return "", false
	}
	return "+7" + d, true
}

// siteCommentMax — наибольшая длина lead.comment: анкета целиком текстом
// бывает до 10 тыс. знаков.
const siteCommentMax = 20000

func runeLen(s string) int { return utf8.RuneCountInString(s) }

func cut(s string, n int) string {
	if runeLen(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

func clean(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == 0 })
}

func siteContactIDParam(c *gin.Context, name string) (int, bool) {
	id, err := strconv.Atoi(c.Param(name))
	if err != nil || id <= 0 {
		siteError(c, http.StatusNotFound, "not_found", "Не найдено")
		return 0, false
	}
	return id, true
}

// siteContact проверяет, что карточка известна сайту.
func (h *SiteIntegrationHandler) siteContact(c *gin.Context, id int) bool {
	ok, err := h.repo.IsSiteContact(c.Request.Context(), id)
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return false
	}
	if !ok {
		siteError(c, http.StatusNotFound, "contact_not_found", "Карточка клиента не найдена")
		return false
	}
	return true
}

// ================================================================ 4.1 заявка

type siteLeadContact struct {
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
	Phone     string `json:"phone"`
	Email     string `json:"email"`
	City      string `json:"city"`
	IIN       string `json:"iin"`
	// Profile — анкета клиента (с 16.12.2026): с ней карточка создаётся
	// после проверки анкеты в Ленте CRM.
	Profile *siteProfile `json:"profile"`
}

type siteLeadBody struct {
	Kind     string          `json:"kind"`
	Country  string          `json:"country"`
	VisaType string          `json:"visa_type"`
	Vacancy  json.RawMessage `json:"vacancy"`
	Branch   json.RawMessage `json:"branch"`
	Comment  string          `json:"comment"`
	// Franchise — только для kind=franchise.
	Franchise *siteFranchise `json:"franchise"`
}

type siteLeadRequest struct {
	Contact   siteLeadContact `json:"contact"`
	Lead      siteLeadBody    `json:"lead"`
	Source    map[string]any  `json:"source"`
	ConsentAt string          `json:"consent_at"`
}

// rawString — значение строкой: "abc" → abc, 12 → 12.
func rawString(raw json.RawMessage) (string, bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return clean(s), true
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String(), true
	}
	return "", false
}

// siteVacancy — «Название (№ номер)» из строки или объекта {title|name, id|number}.
func siteVacancy(raw json.RawMessage) (string, bool) {
	if s, ok := rawString(raw); ok {
		return s, true
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", false
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := obj[k]; ok {
				if s, ok := rawString(v); ok && s != "" {
					return s
				}
			}
		}
		return ""
	}
	title := pick("title", "name")
	num := pick("id", "number", "code")
	switch {
	case title != "" && num != "":
		return fmt.Sprintf("%s (№ %s на сайте)", title, num), true
	case title != "":
		return title, true
	case num != "":
		return "№ " + num + " на сайте", true
	}
	return "", true
}

var astana = time.FixedZone("Астана", 5*3600)

// POST /site/v1/leads
func (h *SiteIntegrationHandler) CreateLead(c *gin.Context) {
	idem := clean(c.GetHeader("Idempotency-Key"))
	if idem == "" {
		siteValidation(c, []siteFieldError{{"Idempotency-Key", "заголовок обязателен: номер заявки на сайте"}})
		return
	}
	if runeLen(idem) > 200 {
		siteValidation(c, []siteFieldError{{"Idempotency-Key", "не длиннее 200 символов"}})
		return
	}
	var req siteLeadRequest
	dec := json.NewDecoder(c.Request.Body)
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		siteError(c, http.StatusBadRequest, "invalid_json", "Тело запроса — не JSON нужного вида: "+err.Error())
		return
	}

	var errs []siteFieldError
	add := func(f, r string) { errs = append(errs, siteFieldError{f, r}) }

	ct := &req.Contact
	ct.LastName, ct.FirstName, ct.City = clean(ct.LastName), clean(ct.FirstName), clean(ct.City)
	ct.Email, ct.IIN = strings.ToLower(clean(ct.Email)), sitePhoneDigits.ReplaceAllString(ct.IIN, "")
	if ct.LastName == "" {
		add("contact.last_name", "обязательное поле")
	} else if runeLen(ct.LastName) > 100 {
		add("contact.last_name", "не длиннее 100 символов")
	}
	if ct.FirstName == "" {
		add("contact.first_name", "обязательное поле")
	} else if runeLen(ct.FirstName) > 100 {
		add("contact.first_name", "не длиннее 100 символов")
	}
	phone, ok := sitePhone(ct.Phone)
	if clean(ct.Phone) == "" {
		add("contact.phone", "обязательное поле")
	} else if !ok {
		add("contact.phone", "ожидается +7XXXXXXXXXX")
	}
	if ct.Email != "" && (!siteEmailRe.MatchString(ct.Email) || runeLen(ct.Email) > 200) {
		add("contact.email", "неверный адрес почты")
	}
	if runeLen(ct.City) > 100 {
		add("contact.city", "не длиннее 100 символов")
	}
	if ct.IIN != "" && !siteIINRe.MatchString(ct.IIN) {
		add("contact.iin", "ИИН — 12 цифр")
	}
	var anketa *repositories.SiteAnketa
	var anketaFields []repositories.SiteAnketaField
	var anketaJSON []byte
	if ct.Profile != nil {
		anketa, anketaFields = parseSiteProfile(ct.Profile, ct.IIN, add)
		anketaJSON, _ = json.Marshal(anketa)
	}

	ld := &req.Lead
	ld.Kind, ld.VisaType = strings.ToLower(clean(ld.Kind)), strings.ToLower(clean(ld.VisaType))
	ld.Country, ld.Comment = clean(ld.Country), clean(ld.Comment)
	if ld.Kind == "" {
		add("lead.kind", "обязательное поле")
	} else if siteKindName(ld.Kind) == "" {
		add("lead.kind", "одно из: "+siteCodes(siteKinds))
	}
	var franchiseJSON []byte
	if fr := ld.Franchise; fr != nil {
		if ld.Kind != "franchise" {
			add("lead.franchise", "только для kind=franchise")
		} else {
			fr.Country, fr.City = clean(fr.Country), clean(fr.City)
			fr.Budget, fr.Premises, fr.Launch = clean(fr.Budget), strings.ToLower(clean(fr.Premises)), strings.ToLower(clean(fr.Launch))
			if runeLen(fr.Country) > 100 {
				add("lead.franchise.country", "не длиннее 100 символов")
			}
			if runeLen(fr.City) > 100 {
				add("lead.franchise.city", "не длиннее 100 символов")
			}
			if fr.Budget != "" && siteCodeNameOf(siteFranchiseBudgets, fr.Budget) == "" {
				add("lead.franchise.budget", "одно из: "+siteCodes(siteFranchiseBudgets))
			}
			if fr.Premises != "" && siteCodeNameOf(siteFranchisePremises, fr.Premises) == "" {
				add("lead.franchise.premises", "одно из: "+siteCodes(siteFranchisePremises))
			}
			if fr.Launch != "" && siteCodeNameOf(siteFranchiseLaunch, fr.Launch) == "" {
				add("lead.franchise.launch", "одно из: "+siteCodes(siteFranchiseLaunch))
			}
			franchiseJSON, _ = json.Marshal(fr)
			if string(franchiseJSON) == "{}" {
				franchiseJSON = nil
			}
		}
	}
	if ld.VisaType != "" && siteVisaTypeName(ld.VisaType) == "" {
		add("lead.visa_type", "одно из: tourist, work, study, business, medical, guest, other")
	}
	if runeLen(ld.Country) > 100 {
		add("lead.country", "не длиннее 100 символов")
	}
	if runeLen(ld.Comment) > siteCommentMax {
		add("lead.comment", fmt.Sprintf("не длиннее %d символов", siteCommentMax))
	}
	vacancy, ok := siteVacancy(ld.Vacancy)
	if !ok {
		add("lead.vacancy", "строка или объект {title, id}")
	} else if runeLen(vacancy) > 300 {
		add("lead.vacancy", "не длиннее 300 символов")
	}

	settings := siteSettingsFrom(c)
	branches, err := h.siteBranches(c.Request.Context(), settings)
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	branchRaw, ok := rawString(ld.Branch)
	var branch *siteBranchView
	if !ok || branchRaw == "" {
		add("lead.branch", "обязательное поле: код филиала из справочника")
	} else {
		for i := range branches {
			b := &branches[i]
			if strings.EqualFold(branchRaw, b.Code) || strings.EqualFold(branchRaw, b.CRMCode) || branchRaw == strconv.Itoa(b.ID) {
				branch = b
				break
			}
		}
		if branch == nil {
			add("lead.branch", "неизвестный филиал — коды в GET /site/v1/dictionaries")
		}
	}

	page := ""
	utm := map[string]string{}
	for k, v := range req.Source {
		s, _ := v.(string)
		if n, ok := v.(json.Number); ok {
			s = n.String()
		}
		s = clean(s)
		lk := strings.ToLower(k)
		if lk == "page" {
			page = s
		} else if strings.HasPrefix(lk, "utm_") && s != "" {
			utm[lk] = cut(s, 200)
		}
	}
	if page == "" {
		add("source.page", "обязательное поле")
	} else if runeLen(page) > 500 {
		add("source.page", "не длиннее 500 символов")
	}
	consentAt, cerr := time.Parse(time.RFC3339, clean(req.ConsentAt))
	if clean(req.ConsentAt) == "" {
		add("consent_at", "обязательное поле")
	} else if cerr != nil {
		add("consent_at", "дата и время ISO 8601 с часовым поясом, например 2026-12-06T14:20:00+05:00")
	}
	if len(errs) > 0 {
		siteValidation(c, errs)
		return
	}

	// Отпечаток запроса для идемпотентности — по разобранным данным, а не по
	// байтам: пробелы и порядок полей в JSON на него не влияют.
	normalized, _ := json.Marshal(map[string]any{
		"contact": map[string]string{"last_name": ct.LastName, "first_name": ct.FirstName, "phone": phone,
			"email": ct.Email, "city": ct.City, "iin": ct.IIN},
		"lead": map[string]string{"kind": ld.Kind, "country": ld.Country, "visa_type": ld.VisaType,
			"vacancy": vacancy, "branch": strconv.Itoa(branch.ID), "comment": ld.Comment,
			"franchise": string(franchiseJSON), "anketa": string(anketaJSON)},
		"page": page, "utm": utm, "consent_at": consentAt.UTC().Format(time.RFC3339),
	})

	in := repositories.SiteLeadInput{
		IdempotencyKey: idem,
		RequestHash:    sha256Hex(string(normalized)),
		LastName:       ct.LastName,
		FirstName:      ct.FirstName,
		Phone:          phone,
		Email:          ct.Email,
		City:           ct.City,
		IIN:            ct.IIN,
		Kind:           ld.Kind,
		VisaType:       ld.VisaType,
		Country:        ld.Country,
		VisaTypeTitle:  siteVisaTypeName(ld.VisaType),
		Comment:        ld.Comment,
		BranchID:       branch.ID,
		Franchise:      franchiseJSON,
		Anketa:         anketa,
		AnketaFields:   anketaFields,
	}
	if fid, ok := settings.Funnels[ld.Kind]; ok && fid > 0 {
		if exists, _ := h.repo.FunnelExists(c.Request.Context(), fid); exists {
			f := fid
			in.FunnelID = &f
		}
	}
	in.Title, in.Description = siteLeadText(in, vacancy, page, utm, consentAt, ld.Franchise)

	res, replay, err := h.repo.CreateLead(c.Request.Context(), in)
	switch {
	case errors.Is(err, repositories.ErrSiteIdempotencyConflict):
		siteError(c, http.StatusConflict, "idempotency_conflict", "Этот Idempotency-Key уже использован с другими данными")
		return
	case err != nil:
		log.Printf("integration=site operation=create_lead status=failed key=%s err=%v", cut(idem, 60), err)
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	log.Printf("integration=site operation=create_lead status=ok lead=%d contact=%d created=%v replay=%v",
		res.LeadID, res.ContactID, res.ContactCreated, replay)
	c.JSON(http.StatusOK, res)
}

// siteLeadText — название и описание лида для менеджера.
func siteLeadText(in repositories.SiteLeadInput, vacancy, page string, utm map[string]string, consentAt time.Time, fr *siteFranchise) (string, string) {
	var title string
	switch in.Kind {
	case "visa":
		title = "Сайт: виза"
		if in.Country != "" {
			title += " — " + in.Country
		}
		if in.VisaTypeTitle != "" {
			title += ", " + strings.ToLower(in.VisaTypeTitle)
		}
	case "vacancy":
		title = "Сайт: вакансия"
		if vacancy != "" {
			title += " — " + vacancy
		}
	case "franchise":
		title = "Сайт: франшиза"
		if fr != nil && (fr.City != "" || fr.Country != "") {
			title += " — " + strings.Trim(strings.Join([]string{fr.City, fr.Country}, ", "), ", ")
		}
	default:
		title = "Сайт: консультация"
	}
	title = cut(title, 250)

	lines := []string{"Заявка с сайта kubvisa.kz", "Тип заявки: " + siteKindName(in.Kind)}
	addLine := func(label, v string) {
		if v != "" {
			lines = append(lines, label+": "+v)
		}
	}
	addLine("Клиент", strings.TrimSpace(in.LastName+" "+in.FirstName))
	addLine("Город", in.City)
	addLine("Почта", in.Email)
	addLine("Страна", in.Country)
	addLine("Тип визы", in.VisaTypeTitle)
	addLine("Вакансия", vacancy)
	if in.Kind == "franchise" && fr != nil {
		lines = append(lines, fr.lines()...)
	}
	addLine("Комментарий клиента", in.Comment)
	addLine("Страница", page)
	if len(utm) > 0 {
		keys := make([]string, 0, len(utm))
		for k := range utm {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+utm[k])
		}
		addLine("UTM", strings.Join(parts, ", "))
	}
	addLine("Согласие на обработку персональных данных", consentAt.In(astana).Format("02.01.2006 15:04")+" (Астана)")
	return title, strings.Join(lines, "\n")
}

// ================================================================ 4.2 поиск

type siteLookupRequest struct {
	Phone string `json:"phone"`
	IIN   string `json:"iin"`
}

// POST /site/v1/contacts/lookup
func (h *SiteIntegrationHandler) Lookup(c *gin.Context) {
	var req siteLookupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		siteError(c, http.StatusBadRequest, "invalid_json", "Тело запроса — не JSON нужного вида")
		return
	}
	var errs []siteFieldError
	phone, ok := sitePhone(req.Phone)
	if clean(req.Phone) == "" {
		errs = append(errs, siteFieldError{"phone", "обязательное поле"})
	} else if !ok {
		errs = append(errs, siteFieldError{"phone", "ожидается +7XXXXXXXXXX"})
	}
	iin := sitePhoneDigits.ReplaceAllString(req.IIN, "")
	if iin != "" && !siteIINRe.MatchString(iin) {
		errs = append(errs, siteFieldError{"iin", "ИИН — 12 цифр"})
	}
	if len(errs) > 0 {
		siteValidation(c, errs)
		return
	}
	res, err := h.repo.Lookup(c.Request.Context(), phone, iin)
	if err != nil {
		log.Printf("integration=site operation=lookup status=failed err=%v", err)
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	out := gin.H{"match": res.Match}
	if res.Match == "found" {
		out["contact_id"] = res.ContactID
	}
	c.JSON(http.StatusOK, out)
}

// ================================================================ 4.3 услуги

// GET /site/v1/contacts/:id/cases
func (h *SiteIntegrationHandler) Cases(c *gin.Context) {
	id, ok := siteContactIDParam(c, "id")
	if !ok || !h.siteContact(c, id) {
		return
	}
	cases, err := h.repo.Cases(c.Request.Context(), id)
	if err != nil {
		log.Printf("integration=site operation=cases status=failed contact=%d err=%v", id, err)
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	c.JSON(http.StatusOK, gin.H{"cases": cases})
}

// GET /site/v1/contacts/{id}/leads — заявки клиента с сайта и их статусы.
func (h *SiteIntegrationHandler) ContactLeads(c *gin.Context) {
	id, ok := siteContactIDParam(c, "id")
	if !ok || !h.siteContact(c, id) {
		return
	}
	leads, err := h.repo.ContactLeads(c.Request.Context(), id)
	if err != nil {
		log.Printf("integration=site operation=contact_leads status=failed contact=%d err=%v", id, err)
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	c.JSON(http.StatusOK, gin.H{"leads": leads})
}

// ================================================================ 4.4 обращения

type siteTicketMessageView struct {
	ID        int64     `json:"id"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type siteTicketView struct {
	TicketID     int                     `json:"ticket_id"`
	SiteTicketID string                  `json:"site_ticket_id"`
	Subject      string                  `json:"subject"`
	Status       string                  `json:"status"`
	CreatedAt    time.Time               `json:"created_at"`
	UpdatedAt    time.Time               `json:"updated_at"`
	Messages     []siteTicketMessageView `json:"messages"`
}

func toSiteTicketView(t *repositories.SiteTicket) siteTicketView {
	v := siteTicketView{TicketID: t.ID, SiteTicketID: t.SiteTicketID, Subject: t.Subject, Status: t.Status,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Messages: []siteTicketMessageView{}}
	for _, m := range t.Messages {
		v.Messages = append(v.Messages, siteTicketMessageView{ID: m.ID, Author: m.Author, Text: m.Text, CreatedAt: m.CreatedAt})
	}
	return v
}

type siteTicketRequest struct {
	ContactID    json.Number `json:"contact_id"`
	SiteTicketID string      `json:"site_ticket_id"`
	Subject      string      `json:"subject"`
	Text         string      `json:"text"`
}

// POST /site/v1/tickets
func (h *SiteIntegrationHandler) CreateTicket(c *gin.Context) {
	var req siteTicketRequest
	dec := json.NewDecoder(c.Request.Body)
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		siteError(c, http.StatusBadRequest, "invalid_json", "Тело запроса — не JSON нужного вида: "+err.Error())
		return
	}
	var errs []siteFieldError
	contactID, cerr := strconv.Atoi(req.ContactID.String())
	if cerr != nil || contactID <= 0 {
		errs = append(errs, siteFieldError{"contact_id", "обязательное поле: номер карточки"})
	}
	req.SiteTicketID, req.Subject, req.Text = clean(req.SiteTicketID), clean(req.Subject), clean(req.Text)
	if req.SiteTicketID == "" {
		errs = append(errs, siteFieldError{"site_ticket_id", "обязательное поле: номер обращения на сайте"})
	} else if runeLen(req.SiteTicketID) > 100 {
		errs = append(errs, siteFieldError{"site_ticket_id", "не длиннее 100 символов"})
	}
	if req.Subject == "" {
		errs = append(errs, siteFieldError{"subject", "обязательное поле"})
	} else if runeLen(req.Subject) > 300 {
		errs = append(errs, siteFieldError{"subject", "не длиннее 300 символов"})
	}
	if req.Text == "" {
		errs = append(errs, siteFieldError{"text", "обязательное поле"})
	} else if runeLen(req.Text) > 10000 {
		errs = append(errs, siteFieldError{"text", "не длиннее 10000 символов"})
	}
	if len(errs) > 0 {
		siteValidation(c, errs)
		return
	}
	if !h.siteContact(c, contactID) {
		return
	}
	t, created, err := h.repo.CreateTicket(c.Request.Context(), contactID, req.SiteTicketID, req.Subject, req.Text)
	switch {
	case errors.Is(err, repositories.ErrSiteIdempotencyConflict):
		siteError(c, http.StatusConflict, "idempotency_conflict", "Обращение с этим site_ticket_id уже создано с другими данными")
		return
	case err != nil:
		log.Printf("integration=site operation=create_ticket status=failed contact=%d err=%v", contactID, err)
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	if created {
		h.notifyTicket(t, "Новое обращение с сайта", req.Text)
	}
	c.JSON(http.StatusOK, gin.H{"ticket_id": t.ID, "status": t.Status})
}

// GET /site/v1/contacts/:id/tickets
func (h *SiteIntegrationHandler) ContactTickets(c *gin.Context) {
	id, ok := siteContactIDParam(c, "id")
	if !ok || !h.siteContact(c, id) {
		return
	}
	list, err := h.repo.ListClientTickets(c.Request.Context(), id)
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	out := make([]siteTicketView, 0, len(list))
	for _, t := range list {
		out = append(out, toSiteTicketView(t))
	}
	c.JSON(http.StatusOK, gin.H{"tickets": out})
}

// POST /site/v1/tickets/:id/messages
func (h *SiteIntegrationHandler) AddTicketMessage(c *gin.Context) {
	id, ok := siteContactIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		siteError(c, http.StatusBadRequest, "invalid_json", "Тело запроса — не JSON нужного вида")
		return
	}
	req.Text = clean(req.Text)
	if req.Text == "" {
		siteValidation(c, []siteFieldError{{"text", "обязательное поле"}})
		return
	}
	if runeLen(req.Text) > 10000 {
		siteValidation(c, []siteFieldError{{"text", "не длиннее 10000 символов"}})
		return
	}
	idem := cut(clean(c.GetHeader("Idempotency-Key")), 200)
	t, err := h.repo.GetTicket(c.Request.Context(), id)
	if errors.Is(err, repositories.ErrSiteNotFound) {
		siteError(c, http.StatusNotFound, "ticket_not_found", "Обращение не найдено")
		return
	}
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	if !h.siteContact(c, t.ContactID) {
		return
	}
	m, err := h.repo.AddClientMessage(c.Request.Context(), id, req.Text, idem)
	switch {
	case errors.Is(err, repositories.ErrSiteIdempotencyConflict):
		siteError(c, http.StatusConflict, "idempotency_conflict", "Этот Idempotency-Key уже использован с другим текстом")
		return
	case errors.Is(err, repositories.ErrSiteNotFound):
		siteError(c, http.StatusNotFound, "ticket_not_found", "Обращение не найдено")
		return
	case err != nil:
		log.Printf("integration=site operation=ticket_message status=failed ticket=%d err=%v", id, err)
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	updated, _ := h.repo.GetTicket(c.Request.Context(), id)
	status := t.Status
	if updated != nil {
		status = updated.Status
	}
	h.notifyTicket(t, "Клиент дополнил обращение с сайта", req.Text)
	c.JSON(http.StatusOK, gin.H{"message_id": m.ID, "ticket_id": id, "status": status})
}

// notifyTicket — сообщение ответственному по карточке в Telegram.
func (h *SiteIntegrationHandler) notifyTicket(t *repositories.SiteTicket, title, text string) {
	if h.notify == nil || t == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		chats, err := h.repo.TicketNotifyChats(ctx, t.ContactID)
		if err != nil || len(chats) == 0 {
			return
		}
		msg := fmt.Sprintf("%s\nКлиент: %s\nТема: %s\n\n%s", title, t.ContactName, t.Subject, cut(text, 500))
		if h.frontendURL != "" {
			msg += fmt.Sprintf("\n\n%s/clients/%d", h.frontendURL, t.ContactID)
		}
		for _, chat := range chats {
			if err := h.notify(chat, msg); err != nil {
				log.Printf("integration=site operation=ticket_notify status=failed err=%v", err)
			}
		}
	}()
}

// ================================================================ 5 события

func parseEventID(s string) (int64, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "evt_")
	if s == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 0
}

// GET /site/v1/events?after=evt_123&limit=100
func (h *SiteIntegrationHandler) Events(c *gin.Context) {
	after, ok := parseEventID(c.Query("after"))
	if !ok {
		siteValidation(c, []siteFieldError{{"after", "номер события вида evt_123"}})
		return
	}
	limit := 100
	if v, err := strconv.Atoi(c.Query("limit")); err == nil && v > 0 && v <= 500 {
		limit = v
	}
	events, err := h.repo.EventsAfter(c.Request.Context(), after, limit)
	if err != nil {
		siteError(c, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка CRM")
		return
	}
	out := make([]json.RawMessage, 0, len(events))
	last := ""
	if after > 0 {
		last = "evt_" + strconv.FormatInt(after, 10)
	}
	for _, e := range events {
		body, err := e.Body()
		if err != nil {
			continue
		}
		out = append(out, body)
		last = e.EventID()
	}
	c.JSON(http.StatusOK, gin.H{"events": out, "last_event_id": last, "has_more": len(events) == limit})
}

// ================================================================ настройки (CRM)

func siteAdmin(c *gin.Context) (int, bool) {
	userID, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin && roleID != authz.RoleManagement {
		forbidden(c, "Настройки интеграции доступны администратору и руководству")
		return 0, false
	}
	return userID, true
}

func randomToken(prefix string, n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// GET /integrations/site/settings
func (h *SiteIntegrationHandler) GetSettings(c *gin.Context) {
	if _, ok := siteAdmin(c); !ok {
		return
	}
	ctx := c.Request.Context()
	s, err := h.repo.LoadSettings(ctx)
	if err != nil {
		internalError(c, "failed to load site settings")
		return
	}
	all, err := h.siteBranches(ctx, &repositories.SiteSettings{})
	if err != nil {
		internalError(c, "failed to load branches")
		return
	}
	funnels, err := h.repo.ActiveFunnels(ctx)
	if err != nil {
		internalError(c, "failed to load funnels")
		return
	}
	branchIDs := s.BranchIDs
	if branchIDs == nil {
		branchIDs = []int{}
	}
	c.JSON(http.StatusOK, gin.H{
		"configured":         s.APIKeyHash != "",
		"api_key_hint":       s.APIKeyHint,
		"webhook_url":        s.WebhookURL,
		"has_webhook_secret": s.WebhookSecret != "",
		"branch_ids":         branchIDs,
		"funnels":            s.Funnels,
		"branches":           all,
		"available_funnels":  funnels,
		"api_base_url":       h.apiBase(c),
		"anketa_api_url":     siteAnketaAPI(s),
		"has_anketa_key":     s.AnketaKey != "",
	})
}

func (h *SiteIntegrationHandler) apiBase(c *gin.Context) string {
	if h.publicAPI != "" {
		return h.publicAPI + "/site/v1"
	}
	scheme := "https"
	if c.Request.TLS == nil && c.GetHeader("X-Forwarded-Proto") == "" && strings.HasPrefix(c.Request.Host, "localhost") {
		scheme = "http"
	}
	return scheme + "://" + c.Request.Host + "/site/v1"
}

type siteSettingsRequest struct {
	WebhookURL *string        `json:"webhook_url"`
	BranchIDs  *[]int         `json:"branch_ids"`
	Funnels    map[string]int `json:"funnels"`
	// AnketaAPIURL, AnketaKey — ссылки на анкету (ключ выдаёт сайт; в ответах
	// CRM не показывается, "" — удалить).
	AnketaAPIURL *string `json:"anketa_api_url"`
	AnketaKey    *string `json:"anketa_key"`
}

// PUT /integrations/site/settings
func (h *SiteIntegrationHandler) SaveSettings(c *gin.Context) {
	userID, ok := siteAdmin(c)
	if !ok {
		return
	}
	var req siteSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	values := map[string]string{}
	if req.WebhookURL != nil {
		u := strings.TrimSpace(*req.WebhookURL)
		if u != "" {
			parsed, err := url.Parse(u)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
				badRequest(c, "Адрес вебхука — полный адрес, например https://kubvisa.kz/api/crm/webhook")
				return
			}
		}
		values[repositories.SiteSettingWebhookURL] = u
	}
	if req.AnketaAPIURL != nil {
		u := strings.TrimSpace(*req.AnketaAPIURL)
		if u != "" {
			parsed, err := url.Parse(u)
			if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
				badRequest(c, "Адрес анкет — полный адрес https, например "+repositories.SiteAnketaAPIDefault)
				return
			}
		}
		values[repositories.SiteSettingAnketaAPIURL] = u
	}
	if req.AnketaKey != nil {
		k := strings.TrimSpace(*req.AnketaKey)
		if len(k) > 500 || strings.ContainsAny(k, " \r\n\t") {
			badRequest(c, "Ключ анкет — одна строка без пробелов")
			return
		}
		values[repositories.SiteSettingAnketaKey] = k
	}
	if req.BranchIDs != nil {
		ids := []int{}
		seen := map[int]bool{}
		for _, id := range *req.BranchIDs {
			if id > 0 && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		raw, _ := json.Marshal(ids)
		values[repositories.SiteSettingBranchIDs] = string(raw)
	}
	if req.Funnels != nil {
		clean := map[string]int{}
		for k, v := range req.Funnels {
			if siteKindName(k) == "" {
				badRequest(c, "Тип заявки: "+siteCodes(siteKinds))
				return
			}
			if v > 0 {
				clean[k] = v
			}
		}
		raw, _ := json.Marshal(clean)
		values[repositories.SiteSettingFunnels] = string(raw)
	}
	if len(values) > 0 {
		if err := h.repo.SaveSettings(c.Request.Context(), values, userID); err != nil {
			internalError(c, "failed to save site settings")
			return
		}
	}
	h.GetSettings(c)
}

// POST /integrations/site/api-key — новый ключ доступа; старый перестаёт
// работать сразу. Ключ показывается один раз, в CRM хранится только хэш.
func (h *SiteIntegrationHandler) RotateAPIKey(c *gin.Context) {
	userID, ok := siteAdmin(c)
	if !ok {
		return
	}
	key, err := randomToken("kubsite_", 24)
	if err != nil {
		internalError(c, "failed to generate key")
		return
	}
	if err := h.repo.SaveSettings(c.Request.Context(), map[string]string{
		repositories.SiteSettingAPIKeyHash: sha256Hex(key),
		repositories.SiteSettingAPIKeyHint: key[:12] + "…" + key[len(key)-4:],
	}, userID); err != nil {
		internalError(c, "failed to save key")
		return
	}
	log.Printf("integration=site operation=rotate_api_key status=ok user=%d", userID)
	c.JSON(http.StatusOK, gin.H{"api_key": key})
}

// DELETE /integrations/site/api-key — отключить доступ сайта.
func (h *SiteIntegrationHandler) RevokeAPIKey(c *gin.Context) {
	userID, ok := siteAdmin(c)
	if !ok {
		return
	}
	if err := h.repo.SaveSettings(c.Request.Context(), map[string]string{
		repositories.SiteSettingAPIKeyHash: "", repositories.SiteSettingAPIKeyHint: "",
	}, userID); err != nil {
		internalError(c, "failed to revoke key")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// POST /integrations/site/webhook-secret — новый секрет подписи событий.
func (h *SiteIntegrationHandler) RotateWebhookSecret(c *gin.Context) {
	userID, ok := siteAdmin(c)
	if !ok {
		return
	}
	secret, err := randomToken("whsec_", 24)
	if err != nil {
		internalError(c, "failed to generate secret")
		return
	}
	if err := h.repo.SaveSettings(c.Request.Context(), map[string]string{
		repositories.SiteSettingWebhookSecret: secret,
	}, userID); err != nil {
		internalError(c, "failed to save secret")
		return
	}
	log.Printf("integration=site operation=rotate_webhook_secret status=ok user=%d", userID)
	c.JSON(http.StatusOK, gin.H{"webhook_secret": secret})
}

// POST /integrations/site/webhook-test — пробное событие ping на адрес вебхука.
func (h *SiteIntegrationHandler) TestWebhook(c *gin.Context) {
	if _, ok := siteAdmin(c); !ok {
		return
	}
	s, err := h.repo.LoadSettings(c.Request.Context())
	if err != nil {
		internalError(c, "failed to load site settings")
		return
	}
	if s.WebhookURL == "" || s.WebhookSecret == "" {
		badRequest(c, "Сначала укажите адрес вебхука и создайте секрет подписи")
		return
	}
	body, _ := json.Marshal(gin.H{"event_id": "evt_ping_" + strconv.FormatInt(time.Now().Unix(), 10),
		"type": "ping", "occurred_at": time.Now().In(astana).Format(time.RFC3339)})
	status, err := h.dispatcher.Send(c.Request.Context(), s.WebhookURL, s.WebhookSecret, "ping", body)
	out := gin.H{"ok": err == nil, "http_status": status}
	if err != nil {
		out["error"] = err.Error()
	}
	c.JSON(http.StatusOK, out)
}

// GET /integrations/site/stage-titles
func (h *SiteIntegrationHandler) GetStageTitles(c *gin.Context) {
	if _, ok := siteAdmin(c); !ok {
		return
	}
	ctx := c.Request.Context()
	list, err := h.repo.StageTitles(ctx)
	if err != nil {
		internalError(c, "failed to load stages")
		return
	}
	caseCodes, err := h.repo.PublicCodes(ctx, "case")
	if err != nil {
		internalError(c, "failed to load public codes")
		return
	}
	leadCodes, err := h.repo.PublicCodes(ctx, "lead")
	if err != nil {
		internalError(c, "failed to load public codes")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list, "case_codes": caseCodes, "lead_codes": leadCodes})
}

// PUT /integrations/site/stage-titles
// {"titles":[{"stage_id":1,"case_code":"docs_collecting","lead_code":""}]}
// Пустой код — подбирается автоматически.
func (h *SiteIntegrationHandler) SaveStageTitles(c *gin.Context) {
	if _, ok := siteAdmin(c); !ok {
		return
	}
	var req struct {
		Titles []struct {
			StageID  int    `json:"stage_id"`
			CaseCode string `json:"case_code"`
			LeadCode string `json:"lead_code"`
		} `json:"titles"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	ctx := c.Request.Context()
	valid := map[string]map[string]bool{"case": {}, "lead": {}}
	for scope := range valid {
		list, err := h.repo.PublicCodes(ctx, scope)
		if err != nil {
			internalError(c, "failed to load public codes")
			return
		}
		for _, v := range list {
			valid[scope][v.Code] = true
		}
	}
	m := map[int]repositories.SiteStageCodes{}
	for _, t := range req.Titles {
		if t.StageID <= 0 {
			continue
		}
		cc, lc := strings.TrimSpace(t.CaseCode), strings.TrimSpace(t.LeadCode)
		if cc != "" && !valid["case"][cc] {
			badRequest(c, "Неизвестный этап визы: "+cc)
			return
		}
		if lc != "" && !valid["lead"][lc] {
			badRequest(c, "Неизвестный статус заявки: "+lc)
			return
		}
		m[t.StageID] = repositories.SiteStageCodes{CaseCode: cc, LeadCode: lc}
	}
	if err := h.repo.SaveStageTitles(ctx, m); err != nil {
		internalError(c, "failed to save stage titles")
		return
	}
	h.GetStageTitles(c)
}

type siteEventLogView struct {
	EventID     string          `json:"event_id"`
	Type        string          `json:"type"`
	ContactID   int             `json:"contact_id,omitempty"`
	OccurredAt  time.Time       `json:"occurred_at"`
	DeliveredAt *time.Time      `json:"delivered_at,omitempty"`
	Attempts    int             `json:"attempts"`
	NextAttempt *time.Time      `json:"next_attempt_at,omitempty"`
	LastError   string          `json:"last_error,omitempty"`
	Payload     json.RawMessage `json:"payload"`
}

// GET /integrations/site/events — журнал событий и их доставки.
func (h *SiteIntegrationHandler) EventLog(c *gin.Context) {
	if _, ok := siteAdmin(c); !ok {
		return
	}
	events, err := h.repo.RecentEvents(c.Request.Context(), 100)
	if err != nil {
		internalError(c, "failed to load events")
		return
	}
	out := make([]siteEventLogView, 0, len(events))
	for _, e := range events {
		out = append(out, siteEventLogView{EventID: e.EventID(), Type: e.Type, ContactID: e.ContactID,
			OccurredAt: e.OccurredAt, DeliveredAt: e.DeliveredAt, Attempts: e.Attempts,
			NextAttempt: e.NextAttempt, LastError: e.LastError, Payload: e.Payload})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// ================================================================ обращения (CRM)

func (h *SiteIntegrationHandler) staffFilter(c *gin.Context) (repositories.SiteTicketFilter, bool) {
	userID, roleID := getUserAndRole(c)
	f := repositories.SiteTicketFilter{}
	switch roleID {
	case authz.RoleSystemAdmin, authz.RoleManagement, authz.RoleControl:
		return f, true
	}
	branch, err := h.repo.UserBranch(c.Request.Context(), userID)
	if err != nil {
		internalError(c, "failed to load user")
		return f, false
	}
	f.Limited, f.OwnerID, f.BranchID = true, userID, branch
	return f, true
}

// GET /site-tickets?status=open&page=1&size=20
func (h *SiteIntegrationHandler) StaffList(c *gin.Context) {
	f, ok := h.staffFilter(c)
	if !ok {
		return
	}
	status := strings.ToLower(strings.TrimSpace(c.Query("status")))
	if status != "" && status != "open" && !validTicketStatus(status) {
		badRequest(c, "status: new, in_progress, answered, closed или open")
		return
	}
	f.Status = status
	page, size := normalizedPageAndSize(c)
	list, total, err := h.repo.ListTicketsForStaff(c.Request.Context(), f, size, offsetFromPage(page, size))
	if err != nil {
		internalError(c, "failed to load tickets")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list, "total": total, "page": page, "size": size})
}

// GET /site-tickets/count — сколько обращений ждут ответа.
func (h *SiteIntegrationHandler) StaffCount(c *gin.Context) {
	f, ok := h.staffFilter(c)
	if !ok {
		return
	}
	n, err := h.repo.CountNewTickets(c.Request.Context(), f)
	if err != nil {
		internalError(c, "failed to count tickets")
		return
	}
	c.JSON(http.StatusOK, gin.H{"new": n})
}

// staffTicket загружает обращение и проверяет доступ к карточке клиента.
func (h *SiteIntegrationHandler) staffTicket(c *gin.Context) (*repositories.SiteTicket, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "invalid ticket id")
		return nil, false
	}
	t, err := h.repo.GetTicket(c.Request.Context(), id)
	if errors.Is(err, repositories.ErrSiteNotFound) {
		notFound(c, NotFoundCode, "Обращение не найдено")
		return nil, false
	}
	if err != nil {
		internalError(c, "failed to load ticket")
		return nil, false
	}
	if !h.canSeeClient(c, t.ContactID) {
		return nil, false
	}
	return t, true
}

func (h *SiteIntegrationHandler) canSeeClient(c *gin.Context, clientID int) bool {
	userID, roleID := getUserAndRole(c)
	client, err := h.clients.GetByIDWithArchiveScope(clientID, userID, roleID, repositories.ArchiveScopeAll)
	if errors.Is(err, services.ErrForbidden) {
		forbidden(c, "Нет доступа к карточке клиента")
		return false
	}
	if err != nil || client == nil {
		notFound(c, ClientNotFoundCode, "Клиент не найден")
		return false
	}
	return true
}

// GET /site-tickets/:id
func (h *SiteIntegrationHandler) StaffGet(c *gin.Context) {
	t, ok := h.staffTicket(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, t)
}

// POST /site-tickets/:id/reply {"text":"…","status":"answered"}
func (h *SiteIntegrationHandler) StaffReply(c *gin.Context) {
	t, ok := h.staffTicket(c)
	if !ok {
		return
	}
	var req struct {
		Text   string `json:"text"`
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	req.Text = clean(req.Text)
	if req.Text == "" {
		badRequest(c, "Напишите ответ")
		return
	}
	if runeLen(req.Text) > 10000 {
		badRequest(c, "Ответ не длиннее 10000 символов")
		return
	}
	req.Status = strings.ToLower(strings.TrimSpace(req.Status))
	if req.Status != "" && !validTicketStatus(req.Status) {
		badRequest(c, "status: new, in_progress, answered или closed")
		return
	}
	userID, _ := getUserAndRole(c)
	if _, err := h.repo.AddStaffReply(c.Request.Context(), t.ID, userID, req.Text, req.Status); err != nil {
		internalError(c, "failed to save reply")
		return
	}
	updated, err := h.repo.GetTicket(c.Request.Context(), t.ID)
	if err != nil {
		internalError(c, "failed to load ticket")
		return
	}
	c.JSON(http.StatusOK, updated)
}

// PATCH /site-tickets/:id {"status":"closed"}
func (h *SiteIntegrationHandler) StaffSetStatus(c *gin.Context) {
	t, ok := h.staffTicket(c)
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	req.Status = strings.ToLower(strings.TrimSpace(req.Status))
	if !validTicketStatus(req.Status) {
		badRequest(c, "status: new, in_progress, answered или closed")
		return
	}
	if err := h.repo.SetTicketStatus(c.Request.Context(), t.ID, req.Status); err != nil {
		internalError(c, "failed to update ticket")
		return
	}
	updated, err := h.repo.GetTicket(c.Request.Context(), t.ID)
	if err != nil {
		internalError(c, "failed to load ticket")
		return
	}
	c.JSON(http.StatusOK, updated)
}

// GET /clients/:id/site-tickets — обращения в карточке клиента.
func (h *SiteIntegrationHandler) ClientTickets(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "invalid client id")
		return
	}
	if !h.canSeeClient(c, id) {
		return
	}
	list, err := h.repo.ListClientTickets(c.Request.Context(), id)
	if err != nil {
		internalError(c, "failed to load tickets")
		return
	}
	linked, _ := h.repo.IsSiteContact(c.Request.Context(), id)
	c.JSON(http.StatusOK, gin.H{"data": list, "site_linked": linked})
}

// GET /site-tickets/requests?q=&page=&size= — заявки с сайта (замечания 13.12.2026).
type siteHideRequest struct {
	IDs []int64 `json:"ids"`
}

// POST /site-tickets/requests/hide и /site-tickets/hide {ids} — убрать из
// раздела заявки или вопросы, удалённые на сайте (22.12.2026). Сам лид и
// переписка остаются в CRM.
func (h *SiteIntegrationHandler) StaffHideRequests(c *gin.Context) { h.staffHide(c, false) }
func (h *SiteIntegrationHandler) StaffHideTickets(c *gin.Context)  { h.staffHide(c, true) }

func (h *SiteIntegrationHandler) staffHide(c *gin.Context, tickets bool) {
	var req siteHideRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		badRequest(c, "Отметьте хотя бы одну запись")
		return
	}
	if len(req.IDs) > 500 {
		badRequest(c, "За раз можно убрать не больше 500 записей")
		return
	}
	userID, _ := getUserAndRole(c)
	var n int64
	var err error
	if tickets {
		n, err = h.repo.HideTickets(c.Request.Context(), req.IDs, userID)
	} else {
		n, err = h.repo.HideLeadRequests(c.Request.Context(), req.IDs, userID)
	}
	if err != nil {
		log.Printf("[site] hide (tickets=%v): %v", tickets, err)
		internalError(c, "Не удалось убрать записи")
		return
	}
	c.JSON(http.StatusOK, gin.H{"hidden": n})
}

func (h *SiteIntegrationHandler) StaffLeadRequests(c *gin.Context) {
	f, ok := h.staffFilter(c)
	if !ok {
		return
	}
	page, size := normalizedPageAndSize(c)
	list, total, err := h.repo.ListLeadRequestsForStaff(c.Request.Context(), f, c.Query("q"), size, offsetFromPage(page, size))
	if err != nil {
		log.Printf("[site] lead requests: %v", err)
		internalError(c, "failed to load site requests")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list, "total": total, "page": page, "size": size})
}
