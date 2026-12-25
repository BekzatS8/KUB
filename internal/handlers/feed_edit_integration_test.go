package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"

	_ "github.com/lib/pq"

	"turcompany/internal/models"
	"turcompany/internal/repositories"
	"turcompany/internal/services"
)

// Заявки на правку через Ленту на настоящем PostgreSQL:
//
//	DRIVE_TEST_DSN=... go test ./internal/handlers -run FeedEdit
func TestFeedEditIntegration(t *testing.T) {
	dsn := os.Getenv("DRIVE_TEST_DSN")
	if dsn == "" {
		t.Skip("DRIVE_TEST_DSN не задан — интеграционный тест заявок пропущен")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	cleanup := func() {
		_, _ = db.Exec(`DELETE FROM feed_events WHERE requester_id IN (SELECT id FROM users WHERE email LIKE 'fee-%@test.local')`)
		_, _ = db.Exec(`DELETE FROM clients WHERE owner_id IN (SELECT id FROM users WHERE email LIKE 'fee-%@test.local')`)
		_, _ = db.Exec(`DELETE FROM users WHERE email LIKE 'fee-%@test.local'`)
	}
	cleanup()
	defer cleanup()
	user := func(email string, role int) (id int) {
		t.Helper()
		if err := db.QueryRow(`INSERT INTO users (email, first_name, last_name, role_id, password_hash, is_active)
			VALUES ($1, 'Тест', 'Сотрудник', $2, 'x', TRUE) RETURNING id`, email, role).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	admin, a, b, stranger := user("fee-admin@test.local", 50), user("fee-a@test.local", 10), user("fee-b@test.local", 50), user("fee-c@test.local", 80)

	users := repositories.NewUserRepository(db)
	clients := services.NewClientService(repositories.NewClientRepository(db))
	clients.UserRepo = users
	feed := services.NewFeedEventService(repositories.NewFeedEventRepository(db), users, nil, nil, nil, nil, nil)
	feed.SetClientEditApplier(NewClientEditApplier(clients))

	repo := repositories.NewClientRepository(db)
	cid64, err := repo.Create(&models.Client{OwnerID: a, ClientType: models.ClientTypeIndividual, Name: "Иванов Иван", LastName: "Иванов",
		FirstName: "Иван", Phone: "77019998877", Job: "Старая", Country: "germany", Citizenship: "Казахстан"})
	if err != nil {
		t.Fatal(err)
	}
	cid := int(cid64)
	const typ = models.FeedEventTypePendingEditClient
	send := func(uid, role int, body string, basedOn *int, want string) *models.FeedEvent {
		t.Helper()
		e, res, err := feed.Submit(ctx, uid, role, typ, json.RawMessage(body), &cid, basedOn)
		if err != nil {
			t.Fatal(err)
		}
		if res != want {
			t.Fatalf("%s: результат %q, ждали %q", body, res, want)
		}
		return e
	}
	get := func() *models.Client {
		t.Helper()
		c, err := repo.GetByID(cid)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	send(a, 10, `{"job":"Старая","phone":"+7 701 999 88 77"}`, nil, services.FeedResultUnchanged)
	e1 := send(a, 10, `{"job":"Новая","citizenship":"Казахстан"}`, nil, services.FeedResultCreated)
	if e := send(a, 10, `{"job":"Новая"}`, &e1.ID, services.FeedResultExists); e.ID != e1.ID {
		t.Error("повтор той же правки должен вернуть ту же заявку")
	}
	// Вкладка, открытая до первой правки: место работы не теряется.
	e2 := send(a, 10, `{"job":"Старая","country":"poland"}`, nil, services.FeedResultUpdated)
	if e2.ID != e1.ID {
		t.Fatal("вторая правка создала новую заявку")
	}
	if ch, err := feed.EventChanges(ctx, e1.ID, admin, 50); err != nil || len(ch) != 2 {
		t.Fatalf("changes %+v %v", ch, err)
	}
	if _, err := feed.EventChanges(ctx, e1.ID, stranger, 80); !errors.Is(err, services.ErrFeedEventNotFound) {
		t.Errorf("чужая заявка видна: %v", err)
	}
	if _, _, err := feed.Submit(ctx, stranger, 80, typ, json.RawMessage(`{"job":"x"}`), &cid, nil); err == nil {
		t.Error("заявка на недоступного клиента принята")
	}

	// Второй сотрудник правит другое и то же поле.
	eb := send(b, 50, `{"citizenship":"Россия","country":"italy"}`, nil, services.FeedResultCreated)
	one, two := 1, 2
	if _, err := feed.ApproveWith(ctx, e1.ID, admin, services.FeedReviewOptions{Rev: &one}); !errors.Is(err, services.ErrFeedEventStale) {
		t.Fatalf("устаревшая версия одобрена: %v", err)
	}
	if _, err := feed.ApproveWith(ctx, e1.ID, admin, services.FeedReviewOptions{Rev: &two}); err != nil {
		t.Fatal(err)
	}
	if c := get(); c.Job != "Новая" || c.Country != "poland" || c.Citizenship != "Казахстан" || c.Phone != "77019998877" || c.LastName != "Иванов" {
		t.Fatalf("после первой: %+v", c)
	}
	var conflictErr *services.FeedConflictError
	if _, err := feed.ApproveWith(ctx, eb.ID, admin, services.FeedReviewOptions{}); !errors.As(err, &conflictErr) || len(conflictErr.Fields) != 1 {
		t.Fatalf("нет предупреждения: %v", err)
	}
	if c := get(); c.Country != "poland" || c.Citizenship != "Казахстан" {
		t.Fatal("при предупреждении данные не должны меняться")
	}
	if _, err := feed.ApproveWith(ctx, eb.ID, admin, services.FeedReviewOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	if c := get(); c.Job != "Новая" || c.Country != "italy" || c.Citizenship != "Россия" {
		t.Fatalf("после второй: %+v", c)
	}

	// Передумал: заявка снимается; очистка поля применяется.
	w := send(a, 10, `{"job":"Ещё"}`, nil, services.FeedResultCreated)
	if e := send(a, 10, `{"job":"Новая"}`, &w.ID, services.FeedResultWithdrawn); e.Status != models.FeedEventStatusRejected {
		t.Error("заявка не снята")
	}
	cl := send(a, 10, `{"job":""}`, nil, services.FeedResultCreated)
	if _, err := feed.Approve(ctx, cl.ID, admin); err != nil {
		t.Fatal(err)
	}
	if c := get(); c.Job != "" || c.Country != "italy" {
		t.Fatalf("очистка поля: %+v", c)
	}

	// Старая заявка (форма целиком, без списка изменений).
	old, err := feed.Create(ctx, a, typ, json.RawMessage(`{"job":"Из старой","last_name":"Петров","first_name":"Иван","phone":"77019998877","country":"italy"}`), &cid)
	if err != nil {
		t.Fatal(err)
	}
	if ch, err := feed.EventChanges(ctx, old.ID, admin, 50); err != nil || len(ch) != 2 {
		t.Fatalf("старая заявка: %+v %v", ch, err)
	}
	if _, err := feed.ApproveWith(ctx, old.ID, admin, services.FeedReviewOptions{}); err != nil {
		t.Fatal(err)
	}
	if c := get(); c.Job != "Из старой" || c.LastName != "Петров" || c.Name != "Петров Иван" {
		t.Fatalf("старая заявка не применилась: %+v", c)
	}

	// Десять одновременных нажатий — одна заявка.
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = feed.Submit(ctx, a, 10, typ, json.RawMessage(`{"job":"Двойной клик"}`), &cid, nil)
		}()
	}
	wg.Wait()
	var n int
	_ = db.QueryRow(`SELECT count(*) FROM feed_events WHERE resource_id=$1 AND status='pending' AND event_type=$2`, cid, typ).Scan(&n)
	if n != 1 {
		t.Errorf("одновременные нажатия создали %d заявок", n)
	}

	// Удаление: одна заявка на запись.
	del := models.FeedEventTypePendingDeleteClient
	d1, r1, err1 := feed.Submit(ctx, a, 10, del, json.RawMessage(`{}`), &cid, nil)
	d2, r2, err2 := feed.Submit(ctx, b, 50, del, json.RawMessage(`{}`), &cid, nil)
	if err1 != nil || err2 != nil || d1.ID != d2.ID || r1 != services.FeedResultCreated || r2 != services.FeedResultExists {
		t.Errorf("удаление: %v %v %q %q", err1, err2, r1, r2)
	}
}
