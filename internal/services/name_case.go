package services

import (
	"strings"
	"unicode"
)

// CapitalizeName — первая буква каждой части ФИО заглавная: «юсупов улугбек»
// → «Юсупов Улугбек», «абдуллаева-ким» → «Абдуллаева-Ким» (замечание
// 17.12.2026). Остальные буквы не трогаем: «МакДональд» остаётся как есть.
func CapitalizeName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return s
	}
	rs := []rune(s)
	start := true
	for i, r := range rs {
		if r == ' ' || r == '-' || r == '\'' || r == '’' {
			start = true
			continue
		}
		if start && unicode.IsLower(r) {
			rs[i] = unicode.ToUpper(r)
		}
		start = false
	}
	return string(rs)
}
