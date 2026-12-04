package mailclient

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"strings"
	"time"

	"gopkg.in/gomail.v2"
)

// OutAttachment — файл, прикладываемый к письму.
type OutAttachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Outgoing — письмо к отправке.
type Outgoing struct {
	From        Address
	To, Cc, Bcc []Address
	Subject     string
	Text        string
	HTML        string
	InReplyTo   string
	References  string
	Attachments []OutAttachment
}

// Built — собранное письмо: само сообщение для отправки и его текст для
// копии в «Отправленных».
type Built struct {
	msg        *gomail.Message
	Raw        []byte
	MessageID  string
	Recipients []string
}

// ErrNoRecipients — некому отправлять.
var ErrNoRecipients = errors.New("mail: no recipients")

// ParseAddressList разбирает строку адресов через запятую или точку с запятой.
func ParseAddressList(s string) ([]Address, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ";", ","))
	if s == "" {
		return nil, nil
	}
	list, err := mail.ParseAddressList(s)
	if err != nil {
		return nil, fmt.Errorf("неверный адрес: %w", err)
	}
	out := make([]Address, 0, len(list))
	for _, a := range list {
		out = append(out, Address{Name: a.Name, Email: strings.ToLower(a.Address)})
	}
	return out, nil
}

func newMessageID(from string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	domain := "localhost"
	if i := strings.LastIndex(from, "@"); i >= 0 && i < len(from)-1 {
		domain = from[i+1:]
	}
	return fmt.Sprintf("<%s.%d@%s>", hex.EncodeToString(b), time.Now().Unix(), domain)
}

// bracketID — Message-ID в угловых скобках (IMAP отдаёт его без них).
func bracketID(id string) string {
	id = strings.Trim(strings.TrimSpace(id), "<>")
	if id == "" {
		return ""
	}
	return "<" + id + ">"
}

// Build собирает письмо.
func Build(o Outgoing) (*Built, error) {
	if len(o.To)+len(o.Cc)+len(o.Bcc) == 0 {
		return nil, ErrNoRecipients
	}
	m := gomail.NewMessage(gomail.SetCharset("UTF-8"))
	m.SetAddressHeader("From", o.From.Email, o.From.Name)
	fmtList := func(list []Address) []string {
		out := make([]string, 0, len(list))
		for _, a := range list {
			out = append(out, m.FormatAddress(a.Email, a.Name))
		}
		return out
	}
	if len(o.To) > 0 {
		m.SetHeader("To", fmtList(o.To)...)
	}
	if len(o.Cc) > 0 {
		m.SetHeader("Cc", fmtList(o.Cc)...)
	}
	if len(o.Bcc) > 0 {
		m.SetHeader("Bcc", fmtList(o.Bcc)...)
	}
	m.SetHeader("Subject", o.Subject)
	id := newMessageID(o.From.Email)
	m.SetHeader("Message-ID", id)
	m.SetDateHeader("Date", time.Now())
	m.SetHeader("X-Mailer", "KUB CRM")
	if irt := bracketID(o.InReplyTo); irt != "" {
		m.SetHeader("In-Reply-To", irt)
		refs := strings.TrimSpace(o.References)
		if !strings.Contains(refs, irt) {
			refs = strings.TrimSpace(refs + " " + irt)
		}
		m.SetHeader("References", refs)
	}
	text := o.Text
	if text == "" && o.HTML == "" {
		text = " "
	}
	if text != "" {
		m.SetBody("text/plain", text)
		if o.HTML != "" {
			m.AddAlternative("text/html", o.HTML)
		}
	} else {
		m.SetBody("text/html", o.HTML)
	}
	for _, a := range o.Attachments {
		data := a.Data
		ct := a.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		m.Attach(a.Filename,
			gomail.SetCopyFunc(func(w io.Writer) error { _, err := w.Write(data); return err }),
			gomail.SetHeader(map[string][]string{"Content-Type": {ct}}),
		)
	}
	var buf bytes.Buffer
	if _, err := m.WriteTo(&buf); err != nil {
		return nil, fmt.Errorf("build message: %w", err)
	}
	rcpts := make([]string, 0)
	for _, l := range [][]Address{o.To, o.Cc, o.Bcc} {
		for _, a := range l {
			rcpts = append(rcpts, a.Email)
		}
	}
	return &Built{msg: m, Raw: buf.Bytes(), MessageID: id, Recipients: rcpts}, nil
}

func smtpDialer(acc Account) *gomail.Dialer {
	user := acc.Username
	if user == "" {
		user = acc.Email
	}
	d := gomail.NewDialer(acc.SMTP.Host, acc.SMTP.Port, user, acc.Password)
	d.SSL = strings.EqualFold(acc.SMTP.Security, SecuritySSL)
	d.TLSConfig = &tls.Config{ServerName: acc.SMTP.Host, MinVersion: tls.VersionTLS12}
	d.LocalName = "kubcrm"
	return d
}

func smtpErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.Contains(msg, "535") || strings.Contains(msg, "534") || strings.Contains(strings.ToLower(msg), "authentication") {
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	var tp interface{ Temporary() bool }
	if errors.As(err, &tp) || strings.Contains(msg, "dial tcp") || strings.Contains(msg, "timeout") {
		return fmt.Errorf("%w: %v", ErrConnect, err)
	}
	return err
}

// Send отправляет собранное письмо через SMTP-сервер ящика.
func Send(acc Account, b *Built) error {
	return smtpErr(smtpDialer(acc).DialAndSend(b.msg))
}

// CheckSMTP проверяет, что сервер отправки принимает логин и пароль.
func CheckSMTP(acc Account) error {
	s, err := smtpDialer(acc).Dial()
	if err != nil {
		return smtpErr(err)
	}
	return s.Close()
}

