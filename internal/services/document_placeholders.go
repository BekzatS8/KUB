package services

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"turcompany/internal/models"
)

func buildClientPlaceholders(
	client *models.Client,
	deal *models.Deals,
	extra map[string]string,
	now time.Time,
) map[string]string {

	ph := make(map[string]string)

	// ================== КЛИЕНТ ==================
	if client != nil {
		ph["CLIENT_ID"] = strconv.Itoa(client.ID)
	}

	// --- ФИО ---
	var (
		lastName   string
		firstName  string
		middleName string
		fullName   string
	)

	if client != nil {
		// если уже есть раздельные поля — используем их
		lastName = strings.TrimSpace(client.LastName)
		firstName = strings.TrimSpace(client.FirstName)
		middleName = strings.TrimSpace(client.MiddleName)

		if lastName != "" || firstName != "" {
			fullName = strings.TrimSpace(strings.Join(
				[]string{lastName, firstName, middleName},
				" ",
			))
		} else {
			// fallback: старое поле Name
			fullName = strings.TrimSpace(client.Name)
			// на случай, если Name "Фамилия Имя Отчество" — попробуем разложить
			l2, f2, m2 := splitFIO(fullName)
			if lastName == "" {
				lastName = l2
			}
			if firstName == "" {
				firstName = f2
			}
			if middleName == "" {
				middleName = m2
			}
		}
	}

	ph["CLIENT_FULL_NAME"] = fullName
	if lastName != "" {
		ph["CLIENT_LAST_NAME"] = lastName
	}
	if firstName != "" {
		ph["CLIENT_FIRST_NAME"] = firstName
	}
	if middleName != "" {
		ph["CLIENT_MIDDLE_NAME"] = middleName
	}

	// Фамилия И.О. (для подписи)
	if lastName != "" && firstName != "" {
		firstRune := []rune(firstName)
		middleRune := []rune(middleName)

		initials := string(firstRune[0]) + "."
		if len(middleRune) > 0 {
			initials += string(middleRune[0]) + "."
		}
		ph["CLIENT_LAST_NAME_INITIALS"] = fmt.Sprintf("%s %s", lastName, initials) // Иванов И.И.
	}

	// --- ИИН / БИН ---
	if client != nil {
		iin := strings.TrimSpace(client.IIN)
		if iin == "" {
			iin = strings.TrimSpace(client.BinIin)
		}
		ph["CLIENT_IIN"] = iin
		ph["CLIENT_BIN_IIN"] = strings.TrimSpace(client.BinIin) // если где-то нужен именно BIN_IIN
	}

	if client != nil {
		ph["CLIENT_COUNTRY"] = strings.TrimSpace(client.Country)
		ph["CLIENT_TRIP_PURPOSE"] = strings.TrimSpace(client.TripPurpose)
		if client.BirthDate != nil {
			ph["CLIENT_BIRTH_DATE"] = client.BirthDate.Format("2006-01-02")
		} else {
			ph["CLIENT_BIRTH_DATE"] = ""
		}
		ph["CLIENT_BIRTH_PLACE"] = strings.TrimSpace(client.BirthPlace)
		ph["CLIENT_CITIZENSHIP"] = strings.TrimSpace(client.Citizenship)
		ph["CLIENT_SEX"] = strings.TrimSpace(client.Sex)
		ph["CLIENT_MARITAL_STATUS"] = strings.TrimSpace(client.MaritalStatus)
		if client.PassportIssueDate != nil {
			ph["CLIENT_PASSPORT_ISSUE_DATE"] = client.PassportIssueDate.Format("2006-01-02")
		} else {
			ph["CLIENT_PASSPORT_ISSUE_DATE"] = ""
		}
		if client.PassportExpireDate != nil {
			ph["CLIENT_PASSPORT_EXPIRE_DATE"] = client.PassportExpireDate.Format("2006-01-02")
		} else {
			ph["CLIENT_PASSPORT_EXPIRE_DATE"] = ""
		}
	}

	// --- ПАСПОРТ / УДОСТОВЕРЕНИЕ ---
	if client != nil {
		ph["CLIENT_ID_NUMBER"] = strings.TrimSpace(client.IDNumber) // номер удост-ния

		// Unified passport field (migration 043).
		passIdentity := strings.TrimSpace(client.PassportIdentity)
		if passIdentity == "" {
			passIdentity = strings.TrimSpace(client.PassportSeries + " " + client.PassportNumber)
		}
		ph["CLIENT_PASSPORT_IDENTITY"] = passIdentity
		// Backward-compat: old placeholders kept so existing templates still work.
		ph["CLIENT_PASSPORT_SERIES"] = strings.TrimSpace(client.PassportSeries)
		ph["CLIENT_PASSPORT_NUMBER"] = strings.TrimSpace(client.PassportNumber)
	}

	// --- ТЕЛЕФОН / EMAIL ---
	if client != nil {
		// приоритет: новые поля
		if client.Phone != "" {
			ph["CLIENT_PHONE"] = normalizeKzPhone(client.Phone)
		}
		if client.Email != "" {
			ph["CLIENT_EMAIL"] = strings.TrimSpace(client.Email)
		}

		// fallback из contact_info
		ph["CLIENT_CONTACT_INFO"] = strings.TrimSpace(client.ContactInfo)
		if ph["CLIENT_PHONE"] == "" || ph["CLIENT_EMAIL"] == "" {
			phone, email := splitContactInfo(client.ContactInfo)
			if ph["CLIENT_PHONE"] == "" && phone != "" {
				ph["CLIENT_PHONE"] = normalizeKzPhone(phone)
			}
			if ph["CLIENT_EMAIL"] == "" && email != "" {
				ph["CLIENT_EMAIL"] = email
			}
		}
	}

	// --- АДРЕСА ---
	if client != nil {
		// Основной адрес (для простых шаблонов)
		addr := strings.TrimSpace(client.Address)
		if addr == "" {
			// если старое поле пустое — используем фактический или рег.
			if client.ActualAddress != "" {
				addr = strings.TrimSpace(client.ActualAddress)
			} else if client.RegistrationAddress != "" {
				addr = strings.TrimSpace(client.RegistrationAddress)
			}
		}
		ph["CLIENT_ADDRESS"] = addr

		// Более точные поля
		ph["CLIENT_REG_ADDRESS"] = strings.TrimSpace(client.RegistrationAddress)
		ph["CLIENT_FACT_ADDRESS"] = strings.TrimSpace(client.ActualAddress)
	}
	buildIndividualPlaceholders(client, ph)
	buildLegalPlaceholders(client, ph)
	buildSignerPlaceholders(client, extra, ph)

	// ================== ДАТЫ ДОКУМЕНТА ==================
	// базовая дата документа — "сейчас"
	ph["DOC_DATE"] = now.Format("02.01.2006")                   // 07.12.2025
	ph["DOC_DATE_DAY"] = now.Format("02")                       // "07"
	ph["DOC_DATE_MONTH_NUM"] = now.Format("01")                 // "12"
	ph["DOC_DATE_YEAR"] = now.Format("2006")                    // "2025"
	ph["DOC_DATE_MONTH_TEXT"] = ruMonthGenitive(now.Month())    // "декабря"
	ph["DOC_DATE_MONTH_TEXT_KZ"] = kzMonthGenitive(now.Month()) // "желтоқсанның"

	ph["DOC_DATE_TEXT"] = fmt.Sprintf("%d %s %d г.",
		now.Day(),
		ruMonthGenitive(now.Month()),
		now.Year(),
	) // "7 декабря 2025 г."

	// Для контрактов — по умолчанию использовать DOC_DATE
	if _, ok := ph["CONTRACT_DATE"]; !ok {
		ph["CONTRACT_DATE"] = ph["DOC_DATE_TEXT"] // "7 декабря 2025 г."
	}
	if _, ok := ph["CONTRACT_DATE_TEXT"]; !ok {
		ph["CONTRACT_DATE_TEXT"] = ph["DOC_DATE_TEXT"]
	}
	if _, ok := ph["CONTRACT_DATE_RAW"]; !ok {
		ph["CONTRACT_DATE_RAW"] = ph["DOC_DATE"] // "07.12.2025"
	}
	if _, ok := ph["CONTRACT_YEAR"]; !ok {
		ph["CONTRACT_YEAR"] = ph["DOC_DATE_YEAR"] // "2025"
	}

	// ================== СДЕЛКА ==================
	if deal != nil {
		ph["DEAL_ID"] = strconv.Itoa(deal.ID)
		ph["DEAL_CURRENCY"] = strings.TrimSpace(deal.Currency)
		ph["DEAL_STATUS"] = strings.TrimSpace(deal.Status)
		ph["DEAL_DATE"] = deal.CreatedAt.Format("02.01.2006")

		if tenge, tiyn, formatted, err := NormalizeMoney(strconv.FormatFloat(deal.Amount, 'f', 2, 64)); err == nil {
			ph["DEAL_AMOUNT_NUM"] = formatted
			ph["DEAL_AMOUNT_NUM_SPACED"] = formatAmountWithSpaces(tenge)
			ph["DEAL_AMOUNT_TEXT"] = amountToRuWords(tenge, tiyn)
			if _, ok := ph["TOTAL_AMOUNT_NUM"]; !ok {
				ph["TOTAL_AMOUNT_NUM"] = formatted
			}
		} else {
			amountStr := strconv.FormatFloat(deal.Amount, 'f', 2, 64)
			ph["DEAL_AMOUNT_NUM"] = strings.TrimSpace(amountStr)
			if _, ok := ph["TOTAL_AMOUNT_NUM"]; !ok {
				ph["TOTAL_AMOUNT_NUM"] = strings.TrimSpace(amountStr)
			}
		}

		// Первоначальный взнос из сделки (ТЗ п.2.5); остаток DEAL_REMAIN_KZT_*
		// вычисляется ниже из TOTAL - PREPAY
		if deal.Prepayment > 0 {
			if _, ok := ph["PREPAY_AMOUNT_NUM"]; !ok {
				if _, _, formatted, err := NormalizeMoney(strconv.FormatFloat(deal.Prepayment, 'f', 2, 64)); err == nil {
					ph["PREPAY_AMOUNT_NUM"] = formatted
				} else {
					ph["PREPAY_AMOUNT_NUM"] = strconv.FormatFloat(deal.Prepayment, 'f', 2, 64)
				}
			}
		}

		// Номер договора по умолчанию: KUB-<номер сделки>/<год> (ТЗ п.2.7)
		if _, ok := ph["CONTRACT_NUMBER"]; !ok {
			year := deal.CreatedAt.Year()
			if year < 2000 {
				year = time.Now().Year()
			}
			ph["CONTRACT_NUMBER"] = fmt.Sprintf("KUB-%d/%d", deal.ID, year)
		}
	}

	// PREPAY_AMOUNT_TEXT — всё так же
	if _, ok := ph["PREPAY_AMOUNT_TEXT"]; !ok {
		if v, ok2 := ph["PREPAY_AMOUNT_NUM"]; ok2 {
			ph["PREPAY_AMOUNT_TEXT"] = v
		}
	}

	// ================== EXTRA ПЕРЕКРЫВАЕТ ВСЁ ==================
	// всё, что передал сервис/handler, имеет приоритет
	for k, v := range extra {
		if strings.TrimSpace(v) == "" {
			continue
		}
		ph[k] = v
	}

	ensureBasePlaceholderKeys(ph)
	applyPlaceholderAliases(ph)

	// ================== ОБЩИЕ СУММЫ ==================
	if rawAmount, ok := ph["TOTAL_AMOUNT_NUM"]; ok && strings.TrimSpace(rawAmount) != "" {
		tenge, tiyn, formatted, err := NormalizeMoney(rawAmount)
		if err == nil {
			ph["TOTAL_AMOUNT_NUM"] = formatted
			ph["TOTAL_AMOUNT_NUM_SPACED"] = formatAmountWithSpaces(tenge)
			if _, ok2 := ph["TOTAL_AMOUNT_TEXT"]; !ok2 {
				ph["TOTAL_AMOUNT_TEXT"] = amountToRuWords(tenge, tiyn)
			}
		} else if _, ok2 := ph["TOTAL_AMOUNT_TEXT"]; !ok2 {
			ph["TOTAL_AMOUNT_TEXT"] = rawAmount
		}
	} else if _, ok := ph["TOTAL_AMOUNT_TEXT"]; !ok {
		ph["TOTAL_AMOUNT_TEXT"] = ""
	}

	normalizeMoneyTextPlaceholders(ph)
	buildKZTextPlaceholders(ph)

	return ph
}

