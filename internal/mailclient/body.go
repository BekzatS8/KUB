package mailclient

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // windows-1251, koi8-r и т.п.
	"github.com/emersion/go-message/mail"
	"github.com/microcosm-cc/bluemonday"
)

// Attachment — вложение письма (сами данные — по запросу, через Attachment()).
type Attachment struct {
	Index       int    `json:"index"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
}

// Body — разобранное письмо.
type Body struct {
	Text            string
	HTML            string // уже очищенный HTML
	HasRemoteImages bool
	Attachments     []Attachment
	References      string
}

// Маленькие картинки внутри письма (cid:) встраиваются прямо в HTML.
const (
	maxInlineImage = 512 << 10
	maxInlineTotal = 3 << 20
)

type part struct {
	contentType string
	filename    string
	contentID   string
	inline      bool
	isText      bool
	data        []byte
}

func readParts(raw []byte) (*mail.Header, []part, error) {
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) {
		return nil, nil, fmt.Errorf("parse message: %w", err)
	}
	var parts []part
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if message.IsUnknownCharset(err) {
				continue
			}
			// Битое письмо: показываем то, что успели прочитать.
			break
		}
		var pt part
		switch h := p.Header.(type) {
		case *mail.InlineHeader:
			ct, params, _ := h.ContentType()
			pt.contentType = strings.ToLower(ct)
			pt.contentID = strings.Trim(h.Get("Content-Id"), "<> ")
			pt.isText = strings.HasPrefix(pt.contentType, "text/plain") || strings.HasPrefix(pt.contentType, "text/html")
			if name := params["name"]; name != "" && !pt.isText {
				pt.filename = name
			}
			disp, _, _ := h.ContentDisposition()
			pt.inline = disp != "attachment"
			if disp == "attachment" {
				pt.isText = false
				if pt.filename == "" {
					pt.filename = params["name"]
				}
			}
		case *mail.AttachmentHeader:
			ct, _, _ := h.ContentType()
			pt.contentType = strings.ToLower(ct)
			pt.filename, _ = h.Filename()
			pt.contentID = strings.Trim(h.Get("Content-Id"), "<> ")
			disp, _, _ := h.ContentDisposition()
			pt.inline = disp == "inline"
		default:
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(p.Body, 50<<20))
		pt.data = data
		parts = append(parts, pt)
	}
	return &mr.Header, parts, nil
}

// splitParts делит части письма на текст, HTML и вложения (с номерами).
// Номер вложения стабилен для одного и того же письма — по нему его скачивают.
func splitParts(parts []part) (text, html string, atts []part) {
	gotText, gotHTML := false, false
	for _, p := range parts {
		switch {
		case p.isText && strings.HasPrefix(p.contentType, "text/plain") && !gotText:
			text, gotText = toUTF8(p.data), true
		case p.isText && strings.HasPrefix(p.contentType, "text/html") && !gotHTML:
			html, gotHTML = toUTF8(p.data), true
		default:
			atts = append(atts, p)
		}
	}
	return text, html, atts
}

// Parse разбирает письмо: текст, очищенный HTML, список вложений.
func Parse(raw []byte) (*Body, error) {
	hdr, parts, err := readParts(raw)
	if err != nil {
		return nil, err
	}
	b := &Body{}
	if hdr != nil {
		b.References = hdr.Get("References")
	}
	var atts []part
	b.Text, b.HTML, atts = splitParts(parts)
	cids := map[string]string{} // cid → data: URI
	inlineTotal := 0
	for idx, p := range atts {
		if p.contentID != "" && strings.HasPrefix(p.contentType, "image/") && len(p.data) <= maxInlineImage && inlineTotal+len(p.data) <= maxInlineTotal {
			cids[p.contentID] = "data:" + p.contentType + ";base64," + base64.StdEncoding.EncodeToString(p.data)
			inlineTotal += len(p.data)
			if p.inline && p.filename == "" && b.HTML != "" {
				continue // картинка внутри текста — в список вложений не попадает
			}
		}
		name := p.filename
		if name == "" {
			name = defaultName(p.contentType, idx)
		}
		b.Attachments = append(b.Attachments, Attachment{Index: idx, Filename: name, ContentType: p.contentType, Size: len(p.data)})
	}
	if b.HTML != "" {
		html := b.HTML
		for cid, uri := range cids {
			html = strings.ReplaceAll(html, "cid:"+cid, uri)
		}
		b.HTML, b.HasRemoteImages = SanitizeHTML(html)
	}
	return b, nil
}

// AttachmentData — содержимое вложения по номеру из Body.Attachments.
func AttachmentData(raw []byte, index int) (*Attachment, []byte, error) {
	_, parts, err := readParts(raw)
	if err != nil {
		return nil, nil, err
	}
	_, _, atts := splitParts(parts)
	if index < 0 || index >= len(atts) {
		return nil, nil, ErrNotFound
	}
	p := atts[index]
	name := p.filename
	if name == "" {
		name = defaultName(p.contentType, index)
	}
	return &Attachment{Index: index, Filename: name, ContentType: p.contentType, Size: len(p.data)}, p.data, nil
}

func defaultName(ct string, idx int) string {
	ext := ""
	if exts, _ := mime.ExtensionsByType(ct); len(exts) > 0 {
		ext = exts[0]
	}
	return fmt.Sprintf("вложение-%d%s", idx+1, ext)
}

func toUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "�")
}

var (
	reTags     = regexp.MustCompile(`(?s)<(script|style)[^>]*>.*?</(script|style)>|<[^>]+>`)
	reSpaces   = regexp.MustCompile(`\s+`)
	reRemote   = regexp.MustCompile(`(?i)(src|background)\s*=\s*["']?\s*(https?:)?//|url\(\s*["']?\s*(https?:)?//`)
	htmlPolicy = newPolicy()
)

func newPolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowAttrs("style").Globally()
	p.AllowAttrs("width", "height", "align", "valign", "bgcolor", "border", "cellpadding", "cellspacing", "colspan", "rowspan", "dir").Globally()
	p.AllowElements("center", "font", "span", "div")
	p.AllowAttrs("color", "face", "size").OnElements("font")
	p.AllowDataURIImages()
	p.AllowAttrs("background").OnElements("table", "td", "body")
	p.RequireNoFollowOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
}

// SanitizeHTML убирает из HTML письма скрипты и опасное; второе значение —
// есть ли картинки с чужих серверов (их интерфейс показывает по кнопке).
func SanitizeHTML(html string) (string, bool) {
	clean := htmlPolicy.Sanitize(html)
	return clean, reRemote.MatchString(clean)
}

// Snippet — начало текста письма для списка.
func Snippet(b *Body, n int) string {
	src := b.Text
	if strings.TrimSpace(src) == "" {
		src = reTags.ReplaceAllString(b.HTML, " ")
	}
	src = strings.TrimSpace(reSpaces.ReplaceAllString(src, " "))
	r := []rune(src)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return src
}
