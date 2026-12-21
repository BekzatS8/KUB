package services

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/mail"
	"sort"
	"strings"
	"sync"
	"time"

	"turcompany/internal/mailclient"
	"turcompany/internal/repositories"
)

// Модуль «Почта» (04.12.2026): у каждого сотрудника свой ящик, как в
// Thunderbird. Письма живут на почтовом сервере; CRM держит кэш заголовков
// и открытых писем, чтобы список открывался сразу.

// MailError — ошибка, понятная сотруднику (текст показывается как есть).
type MailError struct{ Msg string }

func (e *MailError) Error() string { return e.Msg }

func mailErr(format string, a ...any) error { return &MailError{Msg: fmt.Sprintf(format, a...)} }

// MailPreset — готовые настройки почтового сервиса.
type MailPreset struct {
	ID     string            `json:"id"`
	Title  string            `json:"title"`
	Domain string            `json:"domain"`
	IMAP   mailclient.Server `json:"imap"`
	SMTP   mailclient.Server `json:"smtp"`
}

// Корпоративная почта kubvisa.com — на hoster.kz (mail.kubvisa.com).
var mailPresets = []MailPreset{
	{ID: "kubvisa", Title: "Корпоративная почта kubvisa.com", Domain: "kubvisa.com",
		IMAP: mailclient.Server{Host: "mail.kubvisa.com", Port: 993, Security: mailclient.SecuritySSL},
		SMTP: mailclient.Server{Host: "mail.kubvisa.com", Port: 465, Security: mailclient.SecuritySSL}},
	{ID: "gmail", Title: "Gmail (пароль приложения)", Domain: "gmail.com",
		IMAP: mailclient.Server{Host: "imap.gmail.com", Port: 993, Security: mailclient.SecuritySSL},
		SMTP: mailclient.Server{Host: "smtp.gmail.com", Port: 465, Security: mailclient.SecuritySSL}},
	{ID: "yandex", Title: "Яндекс Почта (пароль приложения)", Domain: "yandex.kz",
		IMAP: mailclient.Server{Host: "imap.yandex.com", Port: 993, Security: mailclient.SecuritySSL},
		SMTP: mailclient.Server{Host: "smtp.yandex.com", Port: 465, Security: mailclient.SecuritySSL}},
	{ID: "mailru", Title: "Mail.ru (пароль для внешних приложений)", Domain: "mail.ru",
		IMAP: mailclient.Server{Host: "imap.mail.ru", Port: 993, Security: mailclient.SecuritySSL},
		SMTP: mailclient.Server{Host: "smtp.mail.ru", Port: 465, Security: mailclient.SecuritySSL}},
}

const (
	mailInitialFetch = 300 // при первом открытии папки — последние N писем
	mailPageMax      = 100
	mailMaxAttach    = 25 << 20 // суммарно вложений в одном письме
)

// MailAccountView — ящик для интерфейса (без пароля).
type MailAccountView struct {
	ID          int               `json:"id"`
	Email       string            `json:"email"`
	DisplayName string            `json:"display_name"`
	Username    string            `json:"username"`
	IMAP        mailclient.Server `json:"imap"`
	SMTP        mailclient.Server `json:"smtp"`
	Signature   string            `json:"signature"`
	Status      string            `json:"status"`
	LastError   string            `json:"last_error"`
	LastSyncAt  *time.Time        `json:"last_sync_at"`
	Unread      int               `json:"unread"` // непрочитанные во «Входящих» (в списке ящиков)
}

// mailMaxAccounts — сколько ящиков может подключить один сотрудник.
const mailMaxAccounts = 10

// MailAccountInput — данные формы подключения.
type MailAccountInput struct {
	Email       string            `json:"email"`
	DisplayName string            `json:"display_name"`
	Username    string            `json:"username"`
	Password    string            `json:"password"` // пусто — оставить прежний
	IMAP        mailclient.Server `json:"imap"`
	SMTP        mailclient.Server `json:"smtp"`
	Signature   string            `json:"signature"`
}

// MailSendInput — письмо из формы «Написать».
type MailSendInput struct {
	AccountID   int // с какого ящика (0 — первый)
	To, Cc, Bcc string
	Subject     string
	Text        string
	HTML        string // текст с оформлением из редактора (10.12.2026); пусто — только Text
	ReplyToID   int64 // ответ на письмо
	ForwardOfID int64 // пересылка письма (с его вложениями)
	Attachments []mailclient.OutAttachment
}

type mailStore interface {
	AccountByUser(ctx context.Context, userID, accountID int) (*repositories.MailAccount, error)
	AccountsByUser(ctx context.Context, userID int) ([]*repositories.MailAccount, error)
	InboxUnreadByAccount(ctx context.Context, userID int) (map[int]int, error)
	MessageAccount(ctx context.Context, userID int, id int64) (int, error)
	ListAccounts(ctx context.Context) ([]*repositories.MailAccount, error)
	SaveAccount(ctx context.Context, a *repositories.MailAccount) (*repositories.MailAccount, error)
	UpdateSignature(ctx context.Context, userID, accountID int, signature, displayName string) error
	DeleteAccount(ctx context.Context, userID, accountID int) error
	SetAccountStatus(ctx context.Context, id int, status, lastErr string, synced bool) error
	ListFolders(ctx context.Context, accountID int) ([]*repositories.MailFolder, error)
	Folder(ctx context.Context, accountID, folderID int) (*repositories.MailFolder, error)
	FolderByRole(ctx context.Context, accountID int, role string) (*repositories.MailFolder, error)
	ReplaceFolders(ctx context.Context, accountID int, folders []mailclient.Folder) error
	SaveFolderState(ctx context.Context, f *repositories.MailFolder) error
	ResetFolder(ctx context.Context, folderID int) error
	InboxUnread(ctx context.Context, userID int) (int, error)
	UpsertHeaders(ctx context.Context, accountID, folderID int, hs []mailclient.Header) error
	KnownUIDs(ctx context.Context, folderID int) ([]uint32, error)
	ApplyFlags(ctx context.Context, folderID int, flags map[uint32]mailclient.Flags, gone []uint32) error
	ListMessages(ctx context.Context, folderID int, q string, limit, offset int) ([]*repositories.MailMessage, int, error)
	Message(ctx context.Context, accountID int, id int64) (*repositories.MailMessage, error)
	SaveBody(ctx context.Context, id int64, b *mailclient.Body, snippet string) error
	SetMessageFlags(ctx context.Context, id int64, seen, flagged, answered bool) error
	AdjustUnread(ctx context.Context, folderID, delta int) error
	DeleteMessage(ctx context.Context, m *repositories.MailMessage) error
	ListMessagesView(ctx context.Context, accountID int, view, q string, limit, offset int) ([]*repositories.MailMessage, int, error)
	MessagesByIDs(ctx context.Context, accountID int, ids []int64) ([]*repositories.MailMessage, error)
	SetImportant(ctx context.Context, id int64, on bool) error
}