func buildLegalPlaceholders(client *models.Client, ph map[string]string) {
	if client == nil || ph == nil || client.ClientType != models.ClientTypeLegal {
		return
	}
	var lp *models.ClientLegalProfile
	if client.LegalProfile != nil {
		lp = client.LegalProfile
	}
	companyName := strings.TrimSpace(client.Name)
	bin := strings.TrimSpace(client.BinIin)
	legalAddress := strings.TrimSpace(client.Address)
	actualAddress := strings.TrimSpace(client.ActualAddress)
	legalForm := ""
	bankName := ""
	iban := ""
	bik := ""
	kbe := ""
	taxRegime := ""
	if lp != nil {
		if strings.TrimSpace(lp.CompanyName) != "" {
			companyName = strings.TrimSpace(lp.CompanyName)
		}
		if strings.TrimSpace(lp.BIN) != "" {
			bin = strings.TrimSpace(lp.BIN)
		}
		if strings.TrimSpace(lp.LegalAddress) != "" {
			legalAddress = strings.TrimSpace(lp.LegalAddress)
		}
		if strings.TrimSpace(lp.ActualAddress) != "" {
			actualAddress = strings.TrimSpace(lp.ActualAddress)
		}
		legalForm = strings.TrimSpace(lp.LegalForm)
		bankName = strings.TrimSpace(lp.BankName)
		iban = strings.TrimSpace(lp.IBAN)
		bik = strings.TrimSpace(lp.BIK)
		kbe = strings.TrimSpace(lp.KBE)
		taxRegime = strings.TrimSpace(lp.TaxRegime)
	}
	ph["LEGAL_COMPANY_NAME"] = companyName
	ph["LEGAL_BIN"] = bin
	ph["LEGAL_LEGAL_ADDRESS"] = legalAddress
	ph["LEGAL_ACTUAL_ADDRESS"] = actualAddress
	ph["LEGAL_FORM"] = legalForm
	ph["LEGAL_BANK_NAME"] = bankName
	ph["LEGAL_IBAN"] = iban
	ph["LEGAL_BIK"] = bik
	ph["LEGAL_KBE"] = kbe
	ph["LEGAL_TAX_REGIME"] = taxRegime
}

func buildIndividualPlaceholders(client *models.Client, ph map[string]string) {
	if client == nil || ph == nil || client.ClientType == models.ClientTypeLegal {
		return
	}
	ph["INDIVIDUAL_FULL_NAME"] = strings.TrimSpace(ph["CLIENT_FULL_NAME"])
	ph["INDIVIDUAL_IIN"] = strings.TrimSpace(ph["CLIENT_IIN"])
}

