package handlers

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

// UserSettingsHandler — личные настройки просмотра (ТЗ «Доработки Ziperion»
// п.3–4): последний вид раздела «Лиды» и «Сделки», ночной режим. Хранятся на
// сервере, поэтому одинаковы на всех устройствах сотрудника. Содержимое
// понимает только интерфейс: права при загрузке лидов проверяются как обычно.
type UserSettingsHandler struct{ db *sql.DB }

func NewUserSettingsHandler(db *sql.DB) *UserSettingsHandler { return &UserSettingsHandler{db: db} }

const userSettingMaxBytes = 16 << 10

// userSettingKeys — разделы, которые умеют сохранять вид.
var userSettingKeys = map[string]bool{"leads": true, "deals": true, "theme": true}

// Get — GET /me/settings: все настройки сотрудника одним объектом.
func (h *UserSettingsHandler) Get(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	rows, err := h.db.QueryContext(c.Request.Context(), `SELECT key, value FROM user_view_settings WHERE user_id = $1`, userID)
	if err != nil {
		log.Printf("[settings] user=%d load: %v", userID, err)
		internalError(c, "Не удалось загрузить настройки")
		return
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			internalError(c, "Не удалось загрузить настройки")
			return
		}
		out[key] = json.RawMessage(value)
	}
	if err := rows.Err(); err != nil {
		internalError(c, "Не удалось загрузить настройки")
		return
	}
	c.JSON(http.StatusOK, out)
}

// Save — PUT /me/settings/:key: сохранить вид раздела (JSON-объект целиком).
func (h *UserSettingsHandler) Save(c *gin.Context) {
	userID, _ := getUserAndRole(c)
	key := c.Param("key")
	if userID == 0 || !userSettingKeys[key] {
		badRequest(c, "Неизвестная настройка")
		return
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, userSettingMaxBytes+1))
	if err != nil || len(body) > userSettingMaxBytes || !json.Valid(body) || !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		badRequest(c, "Некорректные настройки")
		return
	}
	if _, err := h.db.ExecContext(c.Request.Context(), `
		INSERT INTO user_view_settings (user_id, key, value) VALUES ($1, $2, $3::jsonb)
		ON CONFLICT (user_id, key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, userID, key, string(body)); err != nil {
		log.Printf("[settings] user=%d save %s: %v", userID, key, err)
		internalError(c, "Не удалось сохранить настройки")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