type MailService struct {
	repo  mailStore
	box   *mailclient.Box
	locks sync.Map // account id → *sync.Mutex: одно соединение с ящиком за раз
}

func NewMailService(repo mailStore, box *mailclient.Box) *MailService {
	return &MailService{repo: repo, box: box}
}

func (s *MailService) lock(accountID int) func() {
	v, _ := s.locks.LoadOrStore(accountID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *MailService) Presets() []MailPreset { return mailPresets }

func viewOf(a *repositories.MailAccount) *MailAccountView {
	return &MailAccountView{ID: a.ID, Email: a.Email, DisplayName: a.DisplayName, Username: a.Username, IMAP: a.IMAP, SMTP: a.SMTP,
		Signature: a.Signature, Status: a.Status, LastError: a.LastError, LastSyncAt: a.LastSyncAt}
}

// Accounts — все ящики сотрудника (у одного может быть несколько, 10.12.2026).
func (s *MailService) Accounts(ctx context.Context, userID int) ([]*MailAccountView, error) {
	list, err := s.repo.AccountsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	unread, err := s.repo.InboxUnreadByAccount(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]*MailAccountView, 0, len(list))
	for _, a := range list {
		v := viewOf(a)
		v.Unread = unread[a.ID]
		out = append(out, v)
	}
	return out, nil
}

// Account — ящик сотрудника (accountID 0 — первый); nil — не подключён.
func (s *MailService) Account(ctx context.Context, userID, accountID int) (*MailAccountView, error) {
	a, err := s.repo.AccountByUser(ctx, userID, accountID)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return viewOf(a), nil
}

func (s *MailService) account(ctx context.Context, userID, accountID int) (*repositories.MailAccount, error) {
	a, err := s.repo.AccountByUser(ctx, userID, accountID)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return nil, ErrNotFound
	}
	return a, err
}

func (s *MailService) clientAccount(a *repositories.MailAccount) (mailclient.Account, error) {
	pass, err := s.box.Open(a.PasswordEnc)
	if err != nil {
		return mailclient.Account{}, mailErr("Не удалось прочитать сохранённый пароль от почты — подключите ящик заново")
	}
	return mailclient.Account{Email: a.Email, DisplayName: a.DisplayName, Username: a.Username, Password: pass, IMAP: a.IMAP, SMTP: a.SMTP}, nil
}

func normServer(sv mailclient.Server, defPort int) (mailclient.Server, error) {
	sv.Host = strings.ToLower(strings.TrimSpace(sv.Host))
	sv.Security = strings.ToLower(strings.TrimSpace(sv.Security))
	if sv.Security == "" {
		sv.Security = mailclient.SecuritySSL
	}
	if sv.Security != mailclient.SecuritySSL && sv.Security != mailclient.SecuritySTARTTLS && sv.Security != mailclient.SecurityNone {
		return sv, mailErr("Неизвестный тип защиты соединения")
	}
	if sv.Host == "" || strings.ContainsAny(sv.Host, " /\\") {
		return sv, mailErr("Укажите адрес почтового сервера")
	}
	// Без шифрования пароль шёл бы по сети открытым — только тестовый сервер на этом же компьютере.
	if sv.Security == mailclient.SecurityNone && sv.Host != "127.0.0.1" && sv.Host != "localhost" {
		return sv, mailErr("Соединение без шифрования не поддерживается — выберите SSL или STARTTLS")
	}
	if sv.Port == 0 {
		sv.Port = defPort
	}
	if sv.Port < 1 || sv.Port > 65535 {
		return sv, mailErr("Неверный порт почтового сервера")
	}
	return sv, nil
}

func isGmailHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "gmail.com" || strings.HasSuffix(h, ".gmail.com") || strings.HasSuffix(h, ".googlemail.com")
}

// describeConnErrFor — как describeConnErr, но для Gmail при отказе во входе
// объясняет, где взять пароль приложения: обычный пароль Gmail не принимает.
func describeConnErrFor(err error, what, host string) string {
	if isGmailHost(host) && errors.Is(err, mailclient.ErrAuth) {
		return "Gmail не принял пароль. Нужен не обычный пароль от Gmail, а «пароль приложения» из 16 букв: " +
			"в аккаунте Google включите двухэтапную проверку, затем откройте myaccount.google.com/apppasswords, " +
			"создайте пароль (название любое, например CRM) и вставьте его сюда."
	}
	return describeConnErr(err, what)
}

// describeConnErr — понятный текст по ошибке связи с ящиком.
func describeConnErr(err error, what string) string {
	switch {
	case errors.Is(err, mailclient.ErrAuth):
		return "Почтовый сервер не принял логин или пароль (" + what + ")"
	case errors.Is(err, mailclient.ErrConnect):
		return "Не удалось связаться с почтовым сервером (" + what + "): проверьте адрес и порт"
	default:
		return "Ошибка почтового сервера (" + what + "): " + err.Error()
	}
}