func buildSignerPlaceholders(client *models.Client, extra map[string]string, ph map[string]string) {
	if client == nil || ph == nil {
		return
	}
	override := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(extra[k]); v != "" {
				return v
			}
		}
		return ""
	}
	var fullName, position, email, phone, basis string
	if client.ClientType == models.ClientTypeLegal {
		lp := client.LegalProfile
		fullName = override("SIGNER_FULL_NAME", "signer_full_name")
		position = override("SIGNER_POSITION", "signer_position")
		email = override("SIGNER_EMAIL", "signer_email")
		phone = override("SIGNER_PHONE", "signer_phone")
		basis = override("SIGNER_BASIS", "signer_basis")
		if lp != nil {
			if fullName == "" {
				fullName = strings.TrimSpace(lp.DirectorFullName)
			}
			if fullName == "" {
				fullName = strings.TrimSpace(lp.ContactPersonName)
			}
			if position == "" {
				position = strings.TrimSpace(lp.ContactPersonPosition)
			}
			if email == "" {
				email = strings.TrimSpace(lp.ContactPersonEmail)
			}
			if phone == "" {
				phone = normalizeKzPhone(strings.TrimSpace(lp.ContactPersonPhone))
			}
		}
		if email == "" {
			email = strings.TrimSpace(client.Email)
		}
		if phone == "" {
			phone = normalizeKzPhone(strings.TrimSpace(client.Phone))
		}
		if basis == "" {
			basis = "Устава"
		}
	} else {
		fullName = override("SIGNER_FULL_NAME", "signer_full_name")
		if fullName == "" {
			fullName = strings.TrimSpace(ph["CLIENT_FULL_NAME"])
		}
		position = override("SIGNER_POSITION", "signer_position")
		email = override("SIGNER_EMAIL", "signer_email")
		if email == "" {
			email = strings.TrimSpace(client.Email)
		}
		phone = override("SIGNER_PHONE", "signer_phone")
		if phone == "" {
			phone = normalizeKzPhone(strings.TrimSpace(client.Phone))
		}
		basis = override("SIGNER_BASIS", "signer_basis")
	}
	ph["SIGNER_FULL_NAME"] = strings.TrimSpace(fullName)
	ln, fn, mn := splitFIO(fullName)
	ph["SIGNER_SHORT_NAME"] = buildShortName(ln, fn, mn)
	ph["SIGNER_POSITION"] = strings.TrimSpace(position)
	ph["SIGNER_EMAIL"] = strings.TrimSpace(email)
	ph["SIGNER_PHONE"] = normalizeKzPhone(strings.TrimSpace(phone))
	ph["SIGNER_BASIS"] = strings.TrimSpace(basis)
}

func normalizeMoneyTextPlaceholders(ph map[string]string) {
	if ph == nil {
		return
	}

	moneyWordKeys := []string{
		"TOTAL_AMOUNT_TEXT",
		"DEAL_AMOUNT_TEXT",
		"PREPAY_AMOUNT_TEXT",
		"REFUND_AMOUNT_TEXT",
		"DEAL_TOTAL_KZT_TEXT",
		"DEAL_PREPAY_KZT_TEXT",
		"DEAL_REMAIN_KZT_TEXT",
		"REFUND_KZT_TEXT",
		"AMOUNT_KZT_TEXT",
		"COURSE_TOTAL_KZT_TEXT",
		"KOREA_FEE_KZT_TEXT",
	}

	for _, key := range moneyWordKeys {
		if value, ok := ph[key]; ok {
			ph[key] = normalizeKZTWords(value)
		}
	}
}

func ensureBasePlaceholderKeys(ph map[string]string) {
	if ph == nil {
		return
	}

	ph["CLIENT_FULL_NAME"] = strings.TrimSpace(ph["CLIENT_FULL_NAME"])
	if ph["CLIENT_FULL_NAME_SHORT"] == "" {
		if v := strings.TrimSpace(ph["CLIENT_LAST_NAME_INITIALS"]); v != "" {
			ph["CLIENT_FULL_NAME_SHORT"] = v
		} else {
			ln, fn, mn := splitFIO(ph["CLIENT_FULL_NAME"])
			ph["CLIENT_FULL_NAME_SHORT"] = buildShortName(ln, fn, mn)
		}
	}

	if v := strings.TrimSpace(ph["CLIENT_PHONE"]); v != "" {
		ph["CLIENT_PHONE"] = normalizeKzPhone(v)
	}

	if strings.TrimSpace(ph["CLIENT_LAST_NAME_INITIALS"]) == "" {
		ph["CLIENT_LAST_NAME_INITIALS"] = strings.TrimSpace(ph["CLIENT_FULL_NAME_SHORT"])
	}

	ensureContractDatePlaceholders(ph)
	ensureDocumentDatePlaceholders(ph)

	mustHaveKeys := []string{
		"CLIENT_FULL_NAME",
		"CLIENT_FULL_NAME_SHORT",
		"CLIENT_IIN",
		"CLIENT_ADDRESS",
		"CLIENT_PHONE",
		"CLIENT_EMAIL",
		"CLIENT_ZHN",
		"DOC_DATE_TEXT",
		"CONTRACT_NUMBER",
		"CONTRACT_DATE_TEXT",
		"DEAL_TOTAL_KZT",
		"DEAL_TOTAL_KZT_TEXT",
		"DEAL_PREPAY_KZT",
		"DEAL_PREPAY_KZT_TEXT",
		"DEAL_REMAIN_KZT",
		"DEAL_REMAIN_KZT_TEXT",
		"REFUND_KZT",
		"REFUND_KZT_TEXT",
		"AMOUNT_KZT",
		"AMOUNT_KZT_TEXT",
	}
	for _, k := range mustHaveKeys {
		if _, ok := ph[k]; !ok {
			ph[k] = ""
		}
	}

	setMoneyAndText := func(amountKey, textKey string) {
		raw := strings.TrimSpace(ph[amountKey])
		if raw == "" {
			if _, ok := ph[textKey]; !ok {
				ph[textKey] = ""
			}
			return
		}
		tenge, tiyn, formatted, err := NormalizeMoney(raw)
		if err != nil {
			if strings.TrimSpace(ph[textKey]) == "" {
				ph[textKey] = raw
			}
			return
		}
		ph[amountKey] = formatted
		if strings.TrimSpace(ph[textKey]) == "" {
			ph[textKey] = amountToRuWords(tenge, tiyn)
		}
	}

	if strings.TrimSpace(ph["DEAL_TOTAL_KZT"]) == "" {
		if v := strings.TrimSpace(ph["DEAL_AMOUNT_NUM"]); v != "" {
			ph["DEAL_TOTAL_KZT"] = v
		} else if v := strings.TrimSpace(ph["TOTAL_AMOUNT_NUM"]); v != "" {
			ph["DEAL_TOTAL_KZT"] = v
		}
	}

	if strings.TrimSpace(ph["DEAL_PREPAY_KZT"]) == "" {
		if v := strings.TrimSpace(ph["PREPAY_AMOUNT_NUM"]); v != "" {
			ph["DEAL_PREPAY_KZT"] = v
		}
	}

	setMoneyAndText("DEAL_TOTAL_KZT", "DEAL_TOTAL_KZT_TEXT")
	setMoneyAndText("DEAL_PREPAY_KZT", "DEAL_PREPAY_KZT_TEXT")

	if strings.TrimSpace(ph["DEAL_REMAIN_KZT"]) == "" {
		total, errTotal := canonicalMoneyString(ph["DEAL_TOTAL_KZT"])
		prepay, errPrepay := canonicalMoneyString(ph["DEAL_PREPAY_KZT"])
		if errTotal == nil && errPrepay == nil {
			totalF, _ := strconv.ParseFloat(total, 64)
			prepayF, _ := strconv.ParseFloat(prepay, 64)
			remain := totalF - prepayF
			if remain < 0 {
				remain = 0
			}
			ph["DEAL_REMAIN_KZT"] = strconv.FormatFloat(remain, 'f', 2, 64)
		}
	}
	setMoneyAndText("DEAL_REMAIN_KZT", "DEAL_REMAIN_KZT_TEXT")

	if strings.TrimSpace(ph["REFUND_KZT"]) == "" {
		if v := strings.TrimSpace(ph["REFUND_AMOUNT_NUM"]); v != "" {
			ph["REFUND_KZT"] = v
		}
	}
	if strings.TrimSpace(ph["REFUND_KZT_TEXT"]) == "" {
		if v := strings.TrimSpace(ph["REFUND_AMOUNT_TEXT"]); v != "" {
			ph["REFUND_KZT_TEXT"] = v
		}
	}
	setMoneyAndText("REFUND_KZT", "REFUND_KZT_TEXT")

	if strings.TrimSpace(ph["AMOUNT_KZT"]) == "" {
		if v := strings.TrimSpace(ph["DEAL_TOTAL_KZT"]); v != "" {
			ph["AMOUNT_KZT"] = v
		} else if v := strings.TrimSpace(ph["REFUND_KZT"]); v != "" {
			ph["AMOUNT_KZT"] = v
		}
	}
	if strings.TrimSpace(ph["AMOUNT_KZT_TEXT"]) == "" {
		if v := strings.TrimSpace(ph["DEAL_TOTAL_KZT_TEXT"]); v != "" {
			ph["AMOUNT_KZT_TEXT"] = v
		} else if v := strings.TrimSpace(ph["REFUND_KZT_TEXT"]); v != "" {
			ph["AMOUNT_KZT_TEXT"] = v
		}
	}
	setMoneyAndText("AMOUNT_KZT", "AMOUNT_KZT_TEXT")

	if strings.TrimSpace(ph["COURSE_TOTAL_KZT"]) == "" {
		ph["COURSE_TOTAL_KZT"] = strings.TrimSpace(ph["DEAL_TOTAL_KZT"])
	}
	if strings.TrimSpace(ph["COURSE_TOTAL_KZT_TEXT"]) == "" {
		ph["COURSE_TOTAL_KZT_TEXT"] = strings.TrimSpace(ph["DEAL_TOTAL_KZT_TEXT"])
	}

	if strings.TrimSpace(ph["KOREA_FEE_KZT"]) == "" {
		ph["KOREA_FEE_KZT"] = strings.TrimSpace(ph["DEAL_TOTAL_KZT"])
	}
	if strings.TrimSpace(ph["KOREA_FEE_KZT_TEXT"]) == "" {
		ph["KOREA_FEE_KZT_TEXT"] = strings.TrimSpace(ph["DEAL_TOTAL_KZT_TEXT"])
	}
}

