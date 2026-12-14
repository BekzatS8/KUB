package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
)

// ActivityHandler — журнал событий Ленты (замечания 11.12.2026): подписанные
// и проверенные документы, клиенты, сделки, сотрудники, пользователи.
// Записи создают триггеры БД (миграция 118), поэтому событие попадает в
// журнал при любом способе изменения. Кто сделал — триггер знает не всегда
// (например, смену роли пользователя), это дописывает ClaimActor.
type ActivityHandler struct {
	db *sql.DB
}

func NewActivityHandler(db *sql.DB) *ActivityHandler {
	return &ActivityHandler{db: db}
}

// Запросы, после которых не ищем новых событий журнала: переписка, почта,
// календарь и т. п. — частые и к журналу отношения не имеют.
var activitySkipPrefixes = []string{
	"/chats", "/api/v1/chats", "/mail", "/calendar", "/reminders", "/auth/",
	"/site/v1", "/api/v1/drive", "/notifications", "/api/v1/notifications",
	"/wazzup", "/api/v1/wazzup", "/telephony", "/api/v1/telephony", "/presence",
}

// ClaimActor — глобальная прослойка: запоминает последний id журнала до
// запроса и после успешного запроса проставляет автора тем новым событиям,
// у которых его нет. Сотрудников, одновременно меняющих пользователей,
// сделки и клиентов в одну и ту же миллисекунду, у КУБ не бывает, поэтому
// такой привязки достаточно.
func (h *ActivityHandler) ClaimActor() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		path := c.Request.URL.Path
		for _, p := range activitySkipPrefixes {
			if strings.HasPrefix(path, p) {
				c.Next()
				return
			}
		}
		var before int64
		if err := h.db.QueryRowContext(c.Request.Context(),
			`SELECT COALESCE(MAX(id), 0) FROM activity_events`).Scan(&before); err != nil {
			c.Next()
			return
		}

		c.Next()

		if c.Writer.Status() >= 400 {
			return
		}
		actorID, _ := getUserAndRole(c)
		if actorID <= 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := h.db.ExecContext(ctx, `
			UPDATE activity_events SET actor_id = $2
			WHERE id > $1 AND actor_id IS NULL AND created_at > NOW() - INTERVAL '5 minutes'`,
			before, actorID); err != nil {
			log.Printf("[activity] claim actor: %v", err)
		}
	}
}

type activityRow struct {
	ID         int64           `json:"id"`
	Kind       string          `json:"kind"`
	EntityType string          `json:"entity_type"`
	EntityID   *int64          `json:"entity_id,omitempty"`
	Title      string          `json:"title"`
	Details    json.RawMessage `json:"details"`
	ActorID    *int            `json:"actor_id,omitempty"`
	ActorName  string          `json:"actor_name,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

// List — GET /api/v1/activity?group=&q=&page=&size=. Только админ и руководство.
func (h *ActivityHandler) List(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin && roleID != authz.RoleManagement {
		forbidden(c, "Журнал событий доступен администратору и руководству")
		return
	}
	page, size := normalizedPageAndSize(c)
	group := strings.TrimSpace(c.Query("group"))
	switch group {
	case "", "document", "client", "deal", "employee", "user":
	default:
		group = ""
	}
	q := strings.TrimSpace(c.Query("q"))

	// Клиент, созданный заявкой с сайта, появляется в журнале только когда
	// по нему заведена сделка (как и в списке клиентов, замечание 13.12).
	const where = `
		WHERE a.entity_type <> 'system' AND ($1 = '' OR a.entity_type = $1)
		  AND ($2 = '' OR a.title ILIKE '%' || $2 || '%' OR a.details::text ILIKE '%' || $2 || '%')
		  AND NOT (a.kind = 'client_created' AND EXISTS (
		        SELECT 1 FROM site_contacts sc
		        WHERE sc.client_id = a.entity_id AND sc.created_by_site
		          AND NOT EXISTS (SELECT 1 FROM deals sd WHERE sd.client_id = a.entity_id AND sd.deleted_at IS NULL)))`

	ctx := c.Request.Context()
	var total int
	if err := h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_events a`+where, group, q).Scan(&total); err != nil {
		log.Printf("[activity] count: %v", err)
		internalError(c, "Не удалось загрузить журнал событий")
		return
	}
	rows, err := h.db.QueryContext(ctx, `
		SELECT a.id, a.kind, a.entity_type, a.entity_id, a.title, a.details, a.actor_id,
		       COALESCE(NULLIF(TRIM(CONCAT_WS(' ', u.first_name, u.last_name)), ''), u.email, ''), a.created_at
		FROM activity_events a
		LEFT JOIN users u ON u.id = a.actor_id`+where+`
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT $3 OFFSET $4`, group, q, size, offsetFromPage(page, size))
	if err != nil {
		log.Printf("[activity] list: %v", err)
		internalError(c, "Не удалось загрузить журнал событий")
		return
	}
	defer rows.Close()
	out := []activityRow{}
	for rows.Next() {
		var r activityRow
		var entityID sql.NullInt64
		var actorID sql.NullInt64
		var details []byte
		if err := rows.Scan(&r.ID, &r.Kind, &r.EntityType, &entityID, &r.Title, &details, &actorID, &r.ActorName, &r.CreatedAt); err != nil {
			internalError(c, "Не удалось загрузить журнал событий")
			return
		}
		if entityID.Valid {
			v := entityID.Int64
			r.EntityID = &v
		}
		if actorID.Valid {
			v := int(actorID.Int64)
			r.ActorID = &v
		}
		r.Details = details
		out = append(out, r)
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "total": total, "page": page, "size": size})
}
