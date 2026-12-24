package services

import (
	"sort"
	"sync"
)

type DocumentFormat string

const (
	DocumentFormatDOCX DocumentFormat = "docx"
	DocumentFormatXLSX DocumentFormat = "xlsx"
)

type FieldScope string

const (
	FieldScopeClient FieldScope = "client"
	FieldScopeDeal   FieldScope = "deal"
	FieldScopeExtra  FieldScope = "extra"
)

type DocumentFieldRequirement struct {
	Key      string     `json:"key"`
	Scope    FieldScope `json:"scope"`
	Required bool       `json:"required"`
}

type DocumentTypeSpec struct {
	DocType        string                     `json:"doc_type"`
	TitleRU        string                     `json:"title_ru"`
	Format         DocumentFormat             `json:"format"`
	TemplateFile   string                     `json:"template_file"`
	LegalTemplate  string                     `json:"legal_template_file,omitempty"`
	RequiredFields []DocumentFieldRequirement `json:"required_fields"`
	ExtraKeys      []ExtraKeySpec             `json:"extra_keys"`
	ExampleExtra   map[string]string          `json:"example_extra"`
	Placeholders   []string                   `json:"placeholders"`
	// Departments — отделы, которым доступен шаблон. Приходит не из реестра, а
	// из таблицы document_template_departments: раскладку настраивает админ.
	Departments []string `json:"departments"`
	// Uploaded — бланк загружен из настроек (новый или заменяет встроенный).
	Uploaded bool `json:"uploaded"`
	// Custom — шаблона нет в коде, он целиком добавлен из настроек.
	Custom bool `json:"custom"`
	// Hidden — шаблон убран из списков (старые документы по нему открываются).
	Hidden bool `json:"hidden,omitempty"`
	// AskKeys — поля загруженного бланка, которых CRM не знает: их менеджер
	// вводит в окне создания документа.
	AskKeys []string `json:"ask_keys,omitempty"`
	// Reasons — готовые причины, которые отмечают галочками; Checklist — строки
	// таблицы с отметкой «Да / Нет» (см. document_forms.go).
	Reasons   *DocumentReasons `json:"reasons,omitempty"`
	Checklist []string         `json:"checklist,omitempty"`
}

type ExtraKeySpec struct {
	Key            string `json:"key"`
	Optional       bool   `json:"optional"`
	FallbackToDeal bool   `json:"fallback_to_deal"`
}

