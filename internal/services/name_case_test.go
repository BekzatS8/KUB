package services

import "testing"

func TestCapitalizeName(t *testing.T) {
	cases := map[string]string{
		"юсупов улугбек фархадович": "Юсупов Улугбек Фархадович",
		"  абдуллаева-ким  ая ":     "Абдуллаева-Ким Ая",
		"МакДональд":                "МакДональд",
		"әлібек ұлы":                "Әлібек Ұлы",
		"o'connor":                  "O'Connor",
		"":                          "",
	}
	for in, want := range cases {
		if got := CapitalizeName(in); got != want {
			t.Errorf("CapitalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}
