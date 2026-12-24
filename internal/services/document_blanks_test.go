package services

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"turcompany/internal/docx"
	"turcompany/internal/models"
)

var leftoverPlaceholderRE = regexp.MustCompile(`\{\{[A-Z0-9_]+\}\}`)

// Бланки 14.12.2026: каждый встроенный клиентский шаблон заполняется целиком —
// поля из клиента и сделки, ручные поля пустые и печатаются чертой.
func TestBuiltinClientBlanksRenderCompletely(t *testing.T) {
	client := &models.Client{ID: 3, ClientType: models.ClientTypeIndividual, LastName: "Тестов", FirstName: "Арман", MiddleName: "Серикович",
		IIN: "900102300123", Phone: "+77001234567", Address: "г. Шымкент"}
	deal := &models.Deals{ID: 4, ClientID: 3, Amount: 1000000, Currency: "KZT", CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	gen := docx.NewDocxGenerator(t.TempDir(), "../../assets/templates/docx", false, "")
	gen.SetStrictPlaceholders(true)
	for docType, spec := range documentTypeRegistry {
		extra := buildDealExtraFallback(deal)
		ph := buildClientPlaceholders(client, deal, extra, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
		applyReasonCheckboxes(docType, extra, ph)
		applyUKABYPlaceholders(docType, ph)
		applyManualFieldPlaceholders(ph)
		keys, err := gen.TemplatePlaceholderKeys(spec.TemplateFile)
		if err != nil {
			t.Fatalf("%s: %v", docType, err)
		}
		fillHandwrittenBlanks(ph, keys)
		finishReasonText(docType, ph)
		data, err := gen.RenderDocxToBytes(spec.TemplateFile, ph)
		if err != nil {
			t.Fatalf("%s: %v", docType, err)
		}
		if left := leftoverPlaceholderRE.FindAll(data, -1); len(left) > 0 {
			t.Errorf("%s: остались поля %q", docType, left)
		}
	}
}

func TestBuiltinHRBlanksRenderCompletely(t *testing.T) {
	s := &EmployeeService{now: time.Now, displayZone: time.UTC}
	ph := s.EmployeePlaceholders(&models.Employee{FullName: "Сотрудникова Айгерим Болатовна", IIN: "950505400123", Position: "Менеджер", Salary: 350000, HiredAt: "2026-12-01"})
	if ph["LABOR_CONTRACT_NUMBER"] == "" || !strings.HasPrefix(ph["FIRE_DATE_DAY"], "_") {
		t.Fatalf("пустые поля сотрудника должны печататься чертой: %q %q", ph["LABOR_CONTRACT_NUMBER"], ph["FIRE_DATE_DAY"])
	}
	dir := "../../assets/templates/hr"
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("нет кадровых бланков: %v", err)
	}
	gen := docx.NewDocxGenerator(t.TempDir(), dir, false, "")
	gen.SetStrictPlaceholders(true)
	for _, e := range entries {
		data, err := gen.RenderDocxToBytes(e.Name(), ph)
		if err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		if left := leftoverPlaceholderRE.FindAll(data, -1); len(left) > 0 {
			t.Errorf("%s: остались поля %q", e.Name(), left)
		}
	}
}

func TestFillHandwrittenBlanksLine(t *testing.T) {
	ph := map[string]string{"PAUSE_REASON_TEXT": ""}
	fillHandwrittenBlanks(ph, []string{"PAUSE_REASON_TEXT", "PAUSE_REASON_TEXT__LINE"})
	if !strings.HasPrefix(ph["PAUSE_REASON_TEXT"], "_") || !strings.HasPrefix(ph["PAUSE_REASON_TEXT__LINE"], "_") {
		t.Fatalf("пустая причина — две строки черты: %q", ph)
	}
	ph = map[string]string{"PAUSE_REASON_TEXT": "семейные обстоятельства"}
	fillHandwrittenBlanks(ph, []string{"PAUSE_REASON_TEXT", "PAUSE_REASON_TEXT__LINE"})
	if ph["PAUSE_REASON_TEXT__LINE"] != "" {
		t.Fatalf("причина указана — лишняя строка не нужна: %q", ph)
	}
}

func TestManualFieldPlaceholders(t *testing.T) {
	ph := map[string]string{"PAUSE_START_DATE_TEXT": "2026-12-20", "CASH_AMOUNT_NUM": "2000000", "PAUSE_DAYS": "30"}
	applyManualFieldPlaceholders(ph)
	if ph["PAUSE_START_DATE_TEXT"] != "«20» декабря 2026 года" || ph["CASH_AMOUNT_TEXT"] != "два миллиона" || ph["PAUSE_DAYS_TEXT"] != "тридцать" {
		t.Fatalf("ручные поля: %q", ph)
	}
	if prepaymentShare("contract_paid_25x4") != 25 || prepaymentShare("contract_paid_full_ru") != 0 {
		t.Fatal("доля первого платежа")
	}
}
