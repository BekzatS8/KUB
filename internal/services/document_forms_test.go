package services

import (
	"archive/zip"
	"bytes"
	"html"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"turcompany/internal/docx"
	"turcompany/internal/models"
)

var (
	docParagraphRE = regexp.MustCompile(`(?s)<w:p(?:\s[^>]*[^/>])?>(.*?)</w:p>`)
	docTextRE      = regexp.MustCompile(`(?s)<w:t(?:\s[^>]*)?>(.*?)</w:t>|(<w:br\b)`)
)

// renderForm заполняет встроенный бланк так же, как при создании документа, и
// отдаёт его текст: абзац — строка.
func renderForm(t *testing.T, docType string, extra map[string]string) string {
	t.Helper()
	client := &models.Client{ID: 3, ClientType: models.ClientTypeIndividual, LastName: "Тестов", FirstName: "Арман", IIN: "900102300123", Phone: "+77001234567", Address: "г. Шымкент"}
	deal := &models.Deals{ID: 4, ClientID: 3, Amount: 1000000, Currency: "KZT", CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	gen := docx.NewDocxGenerator(t.TempDir(), "../../assets/templates/docx", false, "")
	tpl := documentTypeRegistry[docType].TemplateFile
	merged := mergeExtra(buildDealExtraFallback(deal), extra)
	ph := buildClientPlaceholders(client, deal, merged, time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	applyReasonCheckboxes(docType, merged, ph)
	applyUKABYPlaceholders(docType, ph)
	applyManualFieldPlaceholders(ph)
	applyMultilineFields(ph)
	keys, err := gen.TemplatePlaceholderKeys(tpl)
	if err != nil {
		t.Fatal(err)
	}
	fillHandwrittenBlanks(ph, keys)
	finishReasonText(docType, ph)
	data, err := gen.RenderDocxToBytes(tpl, ph)
	if err != nil {
		t.Fatal(err)
	}
	return docxText(t, data)
}

func docxText(t *testing.T, data []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	xml, _ := io.ReadAll(f)
	var out strings.Builder
	for _, p := range docParagraphRE.FindAllSubmatch(xml, -1) {
		for _, m := range docTextRE.FindAllSubmatch(p[1], -1) {
			if len(m[2]) > 0 {
				out.WriteString("\n")
			}
			out.WriteString(html.UnescapeString(string(m[1])))
		}
		out.WriteString("\n")
	}
	return out.String()
}

func mustHave(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("нет %q в документе:\n%s", p, text)
		}
	}
}

func mustNotHave(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(text, p) {
			t.Errorf("лишнее %q в документе:\n%s", p, text)
		}
	}
}

func TestHandoverActForm(t *testing.T) {
	text := renderForm(t, "documents_handover_act", map[string]string{"DOCS_PRESENT": "[1,4]", "DOCS_EXTRA": `["Справка, 2 экз.", "", "Фото 3x4"]`})
	mustHave(t, text,
		"Консультация\n☑ Да       ☐ Нет", "Проверка документов\n☐ Да       ☑ Нет", "Бронь отеля\n☑ Да       ☐ Нет",
		"11.\nСправка, 2 экз.\n☑ Да", "12.\nФото 3x4\n☑ Да")
	mustNotHave(t, text, "13.\n", "+", "\uE000")

	// без отметок — пустые квадратики для ручки, лишних строк нет
	text = renderForm(t, "documents_handover_act", nil)
	mustHave(t, text, "10.\nСопроводительные письма\n☐ Да       ☐ Нет")
	mustNotHave(t, text, "☑", "11.\n", "\uE000")
}

func TestRefundReasonForm(t *testing.T) {
	text := renderForm(t, "refund_application", map[string]string{"reason_codes": `["R1","R4"]`})
	mustHave(t, text, "☑ получение отказа в визе", "☑ ухудшение состояния здоровья", "☐ иное:", "☐ форс-мажорные")
	mustNotHave(t, text, "(указать причину)", "\uE000")

	text = renderForm(t, "refund_application", map[string]string{"reason_codes": `["R6"]`, "REFUND_REASON_TEXT": "Передумал ехать.\nПрошу вернуть деньги."})
	mustHave(t, text, "☑ иное:\nПередумал ехать.\nПрошу вернуть деньги.\n", "(указать причину)", "☐ получение отказа")
	mustNotHave(t, text, "\uE000")

	text = renderForm(t, "refund_application", nil)
	mustHave(t, text, "☐ получение отказа", "☐ иное:", "(указать причину)")
	mustNotHave(t, text, "☑", "\uE000")
}

func TestCancelAppointmentForm(t *testing.T) {
	base := map[string]string{"APPOINTMENT_DATE_TEXT": "2026-12-30", "DESTINATION_PLACE": "Консульство Кореи\nг. Алматы"}
	base["reason_codes"] = `["R2"]`
	text := renderForm(t, "cancel_appointment", base)
	mustHave(t, text, "Консульство Кореи\nг. Алматы,", "«30» декабря 2026 года", "☑ временная невозможность", "☐ изменение личных планов", "☐ иные причины: \n")
	mustNotHave(t, text, "иные причины: _", "\uE000")

	// своя причина без галочки «иное» — отмечаем сами
	delete(base, "reason_codes")
	base["CANCEL_OTHER_TEXT"] = "болезнь"
	text = renderForm(t, "cancel_appointment", base)
	mustHave(t, text, "☑ иные причины: болезнь")
	mustNotHave(t, text, "\uE000")
}

// Подписи формы и бланка не должны разойтись.
func TestFormLabelsMatchBlanks(t *testing.T) {
	for docType, spec := range documentTypeRegistry {
		if spec.Reasons == nil && spec.Checklist == nil {
			continue
		}
		text := renderForm(t, docType, nil)
		for _, l := range spec.Checklist {
			mustHave(t, text, l)
		}
		if spec.Reasons != nil {
			for _, it := range spec.Reasons.Items {
				mustHave(t, text, "☐ "+it.Label)
			}
		}
	}
}

func TestUploadedBlankKeepsFormOnlyWithMarks(t *testing.T) {
	spec := documentTypeRegistry["refund_application"]
	spec.AskKeys = nil
	keepFormForBlank(&spec, []string{"REFUND_REASON_TEXT"})
	if spec.Reasons != nil {
		t.Fatal("в бланке нет мест под отметки — причины показывать незачем")
	}
	spec = documentTypeRegistry["refund_application"]
	spec.AskKeys = nil
	keepFormForBlank(&spec, append(formPlaceholderKeys(), "REFUND_REASON_TEXT"))
	if spec.Reasons == nil || len(spec.AskKeys) != 1 {
		t.Fatalf("форма должна остаться: %+v", spec.AskKeys)
	}
}

// Предпросмотр: пустые квадратики, одна строка-образец для своего документа.
func TestPreviewOfForms(t *testing.T) {
	gen := docx.NewDocxGenerator(t.TempDir(), "../../assets/templates/docx", false, "")
	svc := &DocumentService{DocxGen: gen}
	for docType, want := range map[string][]string{
		"documents_handover_act": {"☐ Да       ☐ Нет", "11.\nдополнительный документ"},
		"refund_application":     {"☐ получение отказа", "☐ иное:", "(указать причину)"},
		"cancel_appointment":     {"☐ изменение личных планов", "☐ иные причины: "},
	} {
		data, _, err := svc.PreviewTemplate(docType)
		if err != nil {
			t.Fatal(err)
		}
		text := docxText(t, data)
		mustHave(t, text, want...)
		mustNotHave(t, text, "☑", "12.\n", "\uE000", "{{", "CANCEL_R", "REFUND_R")
	}
}
