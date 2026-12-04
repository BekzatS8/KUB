package devserver_test

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	"turcompany/internal/mailclient"
	"turcompany/internal/mailclient/devserver"
)

func account(t *testing.T, srv *devserver.Server, email, pass string) mailclient.Account {
	t.Helper()
	srvOf := func(addr string) mailclient.Server {
		h, p, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		port, _ := strconv.Atoi(p)
		return mailclient.Server{Host: h, Port: port, Security: mailclient.SecurityNone}
	}
	return mailclient.Account{Email: email, Password: pass, IMAP: srvOf(srv.IMAPAddr), SMTP: srvOf(srv.SMTPAddr)}
}

func TestMailRoundTrip(t *testing.T) {
	srv, err := devserver.Start("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.AddUser("anna@kub.test", "pw1")
	srv.AddUser("boris@kub.test", "pw2")
	anna := account(t, srv, "anna@kub.test", "pw1")
	boris := account(t, srv, "boris@kub.test", "pw2")

	// Неверный пароль — ErrAuth и для IMAP, и для SMTP.
	bad := anna
	bad.Password = "nope"
	if _, err := mailclient.Open(bad); !errors.Is(err, mailclient.ErrAuth) {
		t.Fatalf("imap bad password: %v", err)
	}
	if err := mailclient.CheckSMTP(bad); !errors.Is(err, mailclient.ErrAuth) {
		t.Fatalf("smtp bad password: %v", err)
	}
	if err := mailclient.CheckSMTP(anna); err != nil {
		t.Fatalf("smtp check: %v", err)
	}

	// Анна отправляет Борису письмо с HTML и вложением.
	to, _ := mailclient.ParseAddressList("Борис <boris@kub.test>")
	b, err := mailclient.Build(mailclient.Outgoing{
		From:    mailclient.Address{Name: "Анна", Email: "anna@kub.test"},
		To:      to,
		Subject: "Договор по визе",
		Text:    "Привет! Договор во вложении.",
		HTML:    `<p>Привет! <b>Договор</b> во вложении.</p><script>alert(1)</script><img src="https://evil.example/x.png">`,
		Attachments: []mailclient.OutAttachment{
			{Filename: "договор.pdf", ContentType: "application/pdf", Data: []byte("%PDF-1.4 test")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mailclient.Send(anna, b); err != nil {
		t.Fatalf("send: %v", err)
	}

	s, err := mailclient.Open(boris)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	folders, err := s.Folders()
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, f := range folders {
		roles[f.Role] = f.Path
	}
	for _, r := range []string{mailclient.RoleInbox, mailclient.RoleSent, mailclient.RoleTrash, mailclient.RoleDrafts, mailclient.RoleJunk} {
		if roles[r] == "" {
			t.Fatalf("no folder with role %s: %+v", r, folders)
		}
	}

	if st, err := s.Status("INBOX"); err != nil || st.Total != 1 || st.Unread != 1 {
		t.Fatalf("inbox status: %v %+v", err, st)
	}
	st, err := s.OpenFolder("INBOX")
	if err != nil || st.Total != 1 {
		t.Fatalf("open inbox: %v %+v", err, st)
	}
	hs, err := s.FetchNewest(st.Total, 50)
	if err != nil || len(hs) != 1 {
		t.Fatalf("fetch newest: %v %d", err, len(hs))
	}
	h := hs[0]
	if h.Subject != "Договор по визе" || h.From.Email != "anna@kub.test" || h.From.Name != "Анна" || !h.HasAttachments || h.Seen {
		t.Fatalf("header: %+v", h)
	}
	if h.MessageID == "" || !strings.Contains(b.MessageID, h.MessageID) {
		t.Fatalf("message id: %q vs %q", h.MessageID, b.MessageID)
	}
	// Только новее известного UID.
	if more, err := s.FetchUIDs(h.UID+1, 0); err != nil || len(more) != 0 {
		t.Fatalf("fetch newer: %v %d", err, len(more))
	}

	raw, err := s.FetchRaw("INBOX", h.UID)
	if err != nil {
		t.Fatal(err)
	}
	body, err := mailclient.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.Text, "Договор во вложении") {
		t.Fatalf("text: %q", body.Text)
	}
	if strings.Contains(body.HTML, "<script") || !strings.Contains(body.HTML, "<b>Договор</b>") || !body.HasRemoteImages {
		t.Fatalf("html: %q remote=%v", body.HTML, body.HasRemoteImages)
	}
	if len(body.Attachments) != 1 || body.Attachments[0].Filename != "договор.pdf" {
		t.Fatalf("attachments: %+v", body.Attachments)
	}
	att, data, err := mailclient.AttachmentData(raw, body.Attachments[0].Index)
	if err != nil || string(data) != "%PDF-1.4 test" || att.Filename != "договор.pdf" {
		t.Fatalf("attachment data: %v %q %+v", err, data, att)
	}
	// Чтение через PEEK не помечает письмо прочитанным.
	if fl, _ := s.FetchFlags(h.UID, h.UID); fl[h.UID].Seen {
		t.Fatal("peek marked seen")
	}

	// Флаги.
	if err := s.SetFlag("INBOX", h.UID, mailclient.FlagSeen, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFlag("INBOX", h.UID, mailclient.FlagFlagged, true); err != nil {
		t.Fatal(err)
	}
	if fl, _ := s.FetchFlags(1, 0); !fl[h.UID].Seen || !fl[h.UID].Flagged {
		t.Fatalf("flags: %+v", fl)
	}

	// Ответ: копия в «Отправленные», флаг «отвечено».
	reply, err := mailclient.Build(mailclient.Outgoing{
		From: mailclient.Address{Email: "boris@kub.test"}, To: []mailclient.Address{h.From},
		Subject: "Re: " + h.Subject, Text: "Получил", InReplyTo: h.MessageID, References: body.References,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mailclient.Send(boris, reply); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(roles[mailclient.RoleSent], reply.Raw, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFlag("INBOX", h.UID, mailclient.FlagAnswered, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(roles[mailclient.RoleSent]); st == nil || st.Total != 1 {
		t.Fatalf("sent status: %+v", st)
	}

	// В корзину, затем окончательно.
	if err := s.Move("INBOX", h.UID, roles[mailclient.RoleTrash]); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status("INBOX"); st == nil || st.Total != 0 {
		t.Fatalf("inbox after move: %+v", st)
	}
	tst, err := s.OpenFolder(roles[mailclient.RoleTrash])
	if err != nil || tst.Total != 1 {
		t.Fatalf("trash: %v %+v", err, tst)
	}
	ths, _ := s.FetchNewest(tst.Total, 10)
	if err := s.Delete(roles[mailclient.RoleTrash], ths[0].UID); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(roles[mailclient.RoleTrash]); st == nil || st.Total != 0 {
		t.Fatalf("trash after delete: %+v", st)
	}

	// Ответ дошёл до Анны и связан с исходным письмом.
	sa, err := mailclient.Open(anna)
	if err != nil {
		t.Fatal(err)
	}
	defer sa.Close()
	ast, _ := sa.OpenFolder("INBOX")
	ahs, _ := sa.FetchNewest(ast.Total, 10)
	if len(ahs) != 1 || ahs[0].InReplyTo != h.MessageID {
		t.Fatalf("anna inbox: %+v", ahs)
	}
}

func TestBoxRoundTrip(t *testing.T) {
	box, err := mailclient.NewBox("secret")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("пароль-123")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := box.Open(sealed); err != nil || got != "пароль-123" {
		t.Fatalf("open: %v %q", err, got)
	}
	other, _ := mailclient.NewBox("other")
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("decrypted with wrong key")
	}
}
