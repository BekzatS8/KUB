// Package devserver — тестовый почтовый сервер в памяти (IMAP + SMTP) для
// локальной разработки и тестов модуля «Почта». Письмо, отправленное на адрес
// любого заведённого ящика, сразу попадает в его «Входящие». Не для прода.
package devserver

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

// Server — запущенный тестовый сервер.
type Server struct {
	IMAPAddr string
	SMTPAddr string

	mu    sync.Mutex
	mem   *imapmemserver.Server
	users map[string]*imapmemserver.User
	pass  map[string]string
	imap  *imapserver.Server
	smtp  *smtp.Server
}

// Start поднимает сервер. Адреса вида "127.0.0.1:0" — свободный порт.
func Start(imapAddr, smtpAddr string) (*Server, error) {
	s := &Server{mem: imapmemserver.New(), users: map[string]*imapmemserver.User{}, pass: map[string]string{}}

	iln, err := net.Listen("tcp", imapAddr)
	if err != nil {
		return nil, err
	}
	sln, err := net.Listen("tcp", smtpAddr)
	if err != nil {
		iln.Close()
		return nil, err
	}
	s.IMAPAddr, s.SMTPAddr = iln.Addr().String(), sln.Addr().String()

	s.imap = imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return s.mem.NewSession(), nil, nil
		},
		// Как у Dovecot хостинга: IMAP4rev1 + MOVE/UIDPLUS.
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}, imap.CapSpecialUse: {}},
		InsecureAuth: true,
		Logger:       log.New(io.Discard, "", 0),
	})
	go func() { _ = s.imap.Serve(iln) }()

	s.smtp = smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) { return &smtpSession{srv: s}, nil }))
	s.smtp.Domain = "localhost"
	s.smtp.AllowInsecureAuth = true
	s.smtp.ReadTimeout = time.Minute
	s.smtp.WriteTimeout = time.Minute
	s.smtp.MaxMessageBytes = 30 << 20
	go func() { _ = s.smtp.Serve(sln) }()
	return s, nil
}

// Close останавливает сервер.
func (s *Server) Close() {
	_ = s.imap.Close()
	_ = s.smtp.Close()
}

// AddUser заводит ящик с папками как у обычного почтового сервера.
func (s *Server) AddUser(email, password string) {
	email = strings.ToLower(email)
	u := imapmemserver.NewUser(email, password)
	_ = u.Create("INBOX", nil)
	for name, attr := range map[string]imap.MailboxAttr{
		"Sent": imap.MailboxAttrSent, "Drafts": imap.MailboxAttrDrafts,
		"Trash": imap.MailboxAttrTrash, "Junk": imap.MailboxAttrJunk,
	} {
		_ = u.Create(name, &imap.CreateOptions{SpecialUse: []imap.MailboxAttr{attr}})
	}
	s.mem.AddUser(u)
	s.mu.Lock()
	s.users[email], s.pass[email] = u, password
	s.mu.Unlock()
}

type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return l.Reader.Size() }

// Deliver кладёт письмо во «Входящие» ящика.
func (s *Server) Deliver(email string, raw []byte) error {
	s.mu.Lock()
	u := s.users[strings.ToLower(email)]
	s.mu.Unlock()
	if u == nil {
		return fmt.Errorf("devserver: no mailbox %s", email)
	}
	_, err := u.Append("INBOX", literal{bytes.NewReader(raw)}, &imap.AppendOptions{Time: time.Now()})
	return err
}

func (s *Server) checkLogin(user, password string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pass[strings.ToLower(user)]
	return ok && p == password
}

type smtpSession struct {
	srv   *Server
	authd bool
	rcpts []string
}

func (ss *smtpSession) AuthMechanisms() []string { return []string{sasl.Plain} }

func (ss *smtpSession) Auth(mech string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(identity, username, password string) error {
		if !ss.srv.checkLogin(username, password) {
			return &smtp.SMTPError{Code: 535, EnhancedCode: smtp.EnhancedCode{5, 7, 8}, Message: "Authentication credentials invalid"}
		}
		ss.authd = true
		return nil
	}), nil
}

func (ss *smtpSession) Mail(from string, _ *smtp.MailOptions) error {
	if !ss.authd {
		return &smtp.SMTPError{Code: 530, Message: "authentication required"}
	}
	return nil
}

func (ss *smtpSession) Rcpt(to string, _ *smtp.RcptOptions) error {
	ss.rcpts = append(ss.rcpts, to)
	return nil
}

func (ss *smtpSession) Data(r io.Reader) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	for _, to := range ss.rcpts {
		// Чужие адреса тестовый сервер просто «отправляет» в никуда.
		_ = ss.srv.Deliver(to, raw)
	}
	return nil
}

func (ss *smtpSession) Reset()        { ss.rcpts = nil }
func (ss *smtpSession) Logout() error { return nil }