func applyPlaceholderAliases(ph map[string]string) {
	if ph == nil {
		return
	}
	copyAlias := func(alias, canon string) {
		if strings.TrimSpace(ph[alias]) == "" {
			ph[alias] = strings.TrimSpace(ph[canon])
		}
	}
	copyCanon := func(canon, alias string) {
		if strings.TrimSpace(ph[canon]) == "" {
			ph[canon] = strings.TrimSpace(ph[alias])
		}
	}

	copyCanon("CLIENT_FULL_NAME", "CLIENT_FIO")
	copyAlias("CLIENT_FIO", "CLIENT_FULL_NAME")
	copyCanon("LEGAL_COMPANY_NAME", "CLIENT_FULL_NAME")
	copyAlias("LEGAL_COMPANY_NAME", "CLIENT_FULL_NAME")
	copyAlias("LEGAL_BIN", "CLIENT_BIN_IIN")
	copyAlias("LEGAL_SIGNER_FULL_NAME", "SIGNER_FULL_NAME")
	copyAlias("LEGAL_SIGNER_POSITION", "SIGNER_POSITION")
	copyAlias("LEGAL_SIGNER_EMAIL", "SIGNER_EMAIL")
	copyAlias("LEGAL_SIGNER_PHONE", "SIGNER_PHONE")

	copyCanon("CLIENT_FULL_NAME_SHORT", "CLIENT_FIO_SHORT")
	copyCanon("CLIENT_FULL_NAME_SHORT", "CLIENT_LAST_NAME_INITIALS")
	copyCanon("CLIENT_FULL_NAME_SHORT", "STUDENT_FULL_NAME")
	copyAlias("CLIENT_FIO_SHORT", "CLIENT_FULL_NAME_SHORT")
	copyAlias("CLIENT_LAST_NAME_INITIALS", "CLIENT_FULL_NAME_SHORT")
	copyAlias("STUDENT_FULL_NAME", "CLIENT_FULL_NAME_SHORT")

	copyAlias("MAIN_CONTRACT_DATE_TEXT", "CONTRACT_DATE_TEXT")
	copyAlias("MAIN_CONTRACT_NUMBER", "CONTRACT_NUMBER")
	copyCanon("DOC_DATE_TEXT", "DOC_DATE")
	copyAlias("DOC_DATE", "DOC_DATE_TEXT")
	copyAlias("PAUSE_START_DATE_TEXT", "PAUSE_FROM_DATE")
	copyAlias("PAUSE_END_DATE_TEXT", "PAUSE_TO_DATE")

	// Короткие алиасы даты документа (используются в некоторых docx-шаблонах)
	copyAlias("DAY", "DOC_DATE_DAY")
	copyAlias("MONTH_RU", "DOC_DATE_MONTH_TEXT")
	copyAlias("MONTH_KZ", "DOC_DATE_MONTH_TEXT_KZ")
	copyAlias("YEAR", "DOC_DATE_YEAR")

	// Словесная сумма — алиас для шаблонов, использующих TOTAL_AMOUNT_WORDS
	copyAlias("TOTAL_AMOUNT_WORDS", "DEAL_TOTAL_KZT_TEXT")

	// Части даты основного договора для аддендумов
	copyAlias("MAIN_CONTRACT_DATE_DAY", "CONTRACT_DAY")
	copyAlias("MAIN_CONTRACT_DATE_MONTH", "CONTRACT_MONTH_TEXT")
	copyAlias("MAIN_CONTRACT_DATE_YEAR", "CONTRACT_YEAR")

	copyCanon("REFUND_KZT", "REFUND_AMOUNT_NUM")
	copyCanon("REFUND_KZT_TEXT", "REFUND_AMOUNT_TEXT")
	copyAlias("REFUND_AMOUNT_NUM", "REFUND_KZT")
	copyAlias("REFUND_AMOUNT_TEXT", "REFUND_KZT_TEXT")

	moneyAliases := [][2]string{
		{"COURSE_TOTAL_KZT", "DEAL_TOTAL_KZT"},
		{"KOREA_FEE_KZT", "DEAL_TOTAL_KZT"},
		{"DEAL_AMOUNT_NUM", "DEAL_TOTAL_KZT"},
		{"TOTAL_AMOUNT_NUM", "DEAL_TOTAL_KZT"},
		{"COURSE_TOTAL_KZT_TEXT", "DEAL_TOTAL_KZT_TEXT"},
		{"KOREA_FEE_KZT_TEXT", "DEAL_TOTAL_KZT_TEXT"},
		{"DEAL_AMOUNT_TEXT", "DEAL_TOTAL_KZT_TEXT"},
		{"DEAL_PREPAY_KZT", "DEAL_PREPAY_KZT"},
		{"DEAL_PREPAY_KZT_TEXT", "DEAL_PREPAY_KZT_TEXT"},
	}
	for _, pair := range moneyAliases {
		alias, canon := pair[0], pair[1]
		copyAlias(alias, canon)
	}
}

func ensureContractDatePlaceholders(ph map[string]string) {
	tm, ok := parseFirstDate(
		ph["CONTRACT_DATE_RAW"],
		ph["CONTRACT_DATE_TEXT"],
		ph["CONTRACT_DATE"],
		ph["MAIN_CONTRACT_DATE_TEXT"],
		ph["DOC_DATE"],
	)
	if !ok {
		tm, ok = parseFirstDate(ph["DOC_DATE_TEXT"])
	}
	if !ok {
		return
	}

	if strings.TrimSpace(ph["CONTRACT_DATE_RAW"]) == "" {
		ph["CONTRACT_DATE_RAW"] = tm.Format("02.01.2006")
	}
	if strings.TrimSpace(ph["CONTRACT_DATE_TEXT"]) == "" {
		ph["CONTRACT_DATE_TEXT"] = fmt.Sprintf("%d %s %d г.", tm.Day(), ruMonthGenitive(tm.Month()), tm.Year())
	}
	if strings.TrimSpace(ph["CONTRACT_DAY"]) == "" {
		ph["CONTRACT_DAY"] = tm.Format("02")
	}
	if strings.TrimSpace(ph["CONTRACT_MONTH_TEXT"]) == "" {
		ph["CONTRACT_MONTH_TEXT"] = ruMonthGenitive(tm.Month())
	}
	if strings.TrimSpace(ph["CONTRACT_MONTH_TEXT_KZ"]) == "" {
		ph["CONTRACT_MONTH_TEXT_KZ"] = kzMonthGenitive(tm.Month())
	}
	if strings.TrimSpace(ph["CONTRACT_YEAR"]) == "" {
		ph["CONTRACT_YEAR"] = tm.Format("2006")
	}
}

