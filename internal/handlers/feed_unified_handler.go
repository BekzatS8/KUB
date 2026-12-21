package handlers

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
)

// Unified — GET /api/v1/feed/all: единый список Ленты (замечания 14.12.2026).
// Заявки на одобрение (feed_events), заявки по пользователям и события
// журнала (activity_events) — одним списком по времени, с категорией, поиском,
// фильтрами и постраничной выдачей на сервере.
//
// Параметры: category (lead|deal|client|document|employee|user|drive),
// source (request|event), status (pending|approved|rejected|done), q,
// date_from, date_to (ГГГГ-ММ-ДД, по Астане), page, size.
//
// Видимость как раньше: админ и руководство — все заявки и журнал; остальные —
// только свои заявки. Заявки по пользователям: админ — все, HR, юрист и
// руководство — свои.
func (h *ActivityHandler) Unified(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	elevated := roleID == authz.RoleSystemAdmin || roleID == authz.RoleManagement
	userReqMode := "none"
	switch roleID {
	case authz.RoleSystemAdmin:
		userReqMode = "all"
	case authz.RoleHR, authz.RoleLegal, authz.RoleManagement:
		userReqMode = "own"
	}

	page, size := normalizedPageAndSize(c)
	if c.Query("size") == "" {
		size = 30
	}
	category := strings.TrimSpace(c.Query("category"))
	source := strings.TrimSpace(c.Query("source"))
	status := strings.TrimSpace(c.Query("status"))
	q := strings.TrimSpace(c.Query("q"))
	dateFrom := validDate(c.Query("date_from"))
	dateTo := validDate(c.Query("date_to"))

	const items = `
WITH items AS (
	SELECT 'request'::text AS source, fe.id::bigint AS id,
	       CASE WHEN fe.event_type LIKE '%lead%' THEN 'lead'
	            WHEN fe.event_type LIKE '%deal%' THEN 'deal'
	            WHEN fe.event_type LIKE '%client%' THEN 'client'
	            WHEN fe.event_type LIKE '%document%' THEN 'document'
	            ELSE 'drive' END AS category,
	       fe.event_type AS kind, fe.status,
	       ''::text AS title,
	       fe.requester_name AS actor_name,
	       TRIM(COALESCE(rv.first_name,'') || ' ' || COALESCE(rv.last_name,'')) AS reviewer_name,
	       fe.resource_id::bigint AS entity_id,
	       fe.payload AS details,
	       jsonb_build_object('id', fe.id::text, 'type', fe.event_type, 'status', fe.status,
	            'requestor_id', fe.requester_id, 'requestor_name', fe.requester_name,
	            'payload', fe.payload, 'resource_id', fe.resource_id, 'reject_reason', fe.reject_reason,
	            'reviewer_id', fe.reviewer_id,
	            'admin_name', NULLIF(TRIM(COALESCE(rv.first_name,'') || ' ' || COALESCE(rv.last_name,'')), ''),
	            'updated_at', fe.reviewed_at, 'created_at', fe.created_at) AS raw,
	       fe.created_at
	FROM feed_events fe
	LEFT JOIN users rv ON rv.id = fe.reviewer_id
	WHERE ($1 OR fe.requester_id = $2)
	UNION ALL
	SELECT 'user_request', r.id::bigint, 'user', 'user_request_' || r.action, r.status,
	       COALESCE(NULLIF(TRIM(CONCAT_WS(' ', tu.last_name, tu.first_name)), ''),
	                NULLIF(TRIM(CONCAT_WS(' ', r.request_data->>'last_name', r.request_data->>'first_name')), ''),
	                tu.email, r.request_data->>'email', ''),
	       COALESCE(NULLIF(TRIM(CONCAT_WS(' ', u.last_name, u.first_name)), ''), u.email, ''),
	       COALESCE(NULLIF(TRIM(CONCAT_WS(' ', rv.last_name, rv.first_name)), ''), rv.email, ''),
	       r.target_user_id::bigint,
	       COALESCE(r.request_data, '{}'::jsonb),
	       jsonb_build_object('id', r.id, 'requester_id', r.requester_id,
	            'requester_name', COALESCE(NULLIF(TRIM(CONCAT_WS(' ', u.last_name, u.first_name, u.middle_name)), ''), u.email, ''),
	            'action', r.action, 'target_user_id', r.target_user_id,
	            'target_user_name', COALESCE(NULLIF(TRIM(CONCAT_WS(' ', tu.last_name, tu.first_name, tu.middle_name)), ''), tu.email, ''),
	            'request_data', r.request_data, 'status', r.status, 'reviewer_id', r.reviewer_id,
	            'reviewer_name', COALESCE(NULLIF(TRIM(CONCAT_WS(' ', rv.last_name, rv.first_name, rv.middle_name)), ''), rv.email, ''),
	            'reject_reason', r.reject_reason, 'reviewed_at', r.reviewed_at, 'created_at', r.created_at),
	       r.created_at
	FROM user_approval_requests r
	LEFT JOIN users u  ON u.id = r.requester_id
	LEFT JOIN users tu ON tu.id = r.target_user_id
	LEFT JOIN users rv ON rv.id = r.reviewer_id
	WHERE $3 = 'all' OR ($3 = 'own' AND r.requester_id = $2)
	UNION ALL
	SELECT 'event', a.id, a.entity_type, a.kind, 'done', a.title,
	       COALESCE(NULLIF(TRIM(CONCAT_WS(' ', au.first_name, au.last_name)), ''), au.email, ''),
	       '', a.entity_id, a.details, NULL::jsonb, a.created_at
	FROM activity_events a
	LEFT JOIN users au ON au.id = a.actor_id
	WHERE $1 AND a.entity_type <> 'system'
	  AND NOT (a.kind = 'client_created' AND EXISTS (
	        SELECT 1 FROM site_contacts sc
	        WHERE sc.client_id = a.entity_id AND sc.created_by_site
	          AND NOT EXISTS (SELECT 1 FROM deals sd WHERE sd.client_id = a.entity_id AND sd.deleted_at IS NULL)))
)
SELECT {{COLS}} FROM items
WHERE NOT EXISTS (SELECT 1 FROM feed_hidden_items fh WHERE fh.source = items.source AND fh.item_id = items.id)
  AND ($4 = '' OR category = $4)
  AND ($5 = '' OR (CASE WHEN source = 'event' THEN 'event' ELSE 'request' END) = $5)
  AND ($6 = '' OR status = $6)
  AND ($7 = '' OR title ILIKE '%' || $7 || '%' OR actor_name ILIKE '%' || $7 || '%'
       OR reviewer_name ILIKE '%' || $7 || '%' OR details::text ILIKE '%' || $7 || '%')
  AND ($8 = '' OR created_at >= ($8::date::timestamp AT TIME ZONE 'Asia/Almaty'))
  AND ($9 = '' OR created_at <  (($9::date + 1)::timestamp AT TIME ZONE 'Asia/Almaty'))`

	args := []any{elevated, userID, userReqMode, category, source, status, q, dateFrom, dateTo}
	ctx := c.Request.Context()

	var total, pending int
	if err := h.db.QueryRowContext(ctx, sprintfSQL(items, `COUNT(*), COUNT(*) FILTER (WHERE status = 'pending')`), args...).Scan(&total, &pending); err != nil {
		log.Printf("[feed-all] count: %v", err)
		internalError(c, "Не удалось загрузить ленту")
		return
	}
	// Ожидающих — без учёта фильтров, для счётчика на странице.
	var pendingAll int
	_ = h.db.QueryRowContext(ctx, sprintfSQL(items, `COUNT(*)`),
		elevated, userID, userReqMode, "", "", "pending", "", "", "").Scan(&pendingAll)

	rows, err := h.db.QueryContext(ctx, sprintfSQL(items,
		`source, id, category, kind, status, title, actor_name, reviewer_name, entity_id, details, raw, created_at`)+`
ORDER BY created_at DESC, id DESC
LIMIT `+strconv.Itoa(size)+` OFFSET `+strconv.Itoa(offsetFromPage(page, size)), args...)
	if err != nil {
		log.Printf("[feed-all] list: %v", err)
		internalError(c, "Не удалось загрузить ленту")
		return
	}
	defer rows.Close()

	type row struct {
		Key          string          `json:"key"`
		Source       string          `json:"source"`
		ID           int64           `json:"id"`
		Category     string          `json:"category"`
		Kind         string          `json:"kind"`
		Status       string          `json:"status"`
		Title        string          `json:"title"`
		ActorName    string          `json:"actor_name"`
		ReviewerName string          `json:"reviewer_name,omitempty"`
		EntityID     *int64          `json:"entity_id,omitempty"`
		Details      json.RawMessage `json:"details"`
		Raw          json.RawMessage `json:"raw,omitempty"`
		CreatedAt    time.Time       `json:"created_at"`
	}
	out := []row{}
	for rows.Next() {
		var r row
		var entityID sql.NullInt64
		var details, raw []byte
		if err := rows.Scan(&r.Source, &r.ID, &r.Category, &r.Kind, &r.Status, &r.Title, &r.ActorName,
			&r.ReviewerName, &entityID, &details, &raw, &r.CreatedAt); err != nil {
			log.Printf("[feed-all] scan: %v", err)
			internalError(c, "Не удалось загрузить ленту")
			return
		}
		if entityID.Valid {
			v := entityID.Int64
			r.EntityID = &v
		}
		if len(details) == 0 {
			details = []byte("{}")
		}
		r.Details = details
		if len(raw) > 0 {
			r.Raw = raw
		}
		r.Key = r.Source + ":" + strconv.FormatInt(r.ID, 10)
		out = append(out, r)
	}
	c.JSON(http.StatusOK, gin.H{
		"data": out, "total": total, "page": page, "size": size,
		"pending": pendingAll, "pending_filtered": pending, "can_see_events": elevated,
		"can_delete": roleID == authz.RoleSystemAdmin,
	})
}

