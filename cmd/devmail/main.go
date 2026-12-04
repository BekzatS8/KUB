// devmail — тестовый почтовый сервер для локальной разработки модуля «Почта».
// Ящики: devmail -user anna@kub.test:pw -user boris@kub.test:pw
// Подключение в CRM: IMAP 127.0.0.1:1143, SMTP 127.0.0.1:1025, защита «нет».
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"strings"

	"turcompany/internal/mailclient/devserver"
)

type users []string

func (u *users) String() string     { return strings.Join(*u, ",") }
func (u *users) Set(v string) error { *u = append(*u, v); return nil }

func main() {
	imapAddr := flag.String("imap", "127.0.0.1:1143", "IMAP address")
	smtpAddr := flag.String("smtp", "127.0.0.1:1025", "SMTP address")
	var list users
	flag.Var(&list, "user", "mailbox email:password (repeatable)")
	flag.Parse()
	srv, err := devserver.Start(*imapAddr, *smtpAddr)
	if err != nil {
		log.Fatal(err)
	}
	for _, u := range list {
		email, pass, ok := strings.Cut(u, ":")
		if !ok {
			log.Fatalf("bad -user %q, want email:password", u)
		}
		srv.AddUser(email, pass)
	}
	log.Printf("devmail: IMAP %s, SMTP %s, mailboxes: %s", srv.IMAPAddr, srv.SMTPAddr, list.String())
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	<-ch
	srv.Close()
}