func ensureDocumentDatePlaceholders(ph map[string]string) {
	if strings.TrimSpace(ph["DOC_DATE_TEXT"]) == "" {
		if tm, ok := parseFirstDate(ph["DOC_DATE"], ph["CONTRACT_DATE_RAW"], ph["CONTRACT_DATE_TEXT"]); ok {
			ph["DOC_DATE_TEXT"] = fmt.Sprintf("%d %s %d г.", tm.Day(), ruMonthGenitive(tm.Month()), tm.Year())
		}
	}
	if strings.TrimSpace(ph["DOC_DATE"]) == "" {
		ph["DOC_DATE"] = strings.TrimSpace(ph["DOC_DATE_TEXT"])
	}
}

func parseFirstDate(values ...string) (time.Time, bool) {
	for _, raw := range values {
		if tm, ok := parseFlexibleDate(raw); ok {
			return tm, true
		}
	}
	return time.Time{}, false
}

func parseFlexibleDate(raw string) (time.Time, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return time.Time{}, false
	}
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "г.", "")
	s = strings.ReplaceAll(s, "г", "")
	s = strings.Join(strings.Fields(s), " ")

	layouts := []string{"02.01.2006", "2.1.2006", "2006-01-02", "02-01-2006", "02/01/2006"}
	for _, layout := range layouts {
		if tm, err := time.Parse(layout, s); err == nil {
			return tm, true
		}
	}

	months := map[string]time.Month{
		"января": time.January, "февраля": time.February, "марта": time.March, "апреля": time.April,
		"мая": time.May, "июня": time.June, "июля": time.July, "августа": time.August,
		"сентября": time.September, "октября": time.October, "ноября": time.November, "декабря": time.December,
	}
	parts := strings.Fields(s)
	if len(parts) >= 3 {
		day, errDay := strconv.Atoi(parts[0])
		year, errYear := strconv.Atoi(parts[2])
		month, okMonth := months[parts[1]]
		if errDay == nil && errYear == nil && okMonth {
			return time.Date(year, month, day, 0, 0, 0, 0, time.UTC), true
		}
	}

	return time.Time{}, false
}

func buildShortName(lastName, firstName, middleName string) string {
	lastName = strings.TrimSpace(lastName)
	firstName = strings.TrimSpace(firstName)
	middleName = strings.TrimSpace(middleName)
	if lastName == "" {
		return ""
	}
	short := lastName
	if firstName != "" {
		short += " " + firstInitial(firstName)
	}
	if middleName != "" {
		short += firstInitial(middleName)
	}
	return short
}

func firstInitial(s string) string {
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(r) + "."
		}
	}
	return ""
}

func normalizeKzPhone(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}

	var digits []rune
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits = append(digits, r)
		}
	}
	if len(digits) == 0 {
		return s
	}
	d := string(digits)
	if len(d) == 11 && strings.HasPrefix(d, "8") {
		d = "7" + d[1:]
	}
	if len(d) == 10 && strings.HasPrefix(d, "7") {
		d = "7" + d
	}
	if len(d) == 10 && strings.HasPrefix(d, "9") {
		d = "7" + d
	}
	if len(d) == 11 && strings.HasPrefix(d, "7") {
		return "+" + d
	}
	if len(d) == 12 && strings.HasPrefix(d, "77") {
		return "+" + d
	}
	return s
}

// splitFIO пытается разложить "Фамилия Имя Отчество" на части
func splitFIO(fullName string) (last, first, middle string) {
	fullName = strings.TrimSpace(fullName)
	if fullName == "" {
		return "", "", ""
	}
	parts := strings.Fields(fullName)
	switch len(parts) {
	case 1:
		return parts[0], "", ""
	case 2:
		return parts[0], parts[1], ""
	default:
		last = parts[0]
		first = parts[1]
		middle = strings.Join(parts[2:], " ")
		return
	}
}

// splitContactInfo — достаёт телефон и email из строки вида
// "+7700..., client@example.com" или "+7700...; client@example.com"
func splitContactInfo(s string) (phone, email string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}

	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == '/'
	})
	if len(parts) > 0 {
		phone = strings.TrimSpace(parts[0])
	}
	if len(parts) > 1 {
		email = strings.TrimSpace(parts[1])
	}
	return
}

// kzMonthGenitive — атау септігіндегі ай аты ("желтоқсан")
func kzMonthGenitive(m time.Month) string {
	switch m {
	case time.January:
		return "қаңтар"
	case time.February:
		return "ақпан"
	case time.March:
		return "наурыз"
	case time.April:
		return "сәуір"
	case time.May:
		return "мамыр"
	case time.June:
		return "маусым"
	case time.July:
		return "шілде"
	case time.August:
		return "тамыз"
	case time.September:
		return "қыркүйек"
	case time.October:
		return "қазан"
	case time.November:
		return "қараша"
	case time.December:
		return "желтоқсан"
	default:
		return ""
	}
}

// ruMonthGenitive — название месяца в родительном падеже ("декабря")
func ruMonthGenitive(m time.Month) string {
	switch m {
	case time.January:
		return "января"
	case time.February:
		return "февраля"
	case time.March:
		return "марта"
	case time.April:
		return "апреля"
	case time.May:
		return "мая"
	case time.June:
		return "июня"
	case time.July:
		return "июля"
	case time.August:
		return "августа"
	case time.September:
		return "сентября"
	case time.October:
		return "октября"
	case time.November:
		return "ноября"
	case time.December:
		return "декабря"
	default:
		return ""
	}
}

func NormalizeMoney(raw any) (tenge int64, tiyn int64, formatted string, err error) {
	canonical, err := canonicalMoneyString(raw)
	if err != nil {
		return 0, 0, "", err
	}

	parts := strings.SplitN(canonical, ".", 2)
	tenge, err = strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, 0, "", fmt.Errorf("parse tenge from %q: %w", canonical, err)
	}
	if len(parts) == 2 {
		v, convErr := strconv.ParseInt(parts[1], 10, 64)
		if convErr != nil {
			return 0, 0, "", fmt.Errorf("parse tiyn from %q: %w", canonical, convErr)
		}
		tiyn = v
	}

	formatted = fmt.Sprintf("%s.%02d", formatAmountWithSpaces(tenge), tiyn)
	return tenge, tiyn, formatted, nil
}

func canonicalMoneyString(raw any) (string, error) {
	switch v := raw.(type) {
	case nil:
		return "", fmt.Errorf("empty amount")
	case string:
		return canonicalizeMoneyString(v)
	case []byte:
		return canonicalizeMoneyString(string(v))
	case int:
		return fmt.Sprintf("%d.00", v), nil
	case int64:
		return fmt.Sprintf("%d.00", v), nil
	case int32:
		return fmt.Sprintf("%d.00", v), nil
	case uint:
		return fmt.Sprintf("%d.00", v), nil
	case uint64:
		return fmt.Sprintf("%d.00", v), nil
	case uint32:
		return fmt.Sprintf("%d.00", v), nil
	case fmt.Stringer:
		return canonicalizeMoneyString(v.String())
	default:
		return canonicalizeMoneyString(fmt.Sprint(v))
	}
}

