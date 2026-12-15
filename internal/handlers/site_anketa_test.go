package handlers

import (
	"encoding/json"
	"strings"
	"testing"

	"turcompany/internal/repositories"
)

func TestParseSiteProfile(t *testing.T) {
	var p siteProfile
	raw := `{"middle_name":"Ерланович","iin":"990101300777","birth_date":"1999-01-01","sex":"Мужской",
		"marital":"Женат","education":"Высшее","children":[{"name":"Али","birth_date":"2022-03-01"}],
		"driver_license":{"category":"B","experience":"5 лет"},"height":180,"weight":"80 кг","instagram":"@x"}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	var errs []string
	a, fields := parseSiteProfile(&p, "", func(f, r string) { errs = append(errs, f+": "+r) })
	if len(errs) > 0 {
		t.Fatalf("ошибки: %v", errs)
	}
	if a.Sex != "male" || a.Marital != "married" || a.EducationLevel != "higher" || a.Height != 180 || a.Weight != 80 ||
		a.Instagram != "x" || a.Children != "Али, дата рождения: 2022-03-01" || a.HasChildren == nil || !*a.HasChildren {
		t.Fatalf("анкета: %+v", a)
	}
	if len(a.Extra) != 1 || !strings.Contains(a.Extra[0], "Стаж") || len(fields) == 0 {
		t.Fatalf("доп. поля: %v / %v", a.Extra, fields)
	}

	p = siteProfile{BirthDate: "01.01.1999", Sex: "?", IIN: "123"}
	errs = nil
	parseSiteProfile(&p, "", func(f, r string) { errs = append(errs, f) })
	if len(errs) != 3 {
		t.Fatalf("ожидались 3 ошибки: %v", errs)
	}
}

func TestSiteLeadResultPendingJSON(t *testing.T) {
	b, _ := json.Marshal(repositories.SiteLeadResult{LeadID: 5, ContactPending: true})
	if !strings.Contains(string(b), `"contact_id":null`) || !strings.Contains(string(b), `"contact_status":"pending_approval"`) {
		t.Fatalf("ответ: %s", b)
	}
	var back repositories.SiteLeadResult
	if err := json.Unmarshal(b, &back); err != nil || !back.ContactPending || back.LeadID != 5 {
		t.Fatalf("повтор: %+v %v", back, err)
	}
	b, _ = json.Marshal(repositories.SiteLeadResult{LeadID: 5, ContactID: 7})
	if strings.Contains(string(b), "contact_status") || !strings.Contains(string(b), `"contact_id":7`) {
		t.Fatalf("обычный ответ: %s", b)
	}
}
