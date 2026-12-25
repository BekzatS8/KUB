package handlers

import (
	"reflect"
	"testing"
	"time"

	"turcompany/internal/models"
)

// Каждое обязательное (не-указательное) поле формы должно заполняться из
// клиента — иначе заявка от старой формы сотрёт его при одобрении.
func TestUpdateRequestFromClientCoversAllPlainFields(t *testing.T) {
	d := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	c := &models.Client{}
	cv := reflect.ValueOf(c).Elem()
	for i := 0; i < cv.NumField(); i++ {
		f := cv.Field(i)
		if !f.CanSet() {
			continue
		}
		switch f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Ptr:
			if f.Type() == reflect.TypeOf(&d) {
				f.Set(reflect.ValueOf(&d))
			}
		}
	}
	req := updateRequestFromClient(c)
	rv := reflect.ValueOf(req)
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Field(i)
		if f.Kind() == reflect.String && f.String() == "" {
			t.Errorf("поле %s не заполняется из клиента", rv.Type().Field(i).Name)
		}
	}
}

func TestApplyClientEditPayloadKeepsAbsentAndAppliesAll(t *testing.T) {
	dl := time.Date(2019, 3, 4, 0, 0, 0, 0, time.UTC)
	c := &models.Client{
		ClientType: models.ClientTypeIndividual, Name: "Старое", Phone: "+77000000000",
		DriverLicenseIssueDate: &dl, TelegramUsername: "tg",
	}
	payload := []byte(`{"name":"Колибаба Олег","last_name":"Колибаба","first_name":"Олег",
		"passport_issue_date":"2023-05-17","passport_expire_date":"2033-05-16",
		"id_issue_date":"2021-01-10","id_expire_date":"2031-01-09","birth_date":"1970-02-07",
		"job":"Водитель","height":180,"spouse_name":"Жена","trips_last5_years":"Германия"}`)
	if err := ApplyClientEditPayload(c, payload); err != nil {
		t.Fatal(err)
	}
	day := func(p *time.Time) string {
		if p == nil {
			return ""
		}
		return p.Format("2006-01-02")
	}
	checks := map[string][2]string{
		"паспорт выдан":            {day(c.PassportIssueDate), "2023-05-17"},
		"паспорт до":               {day(c.PassportExpireDate), "2033-05-16"},
		"УЛ выдано":                {day(c.IDIssueDate), "2021-01-10"},
		"УЛ до":                    {day(c.IDExpireDate), "2031-01-09"},
		"дата рождения":            {day(c.BirthDate), "1970-02-07"},
		"работа":                   {c.Job, "Водитель"},
		"супруг(а)":                {c.SpouseName, "Жена"},
		"поездки":                  {c.TripsLast5Years, "Германия"},
		"ВУ выдано (нет в заявке)": {day(c.DriverLicenseIssueDate), "2019-03-04"},
		"телеграм (нет в заявке)":  {c.TelegramUsername, "tg"},
		"телефон (нет в заявке)":   {c.Phone, "+77000000000"},
	}
	for name, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s: получили %q, ждали %q", name, v[0], v[1])
		}
	}
	if c.Height == nil || *c.Height != 180 {
		t.Errorf("рост не применился: %v", c.Height)
	}
}

// Профиль из базы хранит старые значения: если он остаётся в карточке, сервис
// переписывает им новые поля и правка теряется.
func TestApplyClientUpdateDropsLoadedProfile(t *testing.T) {
	c := &models.Client{ClientType: models.ClientTypeIndividual, Job: "Старая",
		IndividualProfile: &models.ClientIndividualProfile{Job: "Старая"}}
	if err := ApplyClientEditPayload(c, []byte(`{"job":"Новая"}`)); err != nil {
		t.Fatal(err)
	}
	if c.IndividualProfile != nil || c.Job != "Новая" {
		t.Errorf("job=%q profile=%+v", c.Job, c.IndividualProfile)
	}
	l := &models.Client{ClientType: models.ClientTypeLegal, Name: "Старое",
		LegalProfile: &models.ClientLegalProfile{CompanyName: "Старое", IBAN: "KZ1"}}
	if err := ApplyClientEditPayload(l, []byte(`{"name":"Новое"}`)); err != nil {
		t.Fatal(err)
	}
	if l.LegalProfile == nil || l.LegalProfile.CompanyName != "Новое" {
		t.Errorf("legal %+v", l.LegalProfile)
	}
}