var feedSources = map[string]string{"request": "feed_events", "user_request": "user_approval_requests", "event": "activity_events"}

// HideItems — POST /api/v1/feed/all/hide {items:[{source,id}]}: админ убирает
// выбранные записи из ленты (21.12.2026). Ожидающие решения заявки остаются.
func (h *ActivityHandler) HideItems(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	var in struct {
		Items []struct {
			Source string `json:"source"`
			ID     int64  `json:"id"`
		} `json:"items"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.Items) == 0 {
		badRequest(c, "Не выбрано ни одной записи")
		return
	}
	if len(in.Items) > 1000 {
		badRequest(c, "За раз можно удалить не больше 1000 записей")
		return
	}
	ctx := c.Request.Context()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(c, "Не удалось удалить")
		return
	}
	defer tx.Rollback()
	hidden, pending := 0, 0
	for _, it := range in.Items {
		table, ok := feedSources[it.Source]
		if !ok || it.ID <= 0 {
			continue
		}
		if table != "activity_events" {
			var st string
			if err := tx.QueryRowContext(ctx, `SELECT status FROM `+table+` WHERE id = $1`, it.ID).Scan(&st); err == nil && st == "pending" {
				pending++
				continue
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO feed_hidden_items (source, item_id, hidden_by) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, it.Source, it.ID, userID)
		if err != nil {
			log.Printf("[feed-hide] %v", err)
			internalError(c, "Не удалось удалить")
			return
		}
		if n, _ := res.RowsAffected(); n > 0 {
			hidden++
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(c, "Не удалось удалить")
		return
	}
	c.JSON(http.StatusOK, gin.H{"hidden": hidden, "skipped_pending": pending})
}

// ClearAll — POST /api/v1/feed/all/clear: очистить ленту целиком (кроме
// ожидающих решения заявок).
func (h *ActivityHandler) ClearAll(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	ctx := c.Request.Context()
	res, err := h.db.ExecContext(ctx, `
		INSERT INTO feed_hidden_items (source, item_id, hidden_by)
		SELECT 'request', id, $1::int FROM feed_events WHERE status <> 'pending'
		UNION ALL
		SELECT 'user_request', id, $1::int FROM user_approval_requests WHERE status <> 'pending'
		UNION ALL
		SELECT 'event', id, $1::int FROM activity_events
		ON CONFLICT DO NOTHING`, userID)
	if err != nil {
		log.Printf("[feed-clear] %v", err)
		internalError(c, "Не удалось очистить ленту")
		return
	}
	n, _ := res.RowsAffected()
	var pending int
	_ = h.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM feed_events WHERE status = 'pending')
		+ (SELECT COUNT(*) FROM user_approval_requests WHERE status = 'pending')`).Scan(&pending)
	c.JSON(http.StatusOK, gin.H{"hidden": n, "skipped_pending": pending})
}

func validDate(s string) string {
	s = strings.TrimSpace(s)
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return ""
	}
	return s
}

func sprintfSQL(tpl, cols string) string {
	return strings.Replace(tpl, "{{COLS}}", cols, 1)
}