func canonicalizeMoneyString(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", fmt.Errorf("empty amount")
	}
	s = strings.ReplaceAll(s, " ", "")

	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' && r != ',' {
			return "", fmt.Errorf("invalid amount %q", input)
		}
	}

	sepPos := -1
	decimalSep := rune(0)
	countDot := strings.Count(s, ".")
	countComma := strings.Count(s, ",")

	if countDot > 0 && countComma > 0 {
		lastDot := strings.LastIndex(s, ".")
		lastComma := strings.LastIndex(s, ",")
		if lastDot > lastComma {
			sepPos = lastDot
			decimalSep = '.'
		} else {
			sepPos = lastComma
			decimalSep = ','
		}
	} else if countDot > 0 || countComma > 0 {
		sep := "."
		if countComma > 0 {
			sep = ","
		}
		idx := strings.LastIndex(s, sep)
		if len(s)-idx-1 == 2 {
			sepPos = idx
			decimalSep = rune(sep[0])
		}
	}

	wholeRaw := s
	fractionRaw := ""
	if sepPos >= 0 {
		wholeRaw = s[:sepPos]
		fractionRaw = s[sepPos+1:]
		if fractionRaw == "" || strings.ContainsAny(fractionRaw, ".,") {
			return "", fmt.Errorf("invalid amount %q", input)
		}
	}

	if decimalSep != 0 {
		if err := validateThousandGroups(wholeRaw, decimalSep); err != nil {
			return "", fmt.Errorf("invalid amount %q: %w", input, err)
		}
		if strings.ContainsRune(wholeRaw, decimalSep) {
			if err := validateGroupedWithSeparator(wholeRaw, decimalSep); err != nil {
				return "", fmt.Errorf("invalid amount %q: %w", input, err)
			}
		}
	}
	if sepPos == -1 {
		if err := validateAsThousandsOnly(wholeRaw); err != nil {
			return "", fmt.Errorf("invalid amount %q: %w", input, err)
		}
	}

	wholeDigits := strings.NewReplacer(",", "", ".", "").Replace(wholeRaw)
	if wholeDigits == "" {
		wholeDigits = "0"
	}
	if !isAllDigits(wholeDigits) {
		return "", fmt.Errorf("invalid amount %q", input)
	}

	tiyin := "00"
	if sepPos >= 0 {
		tiyin = fractionRaw
	}

	return wholeDigits + "." + tiyin, nil
}

func validateAsThousandsOnly(s string) error {
	if strings.Contains(s, "..") || strings.Contains(s, ",,") {
		return fmt.Errorf("invalid thousands separators")
	}
	return nil
}

func validateGroupedWithSeparator(s string, sep rune) error {
	chunks := strings.Split(s, string(sep))
	if len(chunks) < 2 {
		return nil
	}
	for i, part := range chunks {
		if part == "" || !isAllDigits(part) {
			return fmt.Errorf("invalid thousands separators")
		}
		if i == 0 {
			if len(part) < 1 || len(part) > 3 {
				return fmt.Errorf("invalid thousands separators")
			}
		} else if len(part) != 3 {
			return fmt.Errorf("invalid thousands separators")
		}
	}
	return nil
}

func validateThousandGroups(whole string, decimalSep rune) error {
	var thousandSep rune
	if decimalSep == '.' {
		thousandSep = ','
	} else {
		thousandSep = '.'
	}
	if !strings.ContainsRune(whole, thousandSep) {
		return nil
	}
	chunks := strings.Split(whole, string(thousandSep))
	if len(chunks) < 2 {
		return nil
	}
	for i, part := range chunks {
		if part == "" || !isAllDigits(part) {
			return fmt.Errorf("invalid thousands separators")
		}
		if i == 0 {
			if len(part) < 1 || len(part) > 3 {
				return fmt.Errorf("invalid thousands separators")
			}
		} else if len(part) != 3 {
			return fmt.Errorf("invalid thousands separators")
		}
	}
	return nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func amountToRuWords(tenge int64, _ int64) string {
	return numToRuWordsInt(tenge)
}

var (
	tengeWordRE       = regexp.MustCompile(`(?i)тенге`)
	tiynWithNumberRE  = regexp.MustCompile(`(?i)(^|\s)\d{1,2}\s*тиын([\s,.;:!?]|$)`)
	multiSpaceRE      = regexp.MustCompile(`\s+`)
	spaceBeforePuncRE = regexp.MustCompile(`\s+([,.;:!?\)])`)
)

func normalizeKZTWords(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}

	cleaned := tengeWordRE.ReplaceAllString(s, " ")
	cleaned = tiynWithNumberRE.ReplaceAllString(cleaned, "$1$2")
	cleaned = multiSpaceRE.ReplaceAllString(cleaned, " ")
	cleaned = spaceBeforePuncRE.ReplaceAllString(cleaned, "$1")

	return strings.TrimSpace(cleaned)
}

// formatAmountWithSpaces: "1600000" -> "1 600 000"
func formatAmountWithSpaces(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var parts []string
	for i := len(s); i > 0; i -= 3 {
		start := i - 3
		if start < 0 {
			start = 0
		}
		parts = append([]string{s[start:i]}, parts...)
	}
	return strings.Join(parts, " ")
}

// ================== КАЗАХСКИЙ ТЕКСТ СУММ ==================

// amountToKzWords: 1600000 -> "бір миллион алты жүз мың"
func amountToKzWords(tenge int64, _ int64) string {
	return numToKzWordsInt(tenge)
}

func numToKzWordsInt(n int64) string {
	if n == 0 {
		return "нөл"
	}
	if n < 0 {
		return "минус " + numToKzWordsInt(-n)
	}

	units := []string{"", "бір", "екі", "үш", "төрт", "бес", "алты", "жеті", "сегіз", "тоғыз"}
	teens := []string{"он", "он бір", "он екі", "он үш", "он төрт", "он бес", "он алты", "он жеті", "он сегіз", "он тоғыз"}
	tens := []string{"", "он", "жиырма", "отыз", "қырық", "елу", "алпыс", "жетпіс", "сексен", "тоқсан"}

	triadNames := []string{"", "мың", "миллион", "миллиард"}

	var parts []string
	triadIdx := 0

	for n > 0 && triadIdx < len(triadNames) {
		triad := int(n % 1000)
		n /= 1000

		if triad == 0 {
			triadIdx++
			continue
		}

		// 1000 = мың (без бір), 1100 = мың жүз
		if triadIdx == 1 && triad == 1 {
			parts = append([]string{"мың"}, parts...)
			triadIdx++
			continue
		}

		h := triad / 100
		t := (triad / 10) % 10
		u := triad % 10

		var words []string
		if h > 0 {
			if h == 1 {
				words = append(words, "жүз") // 100 = жүз (не бір жүз)
			} else {
				words = append(words, units[h]+" жүз")
			}
		}
		if t == 1 {
			words = append(words, teens[u])
		} else {
			if t > 0 {
				words = append(words, tens[t])
			}
			if u > 0 {
				words = append(words, units[u])
			}
		}
		if triadNames[triadIdx] != "" {
			words = append(words, triadNames[triadIdx])
		}

		parts = append([]string{strings.Join(words, " ")}, parts...)
		triadIdx++
	}

	return strings.TrimSpace(strings.Join(parts, " "))
}

// buildKZTextPlaceholders добавляет _KZ варианты текстовых плейсхолдеров сумм.
// Вызывается после ensureBasePlaceholderKeys.
func buildKZTextPlaceholders(ph map[string]string) {
	setKZ := func(numKey, textKZKey string) {
		if strings.TrimSpace(ph[textKZKey]) != "" {
			return
		}
		raw := strings.TrimSpace(ph[numKey])
		if raw == "" {
			ph[textKZKey] = ""
			return
		}
		tenge, tiyn, _, err := NormalizeMoney(raw)
		if err == nil {
			ph[textKZKey] = amountToKzWords(tenge, tiyn)
		}
	}

	setKZ("DEAL_TOTAL_KZT", "DEAL_TOTAL_KZT_TEXT_KZ")
	setKZ("DEAL_PREPAY_KZT", "DEAL_PREPAY_KZT_TEXT_KZ")
	setKZ("DEAL_REMAIN_KZT", "DEAL_REMAIN_KZT_TEXT_KZ")
	setKZ("REFUND_KZT", "REFUND_KZT_TEXT_KZ")
	setKZ("AMOUNT_KZT", "AMOUNT_KZT_TEXT_KZ")
	setKZ("COURSE_TOTAL_KZT", "COURSE_TOTAL_KZT_TEXT_KZ")
	setKZ("KOREA_FEE_KZT", "KOREA_FEE_KZT_TEXT_KZ")
	// Суммы договоров: казахская часть двуязычных договоров должна быть на
	// казахском целиком, а не с русской суммой прописью (обратная связь 16.07.2026).
	setKZ("TOTAL_AMOUNT_NUM", "TOTAL_AMOUNT_WORDS_KZ")
	setKZ("PREPAYMENT_NUM", "PREPAYMENT_WORDS_KZ")
	setKZ("REFUND_AMOUNT_NUM", "REFUND_AMOUNT_TEXT_KZ")
}