// SaveAccount проверяет вход (чтение и отправка) и сохраняет ящик:
// accountID > 0 — меняет настройки этого ящика, 0 — подключает новый (если
// ящик с таким адресом уже есть — обновляет его).
func (s *MailService) SaveAccount(ctx context.Context, userID, accountID int, in MailAccountInput) (*MailAccountView, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if _, err := mail.ParseAddress(email); err != nil || !strings.Contains(email, "@") {
		return nil, mailErr("Укажите адрес почты")
	}
	imapSrv, err := normServer(in.IMAP, 993)
	if err != nil {
		return nil, err
	}
	smtpSrv, err := normServer(in.SMTP, 465)
	if err != nil {
		return nil, err
	}
	var existing *repositories.MailAccount
	if accountID > 0 {
		if existing, err = s.account(ctx, userID, accountID); err != nil {
			return nil, err
		}
	} else {
		list, err := s.repo.AccountsByUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			if strings.EqualFold(a.Email, email) {
				existing = a
			}
		}
		if existing == nil && len(list) >= mailMaxAccounts {
			return nil, mailErr("Можно подключить не больше %d ящиков", mailMaxAccounts)
		}
	}
	if existing != nil && accountID > 0 {
		for _, a := range mustAccounts(ctx, s, userID) {
			if a.ID != existing.ID && strings.EqualFold(a.Email, email) {
				return nil, mailErr("Ящик %s уже подключён", email)
			}
		}
	}
	pass := in.Password
	if pass == "" {
		if existing == nil {
			return nil, mailErr("Укажите пароль от почты")
		}
		if pass, err = s.box.Open(existing.PasswordEnc); err != nil {
			return nil, mailErr("Введите пароль от почты заново")
		}
	}
	// Google показывает пароль приложения группами по 4 буквы через пробел —
	// люди копируют его вместе с пробелами.
	if isGmailHost(imapSrv.Host) {
		if p := strings.ReplaceAll(pass, " ", ""); len(p) == 16 {
			pass = p
		}
	}
	acc := mailclient.Account{Email: email, DisplayName: strings.TrimSpace(in.DisplayName), Username: strings.TrimSpace(in.Username),
		Password: pass, IMAP: imapSrv, SMTP: smtpSrv}

	sess, err := mailclient.Open(acc)
	if err != nil {
		log.Printf("[mail] user %d: connect check failed (IMAP %s): %v", userID, imapSrv.Host, err)
		return nil, mailErr("%s", describeConnErrFor(err, "чтение почты, IMAP", imapSrv.Host))
	}
	folders, err := sess.Folders()
	sess.Close()
	if err != nil {
		return nil, mailErr("%s", describeConnErr(err, "чтение почты, IMAP"))
	}
	if err := mailclient.CheckSMTP(acc); err != nil {
		log.Printf("[mail] user %d: connect check failed (SMTP %s): %v", userID, smtpSrv.Host, err)
		return nil, mailErr("%s", describeConnErrFor(err, "отправка почты, SMTP", smtpSrv.Host))
	}
	sealed, err := s.box.Seal(pass)
	if err != nil {
		return nil, err
	}
	var id int
	if existing != nil {
		id = existing.ID
	}
	saved, err := s.repo.SaveAccount(ctx, &repositories.MailAccount{ID: id, UserID: userID, Email: email, DisplayName: acc.DisplayName,
		Username: acc.Username, PasswordEnc: sealed, IMAP: imapSrv, SMTP: smtpSrv, Signature: strings.TrimSpace(in.Signature)})
	if err != nil {
		return nil, err
	}
	if err := s.repo.ReplaceFolders(ctx, saved.ID, folders); err != nil {
		return nil, err
	}
	// Входящие — сразу, чтобы список открылся с письмами.
	if inbox, err := s.repo.FolderByRole(ctx, saved.ID, mailclient.RoleInbox); err == nil {
		_ = s.syncFolders(ctx, saved, false, []*repositories.MailFolder{inbox})
	}
	if fresh, err := s.repo.AccountByUser(ctx, userID, saved.ID); err == nil {
		saved = fresh
	}
	return viewOf(saved), nil
}

// mustAccounts — ящики сотрудника; при ошибке — пустой список (только для
// проверки повторного адреса).
func mustAccounts(ctx context.Context, s *MailService, userID int) []*repositories.MailAccount {
	list, _ := s.repo.AccountsByUser(ctx, userID)
	return list
}

// UpdateSignature — подпись и имя отправителя (без повторной проверки ящика).
func (s *MailService) UpdateSignature(ctx context.Context, userID, accountID int, signature, displayName string) error {
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return err
	}
	err = s.repo.UpdateSignature(ctx, userID, a.ID, strings.TrimSpace(signature), strings.TrimSpace(displayName))
	if errors.Is(err, repositories.ErrMailNotFound) {
		return ErrNotFound
	}
	return err
}

