package handlers

import (
	"encoding/json"
	"testing"

	"turcompany/internal/services"
)

func TestSiteBranchCode(t *testing.T) {
	cases := map[string]string{
		"Шымкент":         "shymkent",
		"Алматы":          "almaty",
		"VISARIO Шымкент": "visario-shymkent",
		"Branch 5":        "branch-5",
		"  Тараз  ":       "taraz",
	}
	for in, want := range cases {
		if got := siteBranchCode(in); got != want {
			t.Errorf("siteBranchCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSitePhone(t *testing.T) {
	ok := map[string]string{
		"+77001234567":      "+77001234567",
		"87001234567":       "+77001234567",
		"8 (700) 123-45-67": "+77001234567",
		"7001234567":        "+77001234567",
	}
	for in, want := range ok {
		got, valid := sitePhone(in)
		if !valid || got != want {
			t.Errorf("sitePhone(%q) = %q,%v, want %q", in, got, valid, want)
		}
	}
	for _, bad := range []string{"", "123", "+1 202 555 0100 1", "97001234567"} {
		if _, valid := sitePhone(bad); valid {
			t.Errorf("sitePhone(%q) should be invalid", bad)
		}
	}
}

func TestSiteVacancy(t *testing.T) {
	cases := map[string]string{
		`null`:                         "",
		`"Сварщик"`:                    "Сварщик",
		`{"title":"Сварщик","id":152}`: "Сварщик (№ 152 на сайте)",
		`{"name":"Повар"}`:             "Повар",
	}
	for in, want := range cases {
		got, ok := siteVacancy(json.RawMessage(in))
		if !ok || got != want {
			t.Errorf("siteVacancy(%s) = %q,%v, want %q", in, got, ok, want)
		}
	}
	if _, ok := siteVacancy(json.RawMessage(`[1,2]`)); ok {
		t.Error("array vacancy should be rejected")
	}
}

func TestSiteSignature(t *testing.T) {
	// HMAC-SHA256 с ключом "secret" от строки "1796882700.{}".
	got := services.SiteSignature("secret", "1796882700", []byte("{}"))
	if want := "sha256=fc7d37422bb43c5a3cace897ed9a7a3d336d73405717ad30c68d8bbb29f35d57"; got != want {
		t.Fatalf("SiteSignature = %q, want %q", got, want)
	}
}

func TestParseEventID(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "evt_15": 15, "15": 15} {
		got, ok := parseEventID(in)
		if !ok || got != want {
			t.Errorf("parseEventID(%q) = %d,%v", in, got, ok)
		}
	}
	if _, ok := parseEventID("evt_x"); ok {
		t.Error("evt_x should be invalid")
	}
}