// ================== UKABY DOCUMENT PLACEHOLDERS ==================

// applyUKABYPlaceholders enriches ph with UKABY-specific placeholders
// for contracts and addendums. Must be called after buildClientPlaceholders.
func applyUKABYPlaceholders(docType string, ph map[string]string) {
	// ADDENDUM_DATE_TEXT defaults to DOC_DATE_TEXT for all addendum types
	if strings.TrimSpace(ph["ADDENDUM_DATE_TEXT"]) == "" {
		ph["ADDENDUM_DATE_TEXT"] = strings.TrimSpace(ph["DOC_DATE_TEXT"])
	}
	if strings.TrimSpace(ph["ADDENDUM_DATE"]) == "" {
		ph["ADDENDUM_DATE"] = strings.TrimSpace(ph["DOC_DATE"])
	}

	// Разбивка даты аддендума на части (используется в шаблонах addendum_*.docx)
	if raw := strings.TrimSpace(ph["ADDENDUM_DATE"]); raw != "" {
		if tm, ok := parseFlexibleDate(raw); ok {
			if strings.TrimSpace(ph["ADDENDUM_DATE_DAY"]) == "" {
				ph["ADDENDUM_DATE_DAY"] = tm.Format("02")
			}
			if strings.TrimSpace(ph["ADDENDUM_DATE_MONTH"]) == "" {
				ph["ADDENDUM_DATE_MONTH"] = ruMonthGenitive(tm.Month())
			}
			if strings.TrimSpace(ph["ADDENDUM_DATE_YEAR"]) == "" {
				ph["ADDENDUM_DATE_YEAR"] = tm.Format("2006")
			}
		}
	}

	// Разбивка даты основного договора на части (MAIN_CONTRACT_DATE_*)
	if raw := strings.TrimSpace(ph["CONTRACT_DATE_RAW"]); raw != "" {
		if tm, ok := parseFlexibleDate(raw); ok {
			if strings.TrimSpace(ph["MAIN_CONTRACT_DATE_DAY"]) == "" {
				ph["MAIN_CONTRACT_DATE_DAY"] = tm.Format("02")
			}
			if strings.TrimSpace(ph["MAIN_CONTRACT_DATE_MONTH"]) == "" {
				ph["MAIN_CONTRACT_DATE_MONTH"] = ruMonthGenitive(tm.Month())
			}
			if strings.TrimSpace(ph["MAIN_CONTRACT_DATE_YEAR"]) == "" {
				ph["MAIN_CONTRACT_DATE_YEAR"] = tm.Format("2006")
			}
		}
	}

	switch docType {
	case "contract_ukaby_30_35_35":
		applyUKABY303535Placeholders(ph)
	case "addendum_c01_extension":
		applyUKABYC01Placeholders(ph)
	case "addendum_k01_korea":
		applyUKABYK01Placeholders(ph)
	}

	// Алиасы предоплаты — вычисляются после UKABY-специфичных плейсхолдеров,
	// чтобы DEAL_PREPAY_KZT уже был заполнен (в т.ч. для 30/35/35).
	if strings.TrimSpace(ph["PREPAYMENT_NUM"]) == "" {
		ph["PREPAYMENT_NUM"] = strings.TrimSpace(ph["DEAL_PREPAY_KZT"])
	}
	if strings.TrimSpace(ph["PREPAYMENT_WORDS"]) == "" {
		ph["PREPAYMENT_WORDS"] = strings.TrimSpace(ph["DEAL_PREPAY_KZT_TEXT"])
	}

	// Казахские суммы прописью пересчитываем здесь ещё раз: buildKZTextPlaceholders
	// отрабатывает раньше (buildPlaceholders), когда PREPAYMENT_NUM ещё пуст —
	// он появляется только парой строк выше. Без этого казахская часть договора
	// уходила бы с пустой предоплатой и падала на strict-проверке.
	buildKZTextPlaceholders(ph)
}

// prepaymentShare — доля первого платежа по графику договора. Если взнос в
// сделке не указан, в договор с графиком платежей идёт первый платёж по
// графику, а не вся сумма (вся сумма — только для договора 100%).
func prepaymentShare(docType string) int {
	switch docType {
	case "contract_paid_50_50_ru":
		return 50
	case "contract_ukaby_30_35_35":
		return 30
	case "contract_paid_25x4":
		return 25
	}
	return 0
}

// applyManualFieldPlaceholders — поля, которые менеджер вводит сам в окне
// создания документа (бланки 14.12.2026): даты приходят из календаря как
// ГГГГ-ММ-ДД и пишутся словами, суммы — цифрами и прописью.
func applyManualFieldPlaceholders(ph map[string]string) {
	for _, k := range []string{"PAUSE_START_DATE_TEXT", "PAUSE_END_DATE_TEXT", "APPOINTMENT_DATE_TEXT", "RETURN_DATE_TEXT"} {
		raw := strings.TrimSpace(ph[k])
		if raw == "" || strings.Contains(raw, "«") {
			continue
		}
		if tm, ok := parseFlexibleDate(raw); ok {
			ph[k] = fmt.Sprintf("«%02d» %s %d года", tm.Day(), ruMonthGenitive(tm.Month()), tm.Year())
		}
	}
	for _, base := range []string{"PAYMENT_AMOUNT", "CASH_AMOUNT", "TRANSFER_AMOUNT"} {
		raw := strings.TrimSpace(ph[base+"_NUM"])
		if raw == "" {
			continue
		}
		tenge, tiyn, formatted, err := NormalizeMoney(raw)
		if err != nil {
			continue
		}
		ph[base+"_NUM"] = formatted
		if strings.TrimSpace(ph[base+"_TEXT"]) == "" {
			ph[base+"_TEXT"] = amountToRuWords(tenge, tiyn)
		}
	}
	if strings.TrimSpace(ph["PAUSE_DAYS_TEXT"]) == "" {
		if n, err := strconv.Atoi(strings.TrimSpace(ph["PAUSE_DAYS"])); err == nil && n > 0 {
			ph["PAUSE_DAYS_TEXT"] = numToRuWordsInt(int64(n))
		}
	}
}

// handwrittenBlank — черта на месте поля, которое осталось пустым: документ
// печатают, и пустое место дописывают от руки.
func handwrittenBlank(key string) string {
	switch {
	case strings.HasSuffix(key, "_DAY"), strings.HasSuffix(key, "_HOUR"), strings.HasSuffix(key, "_MINUTE"):
		return "____"
	case strings.HasSuffix(key, "_YEAR"):
		return "______"
	case strings.HasSuffix(key, "_NUMBER"):
		return "__________"
	}
	return "____________________"
}

var reasonFlagKeyRE = regexp.MustCompile(`_R\d+$`)

// fillHandwrittenBlanks подставляет черты вместо пустых полей шаблона.
// KEY__LINE — дополнительная строка под ответ: пустая, если KEY заполнен,
// иначе черта.
func fillHandwrittenBlanks(ph map[string]string, templateKeys []string) {
	// строки KEY__LINE решаются по исходным значениям — до того, как пустой
	// KEY станет чертой
	filled := make(map[string]bool, len(templateKeys))
	for _, k := range templateKeys {
		if base, ok := strings.CutSuffix(k, "__LINE"); ok {
			filled[k] = strings.TrimSpace(ph[base]) != ""
		}
	}
	for _, k := range templateKeys {
		if _, ok := strings.CutSuffix(k, "__LINE"); ok {
			if filled[k] {
				ph[k] = ""
			} else {
				ph[k] = "________________________________________"
			}
			continue
		}
		if reasonFlagKeyRE.MatchString(k) {
			continue
		}
		if strings.TrimSpace(ph[k]) == "" {
			ph[k] = handwrittenBlank(k)
		}
	}
}