// DeleteAccount отключает ящик: в CRM удаляется пароль и кэш писем, на
// почтовом сервере ничего не трогается.
func (s *MailService) DeleteAccount(ctx context.Context, userID, accountID int) error {
	a, err := s.account(ctx, userID, accountID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.repo.DeleteAccount(ctx, userID, a.ID)
}

// Folders — папки ящика (порядок: Входящие, Отправленные, Черновики, остальные, Спам, Корзина).
func (s *MailService) Folders(ctx context.Context, userID, accountID int) ([]*repositories.MailFolder, error) {
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	fs, err := s.repo.ListFolders(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	order := map[string]int{mailclient.RoleInbox: 0, mailclient.RoleSent: 1, mailclient.RoleDrafts: 2, "": 3, mailclient.RoleArchive: 4, mailclient.RoleJunk: 5, mailclient.RoleTrash: 6}
	sort.SliceStable(fs, func(i, j int) bool {
		if order[fs[i].Role] != order[fs[j].Role] {
			return order[fs[i].Role] < order[fs[j].Role]
		}
		return strings.ToLower(fs[i].Path) < strings.ToLower(fs[j].Path)
	})
	if fs == nil {
		fs = []*repositories.MailFolder{}
	}
	return fs, nil
}

// Sync — проверить почту: список папок и указанную папку (0 — Входящие).
func (s *MailService) Sync(ctx context.Context, userID, accountID, folderID int) error {
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return err
	}
	var target *repositories.MailFolder
	if folderID > 0 {
		target, err = s.repo.Folder(ctx, a.ID, folderID)
	} else {
		target, err = s.repo.FolderByRole(ctx, a.ID, mailclient.RoleInbox)
	}
	if err != nil && !errors.Is(err, repositories.ErrMailNotFound) {
		return err
	}
	var targets []*repositories.MailFolder
	if target != nil {
		targets = append(targets, target)
	}
	return s.syncFolders(ctx, a, true, targets)
}

// syncFolders — одна сессия с ящиком: при refreshList — список папок, затем
// новые письма, флаги и удалённые в каждой из folders.
func (s *MailService) syncFolders(ctx context.Context, a *repositories.MailAccount, refreshList bool, folders []*repositories.MailFolder) error {
	unlock := s.lock(a.ID)
	defer unlock()
	acc, err := s.clientAccount(a)
	if err != nil {
		return err
	}
	sess, err := mailclient.Open(acc)
	if err != nil {
		return s.connFailed(ctx, a, err)
	}
	defer sess.Close()
	if refreshList {
		list, err := sess.Folders()
		if err != nil {
			return s.connFailed(ctx, a, err)
		}
		if err := s.repo.ReplaceFolders(ctx, a.ID, list); err != nil {
			return err
		}
	}
	for _, f := range folders {
		if err := s.syncFolder(ctx, sess, a.ID, f); err != nil {
			if errors.Is(err, repositories.ErrMailNotFound) {
				continue
			}
			return s.connFailed(ctx, a, err)
		}
	}
	_ = s.repo.SetAccountStatus(ctx, a.ID, "ok", "", true)
	return nil
}

func (s *MailService) connFailed(ctx context.Context, a *repositories.MailAccount, err error) error {
	status := "error"
	if errors.Is(err, mailclient.ErrAuth) {
		status = "auth_error"
	}
	msg := describeConnErr(err, "IMAP")
	_ = s.repo.SetAccountStatus(ctx, a.ID, status, msg, false)
	return mailErr("%s", msg)
}

func (s *MailService) syncFolder(ctx context.Context, sess *mailclient.Session, accountID int, f *repositories.MailFolder) error {
	// Папка могла пропасть при обновлении списка.
	cur, err := s.repo.Folder(ctx, accountID, f.ID)
	if err != nil {
		return err
	}
	st, err := sess.Status(cur.Path)
	if err != nil {
		return err
	}
	if cur.UIDValidity != 0 && cur.UIDValidity != st.UIDValidity {
		if err := s.repo.ResetFolder(ctx, cur.ID); err != nil {
			return err
		}
		cur.LastUID = 0
	}
	if _, err := sess.OpenFolder(cur.Path); err != nil {
		return err
	}
	var hs []mailclient.Header
	if cur.LastUID == 0 {
		hs, err = sess.FetchNewest(st.Total, mailInitialFetch)
	} else if st.UIDNext == 0 || st.UIDNext > cur.LastUID+1 {
		hs, err = sess.FetchUIDs(cur.LastUID+1, 0)
	}
	if err != nil {
		return err
	}
	// Флаги и удалённые — по уже известным письмам.
	known, err := s.repo.KnownUIDs(ctx, cur.ID)
	if err != nil {
		return err
	}
	if len(known) > 0 {
		minUID, maxUID := known[0], known[0]
		for _, u := range known {
			if u < minUID {
				minUID = u
			}
			if u > maxUID {
				maxUID = u
			}
		}
		flags, err := sess.FetchFlags(minUID, maxUID)
		if err != nil {
			return err
		}
		var gone []uint32
		for _, u := range known {
			if _, ok := flags[u]; !ok {
				gone = append(gone, u)
			}
		}
		if err := s.repo.ApplyFlags(ctx, cur.ID, flags, gone); err != nil {
			return err
		}
	}
	if err := s.repo.UpsertHeaders(ctx, accountID, cur.ID, hs); err != nil {
		return err
	}
	for _, h := range hs {
		if h.UID > cur.LastUID {
			cur.LastUID = h.UID
		}
	}
	cur.UIDValidity = st.UIDValidity
	cur.Total, cur.Unread = int(st.Total), int(st.Unread)
	return s.repo.SaveFolderState(ctx, cur)
}

// MessagePage — страница списка писем.
type MessagePage struct {
	Items []*repositories.MailMessage `json:"items"`
	Total int                         `json:"total"`
}

// Messages — письма папки. Папку, которую ещё ни разу не открывали, сначала
// загружает с сервера.
func (s *MailService) Messages(ctx context.Context, userID, accountID, folderID int, q string, page, size int) (*MessagePage, error) {
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	f, err := s.repo.Folder(ctx, a.ID, folderID)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if f.SyncedAt == nil {
		if err := s.syncFolders(ctx, a, false, []*repositories.MailFolder{f}); err != nil {
			return nil, err
		}
	}
	if size <= 0 || size > mailPageMax {
		size = 50
	}
	if page < 1 {
		page = 1
	}
	items, total, err := s.repo.ListMessages(ctx, f.ID, q, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	return &MessagePage{Items: items, Total: total}, nil
}

// message — письмо сотрудника и его папка.
func (s *MailService) message(ctx context.Context, userID int, id int64) (*repositories.MailAccount, *repositories.MailFolder, *repositories.MailMessage, error) {
	accountID, err := s.repo.MessageAccount(ctx, userID, id)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return nil, nil, nil, err
	}
	m, err := s.repo.Message(ctx, a.ID, id)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	f, err := s.repo.Folder(ctx, a.ID, m.FolderID)
	if err != nil {
		return nil, nil, nil, err
	}
	return a, f, m, nil
}

// withSession — действие над ящиком в одной сессии.
func (s *MailService) withSession(ctx context.Context, a *repositories.MailAccount, fn func(*mailclient.Session) error) error {
	unlock := s.lock(a.ID)
	defer unlock()
	acc, err := s.clientAccount(a)
	if err != nil {
		return err
	}
	sess, err := mailclient.Open(acc)
	if err != nil {
		return s.connFailed(ctx, a, err)
	}
	defer sess.Close()
	return fn(sess)
}

var errMailGone = mailErr("Письмо уже удалено или перенесено в другой программе — обновите список")

// Message — письмо целиком; при первом открытии текст загружается с сервера,
// письмо помечается прочитанным.
func (s *MailService) Message(ctx context.Context, userID int, id int64) (*repositories.MailMessage, error) {
	a, f, m, err := s.message(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if m.BodyLoaded && m.Seen {
		return m, nil
	}
	err = s.withSession(ctx, a, func(sess *mailclient.Session) error {
		if !m.BodyLoaded {
			raw, err := sess.FetchRaw(f.Path, m.UID)
			if err != nil {
				return err
			}
			b, err := mailclient.Parse(raw)
			if err != nil {
				return err
			}
			snippet := mailclient.Snippet(b, 200)
			if err := s.repo.SaveBody(ctx, m.ID, b, snippet); err != nil {
				return err
			}
			m.BodyText, m.BodyHTML, m.HasRemoteImages, m.Snippet, m.References = b.Text, b.HTML, b.HasRemoteImages, snippet, b.References
			m.Attachments = b.Attachments
			if m.Attachments == nil {
				m.Attachments = []mailclient.Attachment{}
			}
			m.HasAttachments = len(m.Attachments) > 0
			m.BodyLoaded = true
		}
		if !m.Seen {
			if err := sess.SetFlag(f.Path, m.UID, mailclient.FlagSeen, true); err != nil {
				return err
			}
			m.Seen = true
			_ = s.repo.SetMessageFlags(ctx, m.ID, m.Seen, m.Flagged, m.Answered)
			_ = s.repo.AdjustUnread(ctx, f.ID, -1)
		}
		return nil
	})
	if errors.Is(err, mailclient.ErrNotFound) {
		_ = s.repo.DeleteMessage(ctx, m)
		return nil, errMailGone
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

// SetFlags — прочитано / важное.
func (s *MailService) SetFlags(ctx context.Context, userID int, id int64, seen, flagged *bool) (*repositories.MailMessage, error) {
	a, f, m, err := s.message(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	err = s.withSession(ctx, a, func(sess *mailclient.Session) error {
		if seen != nil && *seen != m.Seen {
			if err := sess.SetFlag(f.Path, m.UID, mailclient.FlagSeen, *seen); err != nil {
				return err
			}
			delta := 1
			if *seen {
				delta = -1
			}
			_ = s.repo.AdjustUnread(ctx, f.ID, delta)
			m.Seen = *seen
		}
		if flagged != nil && *flagged != m.Flagged {
			if err := sess.SetFlag(f.Path, m.UID, mailclient.FlagFlagged, *flagged); err != nil {
				return err
			}
			m.Flagged = *flagged
		}
		return s.repo.SetMessageFlags(ctx, m.ID, m.Seen, m.Flagged, m.Answered)
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Move — перенести письмо в другую папку.
func (s *MailService) Move(ctx context.Context, userID int, id int64, destFolderID int) error {
	a, f, m, err := s.message(ctx, userID, id)
	if err != nil {
		return err
	}
	dest, err := s.repo.Folder(ctx, a.ID, destFolderID)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return mailErr("Папка не найдена")
	}
	if err != nil {
		return err
	}
	if dest.ID == f.ID {
		return nil
	}
	return s.moveTo(ctx, a, f, m, dest)
}

func (s *MailService) moveTo(ctx context.Context, a *repositories.MailAccount, f *repositories.MailFolder, m *repositories.MailMessage, dest *repositories.MailFolder) error {
	err := s.withSession(ctx, a, func(sess *mailclient.Session) error {
		return sess.Move(f.Path, m.UID, dest.Path)
	})
	if err != nil {
		return err
	}
	// В папке назначения письмо появится при её следующей проверке.
	return s.repo.DeleteMessage(ctx, m)
}

// Delete — в корзину; из корзины — окончательно.
func (s *MailService) Delete(ctx context.Context, userID int, id int64) error {
	a, f, m, err := s.message(ctx, userID, id)
	if err != nil {
		return err
	}
	if f.Role != mailclient.RoleTrash {
		trash, err := s.repo.FolderByRole(ctx, a.ID, mailclient.RoleTrash)
		if err == nil {
			return s.moveTo(ctx, a, f, m, trash)
		}
		if !errors.Is(err, repositories.ErrMailNotFound) {
			return err
		}
		// Корзины в ящике нет — удаляем сразу.
	}
	if err := s.withSession(ctx, a, func(sess *mailclient.Session) error { return sess.Delete(f.Path, m.UID) }); err != nil {
		return err
	}
	return s.repo.DeleteMessage(ctx, m)
}

// Attachment — вложение письма для скачивания.
func (s *MailService) Attachment(ctx context.Context, userID int, id int64, index int) (*mailclient.Attachment, []byte, error) {
	a, f, m, err := s.message(ctx, userID, id)
	if err != nil {
		return nil, nil, err
	}
	var (
		att  *mailclient.Attachment
		data []byte
	)
	err = s.withSession(ctx, a, func(sess *mailclient.Session) error {
		raw, err := sess.FetchRaw(f.Path, m.UID)
		if err != nil {
			return err
		}
		att, data, err = mailclient.AttachmentData(raw, index)
		return err
	})
	if errors.Is(err, mailclient.ErrNotFound) {
		return nil, nil, ErrNotFound
	}
	return att, data, err
}

// UnreadCount — непрочитанные во «Входящих» (значок в меню).
func (s *MailService) UnreadCount(ctx context.Context, userID int) (int, error) {
	return s.repo.InboxUnread(ctx, userID)
}

// textToHTML — простой текст письма в HTML (переносы строк, ссылки не трогаем).
func textToHTML(text string) string {
	esc := html.EscapeString(text)
	return `<div style="font-family:Arial,sans-serif;font-size:14px;white-space:pre-wrap">` + strings.ReplaceAll(esc, "\n", "<br>") + `</div>`
}

func addrLine(list []mailclient.Address) string {
	parts := make([]string, 0, len(list))
	for _, a := range list {
		if a.Name != "" {
			parts = append(parts, a.Name+" <"+a.Email+">")
		} else {
			parts = append(parts, a.Email)
		}
	}
	return strings.Join(parts, ", ")
}

// quoteOf — исходное письмо под ответом или пересылкой.
func quoteOf(m *repositories.MailMessage, forward bool) (string, string) {
	when := m.SentAt.In(time.FixedZone("Asia/Almaty", 5*3600)).Format("02.01.2006 15:04")
	from := addrLine([]mailclient.Address{m.From})
	var head string
	if forward {
		head = "-------- Пересылаемое сообщение --------\nОт: " + from + "\nДата: " + when + "\nТема: " + m.Subject + "\nКому: " + addrLine(m.To) + "\n\n"
	} else {
		head = when + ", " + from + " пишет:\n"
	}
	body := m.BodyText
	if strings.TrimSpace(body) == "" && m.BodyHTML != "" {
		body = mailclient.Snippet(&mailclient.Body{HTML: m.BodyHTML}, 1<<20)
	}
	var text string
	if forward {
		text = head + body
	} else {
		lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
		for i, l := range lines {
			lines[i] = "> " + l
		}
		text = head + strings.Join(lines, "\n")
	}
	var htmlPart string
	if m.BodyHTML != "" {
		hh := strings.ReplaceAll(html.EscapeString(head), "\n", "<br>")
		htmlPart = `<div style="font-family:Arial,sans-serif;font-size:13px;color:#555">` + hh + `</div>` +
			`<blockquote style="margin:0 0 0 .8ex;border-left:2px solid #ccc;padding-left:1ex">` + m.BodyHTML + `</blockquote>`
	}
	return text, htmlPart
}

// Send — отправить письмо; копия кладётся в «Отправленные».
func (s *MailService) Send(ctx context.Context, userID int, in MailSendInput) error {
	// Ответ и пересылка уходят с того ящика, куда пришло исходное письмо.
	accountID := in.AccountID
	if quote := max(in.ReplyToID, in.ForwardOfID); quote > 0 {
		if id, err := s.repo.MessageAccount(ctx, userID, quote); err == nil {
			accountID = id
		}
	}
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return err
	}
	to, err := mailclient.ParseAddressList(in.To)
	if err != nil {
		return mailErr("Проверьте адреса в поле «Кому»")
	}
	cc, err := mailclient.ParseAddressList(in.Cc)
	if err != nil {
		return mailErr("Проверьте адреса в поле «Копия»")
	}
	bcc, err := mailclient.ParseAddressList(in.Bcc)
	if err != nil {
		return mailErr("Проверьте адреса в поле «Скрытая копия»")
	}
	if len(to)+len(cc)+len(bcc) == 0 {
		return mailErr("Укажите, кому отправить письмо")
	}
	out := mailclient.Outgoing{From: mailclient.Address{Name: a.DisplayName, Email: a.Email}, To: to, Cc: cc, Bcc: bcc,
		Subject: strings.TrimSpace(in.Subject), Attachments: in.Attachments}
	text := strings.TrimRight(in.Text, " \n")
	var htmlBody string
	if strings.TrimSpace(in.HTML) != "" {
		// Оформление из редактора: шрифт, цвет, списки, ссылки, смайлики.
		clean, _ := mailclient.SanitizeHTML(in.HTML)
		htmlBody = `<div style="font-family:Arial,sans-serif;font-size:14px">` + clean + `</div>`
	} else {
		htmlBody = textToHTML(text)
	}
	if a.Signature != "" {
		text += "\n\n-- \n" + a.Signature
		htmlBody += "<br>" + textToHTML("-- \n"+a.Signature)
	}

	var orig *repositories.MailMessage
	var origFolder *repositories.MailFolder
	quoteID := in.ReplyToID
	if quoteID == 0 {
		quoteID = in.ForwardOfID
	}
	if quoteID > 0 {
		// Текст исходного письма нужен для цитаты — загружаем, если ещё не открывали.
		if orig, err = s.Message(ctx, userID, quoteID); err != nil {
			return err
		}
		if origFolder, err = s.repo.Folder(ctx, a.ID, orig.FolderID); err != nil {
			return err
		}
		qText, qHTML := quoteOf(orig, in.ForwardOfID > 0)
		text += "\n\n" + qText
		if qHTML == "" {
			qHTML = textToHTML(qText)
		}
		htmlBody += "<br>" + qHTML
		if in.ReplyToID > 0 {
			out.InReplyTo, out.References = orig.MessageID, orig.References
		}
	}
	out.Text, out.HTML = text, htmlBody

	if in.ForwardOfID > 0 && len(orig.Attachments) > 0 {
		err = s.withSession(ctx, a, func(sess *mailclient.Session) error {
			raw, err := sess.FetchRaw(origFolder.Path, orig.UID)
			if err != nil {
				return err
			}
			for _, at := range orig.Attachments {
				info, data, err := mailclient.AttachmentData(raw, at.Index)
				if err != nil {
					return err
				}
				out.Attachments = append(out.Attachments, mailclient.OutAttachment{Filename: info.Filename, ContentType: info.ContentType, Data: data})
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	total := 0
	for _, at := range out.Attachments {
		total += len(at.Data)
	}
	if total > mailMaxAttach {
		return mailErr("Вложения больше 25 МБ — почтовые серверы такие письма не принимают")
	}

	built, err := mailclient.Build(out)
	if err != nil {
		return err
	}
	acc, err := s.clientAccount(a)
	if err != nil {
		return err
	}
	if err := mailclient.Send(acc, built); err != nil {
		return mailErr("%s", describeConnErr(err, "отправка, SMTP"))
	}
	// Копия в «Отправленные» и отметка «отвечено» — уже после отправки:
	// их сбой письмо не отменяет. Gmail кладёт копию сам.
	if err := s.withSession(ctx, a, func(sess *mailclient.Session) error {
		if !strings.HasSuffix(strings.ToLower(a.IMAP.Host), "gmail.com") {
			if sent, err := s.repo.FolderByRole(ctx, a.ID, mailclient.RoleSent); err == nil {
				if err := sess.Append(sent.Path, built.Raw, true); err != nil {
					log.Printf("[mail] account %d: copy to Sent failed: %v", a.ID, err)
				}
			}
		}
		if in.ReplyToID > 0 && orig != nil && !orig.Answered {
			if err := sess.SetFlag(origFolder.Path, orig.UID, mailclient.FlagAnswered, true); err == nil {
				_ = s.repo.SetMessageFlags(ctx, orig.ID, orig.Seen, orig.Flagged, true)
			}
		}
		return nil
	}); err != nil {
		log.Printf("[mail] account %d: after-send step failed: %v", a.ID, err)
	}
	return nil
}

// RunWorker — фоновая проверка «Входящих» всех ящиков (для значка в меню).
// Ящики с неверным паролем пропускаются, чтобы сервер не заблокировал вход.
func (s *MailService) RunWorker(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		accounts, err := s.repo.ListAccounts(ctx)
		if err != nil {
			log.Printf("[mail] worker: list accounts: %v", err)
			continue
		}
		for _, a := range accounts {
			if a.Status == "auth_error" {
				continue
			}
			inbox, err := s.repo.FolderByRole(ctx, a.ID, mailclient.RoleInbox)
			if err != nil || inbox.SyncedAt == nil {
				continue
			}
			if err := s.syncFolders(ctx, a, false, []*repositories.MailFolder{inbox}); err != nil {
				log.Printf("[mail] worker: account %d: %v", a.ID, err)
			}
		}
	}
}

// ---- Замечания 21.12.2026: папки, массовые действия, «Важное» и «Избранное».

// MessagesView — «Избранное» (starred) или «Важное» (important) по всему ящику.
func (s *MailService) MessagesView(ctx context.Context, userID, accountID int, view, q string, page, size int) (*MessagePage, error) {
	if view != "starred" && view != "important" {
		return nil, mailErr("Неизвестный раздел почты")
	}
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if size <= 0 || size > mailPageMax {
		size = 50
	}
	if page < 1 {
		page = 1
	}
	items, total, err := s.repo.ListMessagesView(ctx, a.ID, view, q, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	return &MessagePage{Items: items, Total: total}, nil
}

// SetImportantFlag — «Важное» у одного письма.
func (s *MailService) SetImportantFlag(ctx context.Context, userID int, id int64, on bool) (*repositories.MailMessage, error) {
	a, f, m, err := s.message(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if m.Important == on {
		return m, nil
	}
	err = s.withSession(ctx, a, func(sess *mailclient.Session) error {
		if err := sess.SetFlag(f.Path, m.UID, mailclient.FlagImportant, on); err != nil {
			return err
		}
		m.Important = on
		return s.repo.SetImportant(ctx, m.ID, on)
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// MailBulkInput — действие над выбранными письмами.
type MailBulkInput struct {
	AccountID    int     `json:"account_id"`
	IDs          []int64 `json:"ids"`
	Action       string  `json:"action"` // read, unread, star, unstar, important, unimportant, move, spam, delete
	DestFolderID int     `json:"dest_folder_id"`
}

// MailBulkResult — сколько писем обработано.
type MailBulkResult struct {
	Done int `json:"done"`
}

const mailBulkMax = 500

// Bulk — массовое действие: письма группируются по папкам, всё — в одной
// сессии с ящиком.
func (s *MailService) Bulk(ctx context.Context, userID int, in MailBulkInput) (*MailBulkResult, error) {
	if len(in.IDs) == 0 {
		return nil, mailErr("Не выбрано ни одного письма")
	}
	if len(in.IDs) > mailBulkMax {
		return nil, mailErr("За раз можно обработать не больше %d писем", mailBulkMax)
	}
	a, err := s.account(ctx, userID, in.AccountID)
	if err != nil {
		return nil, err
	}
	msgs, err := s.repo.MessagesByIDs(ctx, a.ID, in.IDs)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, ErrNotFound
	}
	folders := map[int]*repositories.MailFolder{}
	byFolder := map[int][]*repositories.MailMessage{}
	for _, m := range msgs {
		if _, ok := folders[m.FolderID]; !ok {
			f, err := s.repo.Folder(ctx, a.ID, m.FolderID)
			if err != nil {
				return nil, err
			}
			folders[m.FolderID] = f
		}
		byFolder[m.FolderID] = append(byFolder[m.FolderID], m)
	}

	var dest *repositories.MailFolder
	switch in.Action {
	case "read", "unread", "star", "unstar", "important", "unimportant", "delete":
	case "move":
		dest, err = s.repo.Folder(ctx, a.ID, in.DestFolderID)
		if errors.Is(err, repositories.ErrMailNotFound) {
			return nil, mailErr("Папка не найдена")
		}
		if err != nil {
			return nil, err
		}
	case "spam":
		dest, err = s.repo.FolderByRole(ctx, a.ID, mailclient.RoleJunk)
		if errors.Is(err, repositories.ErrMailNotFound) {
			return nil, mailErr("В ящике нет папки «Спам»")
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, mailErr("Неизвестное действие")
	}
	var trash *repositories.MailFolder
	if in.Action == "delete" {
		trash, err = s.repo.FolderByRole(ctx, a.ID, mailclient.RoleTrash)
		if err != nil && !errors.Is(err, repositories.ErrMailNotFound) {
			return nil, err
		}
	}

	done := 0
	err = s.withSession(ctx, a, func(sess *mailclient.Session) error {
		for fid, list := range byFolder {
			f := folders[fid]
			uids := make([]uint32, len(list))
			for i, m := range list {
				uids[i] = m.UID
			}
			switch in.Action {
			case "read", "unread":
				on := in.Action == "read"
				if err := sess.SetFlagMany(f.Path, uids, mailclient.FlagSeen, on); err != nil {
					return err
				}
				for _, m := range list {
					if m.Seen != on {
						delta := 1
						if on {
							delta = -1
						}
						_ = s.repo.AdjustUnread(ctx, f.ID, delta)
						m.Seen = on
						_ = s.repo.SetMessageFlags(ctx, m.ID, m.Seen, m.Flagged, m.Answered)
					}
				}
			case "star", "unstar":
				on := in.Action == "star"
				if err := sess.SetFlagMany(f.Path, uids, mailclient.FlagFlagged, on); err != nil {
					return err
				}
				for _, m := range list {
					m.Flagged = on
					_ = s.repo.SetMessageFlags(ctx, m.ID, m.Seen, m.Flagged, m.Answered)
				}
			case "important", "unimportant":
				on := in.Action == "important"
				if err := sess.SetFlagMany(f.Path, uids, mailclient.FlagImportant, on); err != nil {
					return err
				}
				for _, m := range list {
					_ = s.repo.SetImportant(ctx, m.ID, on)
				}
			case "move", "spam", "delete":
				target := dest
				if in.Action == "delete" {
					target = trash
					if f.Role == mailclient.RoleTrash {
						target = nil // из корзины — окончательно
					}
				}
				if target != nil && target.ID == f.ID {
					continue
				}
				if target != nil {
					if err := sess.MoveMany(f.Path, uids, target.Path); err != nil {
						return err
					}
				} else if err := sess.DeleteMany(f.Path, uids); err != nil {
					return err
				}
				for _, m := range list {
					_ = s.repo.DeleteMessage(ctx, m)
				}
			}
			done += len(list)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &MailBulkResult{Done: done}, nil
}

// folderPrefix — куда класть новые папки: у части серверов (Dovecot/cPanel,
// в т.ч. hoster.kz) все папки живут внутри «INBOX.».
func folderPrefix(fs []*repositories.MailFolder) string {
	delim := ""
	inside, outside := 0, 0
	for _, f := range fs {
		if strings.EqualFold(f.Path, "INBOX") {
			delim = f.Delimiter
			continue
		}
		if f.Delimiter != "" && strings.HasPrefix(strings.ToUpper(f.Path), "INBOX"+f.Delimiter) {
			inside++
			if delim == "" {
				delim = f.Delimiter
			}
		} else {
			outside++
		}
	}
	if inside > 0 && outside == 0 && delim != "" {
		return "INBOX" + delim
	}
	return ""
}

func cleanFolderName(name string, fs []*repositories.MailFolder) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", mailErr("Введите название папки")
	}
	if len([]rune(name)) > 60 {
		return "", mailErr("Название папки — не длиннее 60 символов")
	}
	for _, f := range fs {
		if f.Delimiter != "" && strings.Contains(name, f.Delimiter) {
			return "", mailErr("В названии папки нельзя использовать «%s»", f.Delimiter)
		}
	}
	if strings.ContainsAny(name, "*%\"") {
		return "", mailErr("В названии папки есть недопустимые символы")
	}
	return name, nil
}

func folderNameTaken(fs []*repositories.MailFolder, name string, except int) bool {
	for _, f := range fs {
		if f.ID != except && (strings.EqualFold(f.Name, name) || strings.EqualFold(roleTitles[f.Role], name)) {
			return true
		}
	}
	return false
}

var roleTitles = map[string]string{
	mailclient.RoleInbox: "Входящие", mailclient.RoleSent: "Отправленные", mailclient.RoleDrafts: "Черновики",
	mailclient.RoleTrash: "Корзина", mailclient.RoleJunk: "Спам", mailclient.RoleArchive: "Архив",
}

// CreateFolder — своя папка (работа, семья, бухгалтерия…).
func (s *MailService) CreateFolder(ctx context.Context, userID, accountID int, name string) (*repositories.MailFolder, error) {
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	fs, err := s.repo.ListFolders(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	if name, err = cleanFolderName(name, fs); err != nil {
		return nil, err
	}
	if folderNameTaken(fs, name, 0) {
		return nil, mailErr("Папка «%s» уже есть", name)
	}
	path := folderPrefix(fs) + name
	if err := s.withSession(ctx, a, func(sess *mailclient.Session) error {
		if err := sess.CreateFolder(path); err != nil {
			return mailErr("Почтовый сервер не создал папку: %v", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.syncFolders(ctx, a, true, nil); err != nil {
		return nil, err
	}
	fs, err = s.repo.ListFolders(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	for _, f := range fs {
		if f.Path == path {
			return f, nil
		}
	}
	return nil, mailErr("Папка создана, но сервер её пока не показывает — обновите почту")
}

func (s *MailService) userFolder(ctx context.Context, userID, accountID, folderID int) (*repositories.MailAccount, *repositories.MailFolder, []*repositories.MailFolder, error) {
	a, err := s.account(ctx, userID, accountID)
	if err != nil {
		return nil, nil, nil, err
	}
	f, err := s.repo.Folder(ctx, a.ID, folderID)
	if errors.Is(err, repositories.ErrMailNotFound) {
		return nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if f.Role != "" {
		return nil, nil, nil, mailErr("Системную папку «%s» менять нельзя", roleTitles[f.Role])
	}
	fs, err := s.repo.ListFolders(ctx, a.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	return a, f, fs, nil
}

// RenameFolder — переименовать свою папку.
func (s *MailService) RenameFolder(ctx context.Context, userID, accountID, folderID int, name string) error {
	a, f, fs, err := s.userFolder(ctx, userID, accountID, folderID)
	if err != nil {
		return err
	}
	if name, err = cleanFolderName(name, fs); err != nil {
		return err
	}
	if folderNameTaken(fs, name, f.ID) {
		return mailErr("Папка «%s» уже есть", name)
	}
	parent := ""
	if f.Delimiter != "" {
		if i := strings.LastIndex(f.Path, f.Delimiter); i >= 0 {
			parent = f.Path[:i+len(f.Delimiter)]
		}
	}
	newPath := parent + name
	if newPath == f.Path {
		return nil
	}
	if err := s.withSession(ctx, a, func(sess *mailclient.Session) error {
		if err := sess.RenameFolder(f.Path, newPath); err != nil {
			return mailErr("Почтовый сервер не переименовал папку: %v", err)
		}
		return nil
	}); err != nil {
		return err
	}
	return s.syncFolders(ctx, a, true, nil)
}

// DeleteFolder — удалить свою папку. Письма из неё сначала уходят в корзину
// (если папка не пустая и корзина есть), чтобы ничего не потерять.
func (s *MailService) DeleteFolder(ctx context.Context, userID, accountID, folderID int) error {
	a, f, _, err := s.userFolder(ctx, userID, accountID, folderID)
	if err != nil {
		return err
	}
	trash, terr := s.repo.FolderByRole(ctx, a.ID, mailclient.RoleTrash)
	if terr != nil && !errors.Is(terr, repositories.ErrMailNotFound) {
		return terr
	}
	if err := s.withSession(ctx, a, func(sess *mailclient.Session) error {
		st, err := sess.OpenFolder(f.Path)
		if err != nil {
			return err
		}
		if st.Total > 0 && trash != nil {
			if err := sess.MoveAll(f.Path, trash.Path); err != nil {
				return mailErr("Не удалось перенести письма из папки в корзину: %v", err)
			}
		}
		if err := sess.DeleteFolder(f.Path); err != nil {
			return mailErr("Почтовый сервер не удалил папку: %v", err)
		}
		return nil
	}); err != nil {
		return err
	}
	return s.syncFolders(ctx, a, true, nil)
}
