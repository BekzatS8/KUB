package services

import (
	"encoding/json"
	"fmt"
	"strings"

	"turcompany/internal/docx"
)

// Формы заполнения бланков (замечания 23.12.2026): в окне создания документа
// менеджер отмечает готовые причины и строки акта, пишет свою причину и
// дополнительные документы — в бланк попадают отметки, а не пустые места.

// DocumentReasons — готовые причины бланка. Other — код пункта «иное»: при нём
// открывается поле TextKey со своей причиной.
type DocumentReasons struct {
	Items   []DocumentReason `json:"items"`
	Other   string           `json:"other"`
	TextKey string           `json:"text_key"`
	prefix  string
}

type DocumentReason struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

var refundReasons = newReasons("REFUND", "REFUND_REASON_TEXT",
	"получение отказа в визе по решению Консула",
	"не прошёл (-ла) собеседование с работодателем (учебным заведением)",
	"изменение семейных или жизненных обстоятельств",
	"ухудшение состояния здоровья",
	"форс-мажорные обстоятельства (болезнь, смерть, ЧС и т.д.)",
	"иное",
)

var cancelReasons = newReasons("CANCEL", "CANCEL_OTHER_TEXT",
	"изменение личных планов",
	"временная невозможность продолжить процесс оформления визы",
	"изменение дат предполагаемой поездки",
	"изменение цели поездки",
	"отсутствие возможности явиться в назначенную дату",
	"изменение семейных обстоятельств",
	"изменение финансовых обстоятельств",
	"отказ от дальнейшего оформления визы",
	"иные причины",
)

// handoverDocuments — постоянные строки 1–10 акта приёма-передачи.
var handoverDocuments = []string{
	"Консультация", "Проверка документов", "Анкета на визу", "Бронь отеля", "Бронь авиабилетов",
	"Маршрутный лист", "Приглашение", "Страховой полис", "Переводы, нотариальные копии", "Сопроводительные письма",
}

// maxExtraHandoverDocuments — сколько своих строк можно дописать в акт
// (строки 11–20 бланка; незанятые из документа убираются).
const maxExtraHandoverDocuments = 10

const (
	markOn  = "☑"
	markOff = "☐"
)

// newReasons — последняя причина всегда «иное».
func newReasons(prefix, textKey string, labels ...string) *DocumentReasons {
	r := &DocumentReasons{TextKey: textKey, prefix: prefix}
	for i, l := range labels {
		r.Items = append(r.Items, DocumentReason{Code: fmt.Sprintf("R%d", i+1), Label: l})
	}
	r.Other = r.Items[len(r.Items)-1].Code
	return r
}

func (r *DocumentReasons) key(code string) string { return r.prefix + "_" + code }

func withReasons(spec DocumentTypeSpec, r *DocumentReasons) DocumentTypeSpec {
	spec.Reasons = r
	return spec
}

func withChecklist(spec DocumentTypeSpec, items []string) DocumentTypeSpec {
	spec.Checklist = items
	return spec
}

// formPlaceholderKeys — поля бланка, которые заполняет сама форма.
func formPlaceholderKeys() []string {
	keys := []string{"REFUND_REASON_HINT"}
	for _, r := range []*DocumentReasons{refundReasons, cancelReasons} {
		for _, it := range r.Items {
			keys = append(keys, r.key(it.Code))
		}
	}
	for i := 1; i <= len(handoverDocuments)+maxExtraHandoverDocuments; i++ {
		keys = append(keys, fmt.Sprintf("DOCS_YES_%d", i), fmt.Sprintf("DOCS_NO_%d", i))
		if i > len(handoverDocuments) {
			keys = append(keys, fmt.Sprintf("DOC_ITEM_%d", i))
		}
	}
	return keys
}