// applyUKABY303535Placeholders adds 30%/35%/35% payment split placeholders.
// Amounts are calculated from DEAL_TOTAL_KZT unless already set via extra.
func applyUKABY303535Placeholders(ph map[string]string) {
	raw := strings.TrimSpace(ph["DEAL_TOTAL_KZT"])
	if raw == "" {
		return
	}
	tenge, tiyn, _, err := NormalizeMoney(raw)
	if err != nil || tenge <= 0 {
		return
	}
	total := tenge*100 + tiyn // в тиынах

	setPayment := func(numKey, textKey, textKZKey string, amount int64) {
		if strings.TrimSpace(ph[numKey]) != "" {
			return // уже задано через extra — не перезаписываем
		}
		t := amount / 100
		ty := amount % 100
		ph[numKey] = fmt.Sprintf("%s.%02d", formatAmountWithSpaces(t), ty)
		if strings.TrimSpace(ph[textKey]) == "" {
			ph[textKey] = amountToRuWords(t, ty)
		}
		if strings.TrimSpace(ph[textKZKey]) == "" {
			ph[textKZKey] = amountToKzWords(t, ty)
		}
	}

	p30 := total * 30 / 100
	p35a := total * 35 / 100
	p35b := total - p30 - p35a // остаток гарантирует что сумма точная

	setPayment("PREPAYMENT_30", "PREPAYMENT_30_TEXT", "PREPAYMENT_30_TEXT_KZ", p30)
	setPayment("PAYMENT_35_DAY15", "PAYMENT_35_DAY15_TEXT", "PAYMENT_35_DAY15_TEXT_KZ", p35a)
	setPayment("PAYMENT_35_DAY30", "PAYMENT_35_DAY30_TEXT", "PAYMENT_35_DAY30_TEXT_KZ", p35b)

	// алиасы для совместимости с шаблоном
	if strings.TrimSpace(ph["DEAL_PREPAY_KZT"]) == "" {
		ph["DEAL_PREPAY_KZT"] = ph["PREPAYMENT_30"]
	}
	if strings.TrimSpace(ph["DEAL_PREPAY_KZT_TEXT"]) == "" {
		ph["DEAL_PREPAY_KZT_TEXT"] = ph["PREPAYMENT_30_TEXT"]
	}
}

// applyUKABYC01Placeholders adds С-01 extension addendum placeholders.
// Extension is fixed: 12 months additional, 30 months total.
func applyUKABYC01Placeholders(ph map[string]string) {
	if strings.TrimSpace(ph["ADDENDUM_NUMBER"]) == "" {
		ph["ADDENDUM_NUMBER"] = "С-01"
	}
	if strings.TrimSpace(ph["EXTENSION_MONTHS"]) == "" {
		ph["EXTENSION_MONTHS"] = "12"
	}
	if strings.TrimSpace(ph["TOTAL_MONTHS"]) == "" {
		ph["TOTAL_MONTHS"] = "30"
	}
	// MAIN_CONTRACT_NUMBER и MAIN_CONTRACT_DATE_TEXT уже выставлены через applyPlaceholderAliases
}

// applyUKABYK01Placeholders adds К-01 Korea addendum placeholders.
// Fixed amounts: 1 600 000 tenge additional fee, 500 000 tenge non-refundable base.
func applyUKABYK01Placeholders(ph map[string]string) {
	if strings.TrimSpace(ph["ADDENDUM_NUMBER"]) == "" {
		ph["ADDENDUM_NUMBER"] = "К-01"
	}

	const additionalTenge int64 = 1_600_000
	const baseTenge int64 = 500_000

	if strings.TrimSpace(ph["KOREA_ADDITIONAL_PAYMENT"]) == "" {
		ph["KOREA_ADDITIONAL_PAYMENT"] = fmt.Sprintf("%s.00", formatAmountWithSpaces(additionalTenge))
	}
	if strings.TrimSpace(ph["KOREA_ADDITIONAL_PAYMENT_TEXT"]) == "" {
		ph["KOREA_ADDITIONAL_PAYMENT_TEXT"] = amountToRuWords(additionalTenge, 0)
	}
	if strings.TrimSpace(ph["KOREA_ADDITIONAL_PAYMENT_TEXT_KZ"]) == "" {
		ph["KOREA_ADDITIONAL_PAYMENT_TEXT_KZ"] = amountToKzWords(additionalTenge, 0)
	}
	if strings.TrimSpace(ph["KOREA_BASE_PAYMENT"]) == "" {
		ph["KOREA_BASE_PAYMENT"] = fmt.Sprintf("%s.00", formatAmountWithSpaces(baseTenge))
	}
	if strings.TrimSpace(ph["KOREA_BASE_PAYMENT_TEXT"]) == "" {
		ph["KOREA_BASE_PAYMENT_TEXT"] = amountToRuWords(baseTenge, 0)
	}
	if strings.TrimSpace(ph["KOREA_BASE_PAYMENT_TEXT_KZ"]) == "" {
		ph["KOREA_BASE_PAYMENT_TEXT_KZ"] = amountToKzWords(baseTenge, 0)
	}

	// KOREA_FEE_KZT — общая сумма (сделка) уже выставлена в ensureBasePlaceholderKeys
}

// numToRuWordsInt: 1600000 -> "один миллион шестьсот тысяч"
func numToRuWordsInt(n int64) string {
	if n == 0 {
		return "ноль"
	}
	if n < 0 {
		return "минус " + numToRuWordsInt(-n)
	}

	type triadForm struct {
		one, two, five string
		female         bool
	}

	unitsMale := []string{"", "один", "два", "три", "четыре", "пять", "шесть", "семь", "восемь", "девять"}
	unitsFemale := []string{"", "одна", "две", "три", "четыре", "пять", "шесть", "семь", "восемь", "девять"}
	teens := []string{"десять", "одиннадцать", "двенадцать", "тринадцать", "четырнадцать", "пятнадцать", "шестнадцать", "семнадцать", "восемнадцать", "девятнадцать"}
	tens := []string{"", "десять", "двадцать", "тридцать", "сорок", "пятьдесят", "шестьдесят", "семьдесят", "восемьдесят", "девяносто"}
	hundreds := []string{"", "сто", "двести", "триста", "четыреста", "пятьсот", "шестьсот", "семьсот", "восемьсот", "девятьсот"}

	forms := []triadForm{
		{"", "", "", false}, // единицы (тенге)
		{"тысяча", "тысячи", "тысяч", true},            // тысячи
		{"миллион", "миллиона", "миллионов", false},    // миллионы
		{"миллиард", "миллиарда", "миллиардов", false}, // миллиарды (с запасом)
	}

	var parts []string
	triadIndex := 0

	for n > 0 && triadIndex < len(forms) {
		triad := int(n % 1000)
		n /= 1000

		if triad == 0 {
			triadIndex++
			continue
		}

		h := triad / 100
		t := (triad / 10) % 10
		u := triad % 10

		var triadWords []string

		if h > 0 {
			triadWords = append(triadWords, hundreds[h])
		}
		if t == 1 { // 10–19
			triadWords = append(triadWords, teens[u])
		} else {
			if t > 0 {
				triadWords = append(triadWords, tens[t])
			}
			if u > 0 {
				if forms[triadIndex].female {
					triadWords = append(triadWords, unitsFemale[u])
				} else {
					triadWords = append(triadWords, unitsMale[u])
				}
			}
		}

		// форма слова "тысяча/тысячи/тысяч", "миллион/..." и т.д.
		if triadIndex > 0 {
			var formWord string
			if t == 1 { // 10-19 -> всегда "тысяч", "миллионов"
				formWord = forms[triadIndex].five
			} else {
				switch u {
				case 1:
					formWord = forms[triadIndex].one
				case 2, 3, 4:
					formWord = forms[triadIndex].two
				default:
					formWord = forms[triadIndex].five
				}
			}
			if formWord != "" {
				triadWords = append(triadWords, formWord)
			}
		}

		parts = append([]string{strings.Join(triadWords, " ")}, parts...)
		triadIndex++
	}

	return strings.TrimSpace(strings.Join(parts, " "))
}
