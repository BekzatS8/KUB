package services

import (
	"encoding/json"
	"testing"
)

func feedObj(t *testing.T, s string) map[string]any {
	t.Helper()
	m, err := decodeFeedObject(json.RawMessage(s))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func feedFields(list []FeedChange) map[string]FeedChange {
	out := map[string]FeedChange{}
	for _, c := range list {
		out[c.Field] = c
	}
	return out
}

func TestDiffFeedFormIndividual(t *testing.T) {
	cur := feedObj(t, `{"client_type":"individual","name":"Иванов Иван","last_name":"Иванов","first_name":"Иван","phone":"77015550199",
		"birth_date":"1990-01-01T00:00:00Z","height":null,"has_children":null,"children_list":null,"job":"Старая","email":"","trusted_person_phone":""}`)
	same := feedObj(t, `{"client_type":"individual","name":"другое","last_name":" иванов ","first_name":"Иван","phone":"+7 (701) 555-01-99",
		"birth_date":"1990-01-01","height":0,"has_children":false,"children_list":"","job":"Старая","email":"","trusted_person_phone":"+7","unknown":"x"}`)
	if got := diffFeedForm(same, cur); len(got) != 0 {
		t.Fatalf("неизменённая форма дала правки: %+v", got)
	}
	form := feedObj(t, `{"client_type":"individual","last_name":"Петров","first_name":"Иван","phone":"77010000000","job":"","height":180,"_rev":9}`)
	got := feedFields(diffFeedForm(form, cur))
	if len(got) != 4 || got["last_name"].New != "Петров" || got["job"].New != "" || got["height"].New != float64(180) {
		t.Fatalf("got %+v", got)
	}
}

func TestDiffFeedFormLegalMirrors(t *testing.T) {
	cur := feedObj(t, `{"client_type":"legal","name":"ТОО А","bin_iin":"1","phone":"77010000001","actual_address":"","address":"Адрес","contact_info":"Иванов",
		"legal_profile":{"company_name":"ТОО Старое","bin":"1","contact_person_phone":"77010000001","legal_address":"Адрес","contact_person_name":"Иванов","actual_address":"","iban":""}}`)
	form := feedObj(t, `{"name":"ТОО А","bin_iin":"1","phone":"77010000002","actual_address":"Факт","address":"Адрес","contact_info":"Иванов",
		"legal_profile":{"company_name":"ТОО А","bin":"1","contact_person_phone":"77010000002","legal_address":"Адрес","contact_person_name":"Иванов","actual_address":"Факт","iban":"KZ1"}}`)
	got := feedFields(diffFeedForm(form, cur))
	if _, ok := got["legal_profile.company_name"]; ok {
		t.Error("копия названия без правки названия не должна считаться изменением")
	}
	if !got["legal_profile.contact_person_phone"].Mirror || got["phone"].Mirror || !got["actual_address"].Mirror || got["legal_profile.actual_address"].Mirror {
		t.Errorf("копии помечены неверно: %+v", got)
	}
	patch := changesPatch(diffFeedForm(form, cur))
	if lp := patch["legal_profile"].(map[string]any); lp["iban"] != "KZ1" || lp["contact_person_phone"] != "77010000002" {
		t.Errorf("patch %+v", patch)
	}
}

func TestMergeAndConflicts(t *testing.T) {
	prev := []FeedChange{{Field: "phone", Old: "1111", New: "2222"}, {Field: "job", Old: "a", New: "b"}}
	next := []FeedChange{{Field: "job", Old: "a", New: "c"}}
	got := feedFields(mergeFeedChanges(prev, next))
	if len(got) != 2 || got["job"].New != "c" || got["phone"].New != "2222" {
		t.Fatalf("merge %+v", got)
	}
	if !sameFeedChanges(prev, prev) || sameFeedChanges(prev, next) {
		t.Error("sameFeedChanges")
	}
	// job уже «c» — это то, что и просят; phone сменили на третье значение.
	conf := feedConflicts([]FeedChange{prev[0], next[0]}, map[string]any{"phone": "3333", "job": "c"})
	if len(conf) != 1 || conf[0].Field != "phone" {
		t.Fatalf("conflicts %+v", conf)
	}
}

func TestFeedValueText(t *testing.T) {
	for _, c := range []struct {
		field string
		v     any
		want  string
	}{
		{"birth_date", "1990-02-03T00:00:00Z", "03.02.1990"}, {"country", "poland", "Польша"}, {"country", "Марокко", "Марокко"},
		{"amount", float64(1250000), "1 250 000"}, {"has_children", nil, "Нет"}, {"driver_license_categories", []any{"A", "B"}, "A, B"},
		{"job", "", ""}, {"client_id", float64(7), "№7"},
	} {
		if got := feedValueText(c.field, c.v); got != c.want {
			t.Errorf("%s: %q, ждали %q", c.field, got, c.want)
		}
	}
}