// keepFormForBlank оставляет форму загруженному из настроек бланку, только
// если в нём есть места под отметки; иначе отмечать было бы нечего.
func keepFormForBlank(spec *DocumentTypeSpec, keys []string) {
	has := make(map[string]bool, len(keys))
	for _, k := range keys {
		has[k] = true
	}
	if spec.Reasons != nil {
		for _, it := range spec.Reasons.Items {
			if !has[spec.Reasons.key(it.Code)] {
				spec.Reasons = nil
				break
			}
		}
	}
	if spec.Reasons != nil && has[spec.Reasons.TextKey] {
		spec.AskKeys = append(spec.AskKeys, spec.Reasons.TextKey)
	}
	if len(spec.Checklist) > 0 && !has["DOCS_YES_1"] {
		spec.Checklist = nil
	}
}

// applyHandoverMarks — отметки «Да / Нет» и свои строки акта. DOCS_PRESENT —
// номера отмеченных строк, DOCS_EXTRA — названия дописанных документов.
// Ничего не выбрано — квадратики пустые, их отмечают от руки.
func applyHandoverMarks(extra, ph map[string]string) {
	selected := parseIntSelectionList(extra["DOCS_PRESENT"])
	var extras []string
	_ = json.Unmarshal([]byte(extra["DOCS_EXTRA"]), &extras)
	names := extras[:0:0]
	for _, n := range extras {
		if n = strings.TrimSpace(n); n != "" && len(names) < maxExtraHandoverDocuments {
			names = append(names, n)
		}
	}
	filled := len(selected) > 0 || len(names) > 0
	base := len(handoverDocuments)
	for i := 1; i <= base+maxExtraHandoverDocuments; i++ {
		yes, no := markOff, markOff
		if i > base {
			item := fmt.Sprintf("DOC_ITEM_%d", i)
			if i-base > len(names) {
				ph[item] = docx.RemoveRow
			} else {
				ph[item] = names[i-base-1]
				yes = markOn
			}
		} else if _, ok := selected[i]; ok {
			yes = markOn
		} else if filled {
			no = markOn
		}
		ph[fmt.Sprintf("DOCS_YES_%d", i)] = yes
		ph[fmt.Sprintf("DOCS_NO_%d", i)] = no
	}
}

// finishReasonText решает судьбу строк под свою причину после того, как пустые
// поля стали чертой (fillHandwrittenBlanks): выбраны только готовые причины —
// лишних черт и подписи «(указать причину)» в документе быть не должно.
func finishReasonText(docType string, ph map[string]string) {
	var r *DocumentReasons
	switch docType {
	case "refund_application":
		r = refundReasons
	case "cancel_appointment":
		r = cancelReasons
	default:
		return
	}
	chosen := false
	for _, it := range r.Items {
		chosen = chosen || ph[r.key(it.Code)] == markOn
	}
	other := ph[r.key(r.Other)] == markOn
	written := !strings.HasPrefix(ph[r.TextKey], "____")
	line := r.TextKey + "__LINE"
	ph["REFUND_REASON_HINT"] = "(указать причину)"

	if docType == "refund_application" {
		// строки под причину в бланке уже с чертой — печатаем их пустыми
		switch {
		case chosen && !other:
			ph[r.TextKey], ph[line], ph["REFUND_REASON_HINT"] = docx.RemoveParagraph, docx.RemoveParagraph, docx.RemoveParagraph
		case written:
			ph[line] = docx.RemoveParagraph
		default:
			ph[r.TextKey], ph[line] = "", ""
		}
		return
	}
	if chosen && !other {
		ph[r.TextKey] = ""
	}
	if (chosen && !other) || written {
		ph[line] = docx.RemoveParagraph
	}
}

// multilineKeys — поля, где менеджер пишет в несколько строк: перенос строки
// должен остаться переносом и в документе.
var multilineKeys = []string{"REFUND_REASON_TEXT", "CANCEL_OTHER_TEXT", "DESTINATION_PLACE", "PAUSE_REASON_TEXT"}

func applyMultilineFields(ph map[string]string) {
	for _, k := range multilineKeys {
		if v := strings.TrimSpace(ph[k]); v != "" {
			ph[k] = strings.ReplaceAll(strings.ReplaceAll(v, "\r\n", "\n"), "\n", docx.LineBreak)
		}
	}
}
