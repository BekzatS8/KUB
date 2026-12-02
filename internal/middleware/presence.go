package middleware

import (
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Статус «в сети» во внутреннем чате (замечание 02.12.2026): раньше он
// зависел от того, открыт ли у сотрудника конкретный чат, и залипал после
// перезапуска сервера. Теперь любой запрос сотрудника к API отмечает его
// активным; запись в БД — не чаще раза в presenceWriteEvery на человека.

const presenceWriteEvery = 30 * time.Second

var (
	presenceMu      sync.Mutex
	presenceTouchFn func(userID int)
	presenceLast    = map[int]time.Time{}
)

// SetPresenceToucher задаёт, как записать активность (обычно — в user_status).
func SetPresenceToucher(fn func(userID int)) {
	presenceMu.Lock()
	presenceTouchFn = fn
	presenceMu.Unlock()
}

// PresenceTouch — ставится после проверки токена.
func PresenceTouch() gin.HandlerFunc {
	return func(c *gin.Context) {
		if v, ok := c.Get("user_id"); ok {
			if id, ok := v.(int); ok && id > 0 {
				touchPresence(id)
			}
		}
		c.Next()
	}
}

func touchPresence(userID int) {
	now := time.Now()
	presenceMu.Lock()
	fn := presenceTouchFn
	if fn == nil || now.Sub(presenceLast[userID]) < presenceWriteEvery {
		presenceMu.Unlock()
		return
	}
	presenceLast[userID] = now
	presenceMu.Unlock()
	go fn(userID)
}
