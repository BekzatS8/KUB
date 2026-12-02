package services

import "testing"

// Замечание 02.12.2026: файлы во внутреннем чате — фото, видео, голосовые,
// документы с русскими именами.
func TestSanitizeAttachmentName(t *testing.T) {
	cases := []struct {
		in, name, ext string
		ok            bool
	}{
		{"Паспорт клиента.pdf", "Паспорт клиента.pdf", ".pdf", true},
		{"IMG_2024.12.02.JPG", "IMG_2024.12.02.JPG", ".jpg", true},
		{`C:\fakepath\voice.weba`, "voice.weba", ".weba", true},
		{"../../etc/passwd.txt", "passwd.txt", ".txt", true},
		{"a<b>.mp4", "a_b_.mp4", ".mp4", true},
		{"noext", "", "", false},
		{".bashrc", "", "", false},
	}
	for _, tc := range cases {
		name, ext, err := sanitizeAttachmentName(tc.in)
		if (err == nil) != tc.ok {
			t.Fatalf("%q: err=%v, want ok=%v", tc.in, err, tc.ok)
		}
		if tc.ok && (name != tc.name || ext != tc.ext) {
			t.Fatalf("%q: got (%q, %q), want (%q, %q)", tc.in, name, ext, tc.name, tc.ext)
		}
	}
	for _, ext := range []string{".mp4", ".weba", ".ogg", ".m4a", ".png", ".docx", ".xls"} {
		if _, ok := allowedAttachmentTypes()[ext]; !ok {
			t.Fatalf("%s must be allowed", ext)
		}
	}
	for _, ext := range []string{".html", ".svg", ".exe", ".js"} {
		if _, ok := allowedAttachmentTypes()[ext]; ok {
			t.Fatalf("%s must not be allowed", ext)
		}
	}
}