var documentTypeRegistry = map[string]DocumentTypeSpec{
	// Шаблоны обновлены 16.07.2026: старые бланки заменены новой редакцией
	// (ТОО «UKABY», подписант — директор по Уставу). Удалены типы, которых нет
	// в новой редакции: contract_ukaby_visa, contract_free_ru, visa_questionnaire,
	// addendum_korea. Добавлен power_of_attorney_application. АВР переведён с
	// XLSX на DOCX.
	//
	// Поля, которые нельзя вывести из карточки клиента и сделки (срок паузы,
	// дата записи в консульство, дата основного договора), объявлены в ExtraKeys —
	// менеджер вводит их в диалоге генерации.
	//
	// 14.12.2026 бланки заменены редакцией отделов продаж и сопровождения
	// (архив CRM.zip). Добавлены договор 25% ×4, заявление об оплате третьим
	// лицом и расписка о получении и возврате денег для справки. Поля, которые
	// менеджер вводит сам, перечислены через ask(...): окно создания документа
	// показывает их. Пустое поле печатается чертой — его дописывают от руки.

	// ── Договоры (двуязычные, рус/каз) ──
	"contract_paid_50_50_ru":    mkDocxWithLegal("contract_paid_50_50_ru", "Договор 50% + 50%", "contract_paid_50_50_ru.docx", "contract_paid_50_50_ru.docx", baseRequired(), extraKeys(optionalDealFallback("PREPAYMENT_NUM"), optionalDealFallback("PREPAYMENT_WORDS"), optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), map[string]string{"PREPAYMENT_NUM": "225000", "PREPAYMENT_WORDS": "Двести двадцать пять тысяч"}),
	"contract_paid_full_ru":     mkDocxWithLegal("contract_paid_full_ru", "Договор 100%", "contract_paid_full_ru.docx", "contract_paid_full_ru.docx", baseRequired(), extraKeys(optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), nil),
	"contract_ukaby_30_35_35":   mkDocxWithLegal("contract_ukaby_30_35_35", "Договор 30% + 35% + 35%", "contract_ukaby_30_35_35.docx", "contract_ukaby_30_35_35.docx", baseRequired(), extraKeys(optionalDealFallback("PREPAYMENT_NUM"), optionalDealFallback("PREPAYMENT_WORDS"), optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT"), optional("PAYMENT_35_DAY15"), optional("PAYMENT_35_DAY30")), map[string]string{"CONTRACT_NUMBER": "KUB-000001"}),
	"contract_paid_25x4":        mkDocxWithLegal("contract_paid_25x4", "Договор 25% + 25% + 25% + 25%", "contract_paid_25x4.docx", "contract_paid_25x4.docx", baseRequired(), extraKeys(optionalDealFallback("PREPAYMENT_NUM"), optionalDealFallback("PREPAYMENT_WORDS"), optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), nil),
	"contract_language_courses": ask(mkDocxWithLegal("contract_language_courses", "Договор на обучение", "contract_language_courses.docx", "contract_language_courses.docx", baseRequired(), extraKeys(optional("COURSE_NAME"), optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), map[string]string{"COURSE_NAME": "General English"}), "COURSE_LANGUAGE", "COURSE_NAME", "COURSE_HOURS", "COURSE_MONTHS", "COURSE_GROUP_SIZE", "COURSE_NOTICE_HOURS"),

	// ── Допсоглашения ──
	// MAIN_CONTRACT_* — реквизиты основного договора; при пустом значении
	// подтягиваются из сделки (см. applyPlaceholderAliases).
	"addendum_c01_extension": mkDocx("addendum_c01_extension", "Доп. соглашение С-01 (продление сроков)", "addendum_c01_extension.docx", baseRequired(), extraKeys(optionalDealFallback("MAIN_CONTRACT_NUMBER"), optionalDealFallback("MAIN_CONTRACT_DATE_TEXT"), optional("ADDENDUM_NUMBER"), optional("ADDENDUM_DATE_TEXT"), optional("EXTENSION_MONTHS"), optional("TOTAL_MONTHS")), map[string]string{"ADDENDUM_NUMBER": "С-01", "EXTENSION_MONTHS": "12", "TOTAL_MONTHS": "30"}),
	"addendum_k01_korea":     mkDocx("addendum_k01_korea", "Доп. соглашение К-01 (Корея)", "addendum_k01_korea.docx", baseRequired(), extraKeys(optionalDealFallback("MAIN_CONTRACT_NUMBER"), optionalDealFallback("MAIN_CONTRACT_DATE_TEXT"), optional("ADDENDUM_NUMBER"), optional("ADDENDUM_DATE_TEXT"), optional("KOREA_ADDITIONAL_PAYMENT"), optional("KOREA_ADDITIONAL_PAYMENT_TEXT"), optional("KOREA_BASE_PAYMENT"), optional("KOREA_BASE_PAYMENT_TEXT")), map[string]string{"ADDENDUM_NUMBER": "К-01", "KOREA_ADDITIONAL_PAYMENT": "1 600 000.00", "KOREA_BASE_PAYMENT": "500 000.00"}),

	// ── Расписки ──
	"receipt_refund_full":    ask(mkDocx("receipt_refund_full", "Расписка о получении полного возврата", "receipt_refund_full.docx", baseRequired(), extraKeys(optionalDealFallback("REFUND_AMOUNT_NUM"), optionalDealFallback("REFUND_AMOUNT_TEXT")), map[string]string{"REFUND_AMOUNT_NUM": "100000", "REFUND_AMOUNT_TEXT": "Сто тысяч тенге"}), "REFUND_AMOUNT_NUM"),
	"receipt_refund_partial": ask(mkDocx("receipt_refund_partial", "Расписка на частичный возврат", "receipt_refund_partial.docx", baseRequired(), extraKeys(optionalDealFallback("REFUND_AMOUNT_NUM"), optionalDealFallback("REFUND_AMOUNT_TEXT")), map[string]string{"REFUND_AMOUNT_NUM": "50000", "REFUND_AMOUNT_TEXT": "Пятьдесят тысяч тенге"}), "REFUND_AMOUNT_NUM"),
	// Клиент получает наличные для справки о деньгах и обязуется вернуть их к сроку.
	"receipt_cash_loan": ask(mkDocx("receipt_cash_loan", "Расписка о получении и возврате денег (справка)", "receipt_cash_loan.docx", baseRequired(), nil, nil), "LENDER_FULL_NAME", "LENDER_IIN", "CASH_AMOUNT_NUM", "RETURN_DATE_TEXT", "RETURN_HOUR", "RETURN_MINUTE"),

	// ── Заявления ──
	"refund_application": withReasons(ask(mkDocx("refund_application", "Заявление на возврат", "refund_application.docx", baseRequired(), extraKeys(mandatory("reason_code"), optional("reason_codes"), optional("REFUND_REASON_TEXT"), optionalDealFallback("REFUND_AMOUNT_NUM"), optionalDealFallback("REFUND_AMOUNT_TEXT")), map[string]string{"reason_code": "R1", "reason_codes": "[\"R1\",\"R4\"]", "REFUND_REASON_TEXT": "Отказ в визе"}), "REFUND_REASON_TEXT"), refundReasons),
	// PAUSE_DAYS / PAUSE_DAYS_TEXT и даты паузы менеджер вводит руками —
	// из карточки клиента их не вывести.
	"pause_application":    ask(mkDocx("pause_application", "Заявление на паузу", "pause_application.docx", baseRequired(), extraKeys(optional("reason_code"), optional("PAUSE_REASON_TEXT"), optional("PAUSE_FROM_DATE"), optional("PAUSE_TO_DATE"), optional("PAUSE_DAYS"), optional("PAUSE_DAYS_TEXT"), optional("PAUSE_START_DATE_TEXT"), optional("PAUSE_END_DATE_TEXT")), map[string]string{"reason_code": "R1", "PAUSE_REASON_TEXT": "По семейным обстоятельствам", "PAUSE_DAYS": "30", "PAUSE_DAYS_TEXT": "тридцать", "PAUSE_START_DATE_TEXT": "«01» августа 2026 года", "PAUSE_END_DATE_TEXT": "«30» августа 2026 года"}), "PAUSE_DAYS", "PAUSE_START_DATE_TEXT", "PAUSE_END_DATE_TEXT", "PAUSE_REASON_TEXT"),
	"termination_transfer": ask(mkDocx("termination_transfer", "Заявление на расторжение и перенос", "termination_transfer.docx", baseRequired(), extraKeys(optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), nil), "TRANSFER_AMOUNT_NUM"),
	"termination_waiver":   mkDocx("termination_waiver", "Заявление на расторжение", "termination_waiver.docx", baseRequired(), extraKeys(optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), nil),
	// APPOINTMENT_DATE_TEXT — дата записи в консульство, вводится руками.
	"cancel_appointment":            withReasons(ask(mkDocx("cancel_appointment", "Заявление об отмене записи", "cancel_appointment.docx", baseRequired(), extraKeys(mandatory("reason_code"), optional("reason_codes"), optional("CANCEL_REASON_TEXT"), optional("DESTINATION_PLACE"), optional("APPOINTMENT_DATE_TEXT"), optional("CANCEL_OTHER_TEXT")), map[string]string{"reason_code": "R1", "reason_codes": "[\"R1\",\"R4\"]", "DESTINATION_PLACE": "Консульство Республики Корея", "APPOINTMENT_DATE_TEXT": "«20» августа 2026 года"}), "APPOINTMENT_DATE_TEXT", "DESTINATION_PLACE", "CANCEL_OTHER_TEXT"), cancelReasons),
	"power_of_attorney_application": mkDocx("power_of_attorney_application", "Заявление на подачу по доверенности", "power_of_attorney_application.docx", baseRequired(), extraKeys(optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), nil),
	// Оплата за клиента третьим лицом: данные плательщика и сумму вводит менеджер.
	"third_party_payment": ask(mkDocx("third_party_payment", "Заявление на оплату третьим лицом за клиента", "third_party_payment.docx", baseRequired(), extraKeys(optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), nil), "PAYER_FULL_NAME", "PAYER_IIN", "PAYER_ID_NUMBER", "PAYER_ID_ISSUED_BY", "PAYER_ADDRESS", "PAYER_PHONE", "PAYMENT_AMOUNT_NUM"),

	// ── Акты ──
	"documents_handover_act": withChecklist(mkDocx("documents_handover_act", "Акт приёма-передачи документов", "documents_handover_act.docx", baseRequired(), extraKeys(optional("ACT_NUMBER"), optional("DOCS_PRESENT"), optional("DOCS_EXTRA"), optionalDealFallback("CONTRACT_NUMBER"), optionalDealFallback("CONTRACT_DATE_TEXT")), map[string]string{"ACT_NUMBER": "АКТ-000001"}), handoverDocuments),
	// АВР с 16.07.2026 — DOCX, а не XLSX (новая редакция бланка).
	"avr_kub_group": mkDocx("avr_kub_group", "АВР", "avr_kub_group.docx", baseRequired(), extraKeys(optionalDealFallback("CONTRACT_NUMBER")), nil),
}

func mkDocx(t, title, tpl string, req []DocumentFieldRequirement, extra []ExtraKeySpec, ex map[string]string) DocumentTypeSpec {
	if extra == nil {
		extra = []ExtraKeySpec{}
	}
	if ex == nil {
		ex = map[string]string{}
	}
	return DocumentTypeSpec{DocType: t, TitleRU: title, Format: DocumentFormatDOCX, TemplateFile: tpl, RequiredFields: req, ExtraKeys: extra, ExampleExtra: ex, Placeholders: []string{}}
}

// ask — поля, которые менеджер вводит сам в окне создания документа.
func ask(spec DocumentTypeSpec, keys ...string) DocumentTypeSpec {
	spec.AskKeys = keys
	return spec
}

func mkDocxWithLegal(t, title, tpl, legalTpl string, req []DocumentFieldRequirement, extra []ExtraKeySpec, ex map[string]string) DocumentTypeSpec {
	spec := mkDocx(t, title, tpl, req, extra, ex)
	spec.LegalTemplate = legalTpl
	return spec
}

func mkXlsx(t, title, tpl string, req []DocumentFieldRequirement, extra []ExtraKeySpec, ex map[string]string) DocumentTypeSpec {
	if extra == nil {
		extra = []ExtraKeySpec{}
	}
	if ex == nil {
		ex = map[string]string{}
	}
	return DocumentTypeSpec{DocType: t, TitleRU: title, Format: DocumentFormatXLSX, TemplateFile: tpl, RequiredFields: req, ExtraKeys: extra, ExampleExtra: ex, Placeholders: []string{}}
}

func baseRequired() []DocumentFieldRequirement {
	return []DocumentFieldRequirement{{Key: "full_name", Scope: FieldScopeClient, Required: true}, {Key: "iin_or_bin", Scope: FieldScopeClient, Required: true}, {Key: "address", Scope: FieldScopeClient, Required: true}, {Key: "phone", Scope: FieldScopeClient, Required: true}, {Key: "contract_number", Scope: FieldScopeDeal, Required: true}}
}

func consentRequired() []DocumentFieldRequirement {
	r := append([]DocumentFieldRequirement{}, baseRequired()...)
	return append(r, DocumentFieldRequirement{Key: "id_number", Scope: FieldScopeClient, Required: true}, DocumentFieldRequirement{Key: "passport_number", Scope: FieldScopeClient, Required: true})
}

func extraKeys(values ...ExtraKeySpec) []ExtraKeySpec { return values }
func mandatory(key string) ExtraKeySpec {
	return ExtraKeySpec{Key: key, Optional: false, FallbackToDeal: false}
}
func optional(key string) ExtraKeySpec {
	return ExtraKeySpec{Key: key, Optional: true, FallbackToDeal: false}
}
func optionalDealFallback(key string) ExtraKeySpec {
	return ExtraKeySpec{Key: key, Optional: true, FallbackToDeal: true}
}

// Шаблоны из настроек (замечания 13.12.2026): загруженный бланк заменяет
// встроенный или добавляет новый тип; встроенный можно скрыть. Слой поверх
// реестра из кода, обновляется при запуске и после каждого изменения.
var (
	templateOverlayMu sync.RWMutex
	templateOverlay   = map[string]DocumentTypeSpec{}
	templateHidden    = map[string]bool{}
)

func setTemplateOverlay(specs map[string]DocumentTypeSpec, hidden map[string]bool) {
	templateOverlayMu.Lock()
	defer templateOverlayMu.Unlock()
	templateOverlay = specs
	templateHidden = hidden
}

// allDocumentTypeSpecs — реестр с учётом настроек, включая скрытые шаблоны.
func allDocumentTypeSpecs() []DocumentTypeSpec {
	templateOverlayMu.RLock()
	defer templateOverlayMu.RUnlock()
	items := make([]DocumentTypeSpec, 0, len(documentTypeRegistry)+len(templateOverlay))
	for code, spec := range documentTypeRegistry {
		if o, ok := templateOverlay[code]; ok {
			spec = o
		}
		spec.Hidden = templateHidden[code]
		items = append(items, spec)
	}
	for code, spec := range templateOverlay {
		if _, builtin := documentTypeRegistry[code]; builtin {
			continue
		}
		spec.Hidden = templateHidden[code]
		items = append(items, spec)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].DocType < items[j].DocType })
	return items
}

// ListDocumentTypeSpecs — шаблоны, по которым можно создавать документы
// (скрытые в настройках не входят).
func ListDocumentTypeSpecs() []DocumentTypeSpec {
	all := allDocumentTypeSpecs()
	items := make([]DocumentTypeSpec, 0, len(all))
	for _, spec := range all {
		if !spec.Hidden {
			items = append(items, spec)
		}
	}
	return items
}

func GetDocumentTypeSpec(docType string) (DocumentTypeSpec, bool) {
	code := normalizeDocType(docType)
	templateOverlayMu.RLock()
	o, ok := templateOverlay[code]
	hidden := templateHidden[code]
	templateOverlayMu.RUnlock()
	if ok {
		o.Hidden = hidden
		return o, true
	}
	spec, ok := documentTypeRegistry[code]
	spec.Hidden = hidden
	return spec, ok
}

// builtinDocumentTypeSpec — шаблон из кода без учёта настроек.
func builtinDocumentTypeSpec(code string) (DocumentTypeSpec, bool) {
	spec, ok := documentTypeRegistry[code]
	return spec, ok
}
