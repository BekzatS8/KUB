// Package mailclient — работа с почтовым ящиком сотрудника по стандартным
// протоколам (IMAP — чтение, SMTP — отправка), как это делает Thunderbird.
// Модуль «Почта» (04.12.2026).
package mailclient

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// Security — защита соединения: ssl (сразу TLS, порты 993/465), starttls
// (порты 143/587) или none (только для локального тестового сервера).
const (
	SecuritySSL      = "ssl"
	SecuritySTARTTLS = "starttls"
	SecurityNone     = "none"
)

// Server — адрес почтового сервера.
type Server struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
}

func (s Server) addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// Account — данные для входа в ящик.
type Account struct {
	Email       string
	DisplayName string
	Username    string
	Password    string
	IMAP        Server
	SMTP        Server
}

// ErrAuth — сервер не принял логин или пароль.
var ErrAuth = errors.New("mail: authentication failed")

// ErrConnect — до сервера не достучаться (адрес, порт, сеть).
var ErrConnect = errors.New("mail: connection failed")

// sessionTimeout — на одну сессию (вход, команды, выход); больше — обрыв.
const sessionTimeout = 3 * time.Minute

// Session — открытое соединение с ящиком по IMAP.
type Session struct {
	c        *imapclient.Client
	conn     net.Conn
	selected string
	readOnly bool
}

// Open подключается к ящику и входит.
func Open(acc Account) (*Session, error) {
	dialer := &net.Dialer{Timeout: 20 * time.Second}
	tlsCfg := &tls.Config{ServerName: acc.IMAP.Host, MinVersion: tls.VersionTLS12}
	opts := &imapclient.Options{TLSConfig: tlsCfg}

	var (
		conn net.Conn
		err  error
		c    *imapclient.Client
	)
	switch strings.ToLower(acc.IMAP.Security) {
	case SecuritySSL, "":
		conn, err = tls.DialWithDialer(dialer, "tcp", acc.IMAP.addr(), tlsCfg)
	default:
		conn, err = dialer.Dial("tcp", acc.IMAP.addr())
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConnect, err)
	}
	_ = conn.SetDeadline(time.Now().Add(sessionTimeout))
	if strings.ToLower(acc.IMAP.Security) == SecuritySTARTTLS {
		c, err = imapclient.NewStartTLS(conn, opts)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("%w: STARTTLS: %v", ErrConnect, err)
		}
	} else {
		c = imapclient.New(conn, opts)
	}
	if err := c.WaitGreeting(); err != nil {
		c.Close()
		return nil, fmt.Errorf("%w: %v", ErrConnect, err)
	}
	user := acc.Username
	if user == "" {
		user = acc.Email
	}
	if err := c.Login(user, acc.Password).Wait(); err != nil {
		c.Close()
		var imapErr *imap.Error
		if errors.As(err, &imapErr) {
			return nil, fmt.Errorf("%w: %s", ErrAuth, imapErr.Text)
		}
		return nil, fmt.Errorf("%w: %v", ErrConnect, err)
	}
	return &Session{c: c, conn: conn}, nil
}

// Close выходит из ящика и закрывает соединение.
func (s *Session) Close() {
	if s == nil || s.c == nil {
		return
	}
	_ = s.conn.SetDeadline(time.Now().Add(10 * time.Second))
	_ = s.c.Logout().Wait()
	_ = s.c.Close()
}

func (s *Session) hasCap(c imap.Cap) bool { return s.c.Caps().Has(c) }

// selectFolder открывает папку; readOnly — без изменения состояния писем.
func (s *Session) selectFolder(path string, readOnly bool) (*imap.SelectData, error) {
	data, err := s.c.Select(path, &imap.SelectOptions{ReadOnly: readOnly}).Wait()
	if err != nil {
		return nil, fmt.Errorf("select %q: %w", path, err)
	}
	s.selected, s.readOnly = path, readOnly
	return data, nil
}

// ensureWritable — папка открыта на запись (для флагов, переноса, удаления).
func (s *Session) ensureWritable(path string) error {
	if s.selected == path && !s.readOnly {
		return nil
	}
	_, err := s.selectFolder(path, false)
	return err
}
