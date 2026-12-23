package middleware

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
)

// reDocAction matches per-document action endpoints like
// /documents/123/send-for-signature or /documents/123/archive. The numeric id
// segment distinguishes them from content-creation endpoints
// (/documents, /documents/upload, /documents/create-from-client, ...), which
// must NOT be reachable directly by read-only roles — those go through the
// admin approval feed instead.
var reDocAction = regexp.MustCompile(`^/documents/\d+(/|$)`)

func RequireRoles(allowed ...int) gin.HandlerFunc {
	allowedSet := map[int]struct{}{}
	for _, r := range allowed {
		allowedSet[r] = struct{}{}
	}
	return func(c *gin.Context) {
		v, exists := c.Get("role_id")
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "no role in context"})
			return
		}
		roleID, _ := v.(int)
		if _, ok := allowedSet[roleID]; !ok {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
		c.Next()
	}
}

func ReadOnlyGuard() gin.HandlerFunc {
	// запрещаем небезопасные методы для read-only ролей
	return func(c *gin.Context) {
		roleV, _ := c.Get("role_id")
		roleID, _ := roleV.(int)
		if authz.IsReadOnly(roleID) {
			if isReadOnlyDriveWriteAllowed(c.Request.URL.Path) || isMailPath(c.Request.URL.Path) ||
				strings.HasPrefix(c.Request.URL.Path, "/me/settings/") { // свои настройки просмотра
				c.Next()
				return
			}
			switch c.Request.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				// ok
			case http.MethodPost:
				if isReadOnlyChatWriteAllowed(c.Request.URL.Path) ||
					isReadOnlyReminderAllowed(c.Request.URL.Path) ||
					isReadOnlyMessengerViewAllowed(c.Request.URL.Path) ||
					isReadOnlyDocWriteAllowed(c.Request.URL.Path) ||
					isReadOnlyReportWriteAllowed(c.Request.URL.Path) {
					c.Next()
					return
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "read-only role"})
				return
			default:
				// ОКК ведёт собственные отчёты-таблицы (ТЗ 04.07.2026, п.3):
				// создание/сохранение/удаление своих отчётов (/reports/table/my*).
				if isReadOnlyReportWriteAllowed(c.Request.URL.Path) ||
					// правка/удаление своих сообщений, снять реакцию, открепить
					reReadOnlyChatMessageAction.MatchString(c.Request.URL.Path) {
					c.Next()
					return
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "read-only role"})
				return
			}
		}
		c.Next()
	}
}

// reReportOwnAction matches the read-only role's OWN report endpoints:
// /reports/table/my (create) and /reports/table/my/<id> (save/delete).
// Чужие отчёты (/reports/table, /reports/table/user/:id, /report/:id) сюда не
// попадают — read-only роль их только просматривает (это GET).
var reReportOwnAction = regexp.MustCompile(`^/reports/table/my(?:/\d+)?$`)

func isReadOnlyReportWriteAllowed(path string) bool {
	return reReportOwnAction.MatchString(path)
}

// isReadOnlyDriveWriteAllowed — хранилище проверяет права само: в папке с
// доступом «редактирование» сотрудник создаёт папки, загружает, переименовывает,
// перемещает и удаляет в корзину; без доступа — 403 из сервиса хранилища.
// Управление доступами и корзиной закрыто правом drive.manage. ОКК работает в
// выданных ей папках (замечание 27.11.2026: «Ошибка загрузки» в папке
// «Клиентский сервис» с доступом отдела). Отправка файла клиенту
// (/drive/send) — не работа с папкой, для ОКК по-прежнему закрыта.
func isReadOnlyDriveWriteAllowed(path string) bool {
	return strings.HasPrefix(path, "/api/v1/drive/") && path != "/api/v1/drive/send"
}

// isMailPath — модуль «Почта» (04.12.2026): свой ящик ведёт каждый, в том
// числе роли только для просмотра CRM — письма не данные CRM.
func isMailPath(path string) bool {
	return strings.HasPrefix(path, "/mail/")
}

// isReadOnlyMessengerViewAllowed — окно мессенджера Wazzup открывается POST-
// запросом (ссылка на iframe для сотрудника), ничего в CRM не меняя. ОКК
// просматривает переписки (messenger.view); писать ли — решает его роль в
// Wazzup «Контроль качества» (замечание 20.11.2026: у ОКК не открывался
// мессенджер — «read-only role»).
func isReadOnlyMessengerViewAllowed(path string) bool {
	return path == "/integrations/wazzup/iframe"
}

// isReadOnlyReminderAllowed — ОКК тоже получает всплывающие напоминания о
// своих задачах и должен уметь их закрыть или отложить (иначе окно не
// закрыть). Перенос (reschedule) меняет встречу — ему недоступен.
func isReadOnlyReminderAllowed(path string) bool {
	return strings.HasPrefix(path, "/reminders/") &&
		(strings.HasSuffix(path, "/snooze") || strings.HasSuffix(path, "/dismiss"))
}

func isReadOnlyChatWriteAllowed(path string) bool {
	if path == "/chats/personal" {
		return true
	}
	if !strings.HasPrefix(path, "/chats/") {
		return false
	}
	// Вложения к своим сообщениям (фото, видео, голосовые, документы) —
	// часть переписки (замечание 02.12.2026).
	return strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/read") ||
		strings.HasSuffix(path, "/upload") || strings.HasSuffix(path, "/attachments") ||
		// мессенджер (02.12.2026): правка/удаление своего, реакции, закреп
		reReadOnlyChatMessageAction.MatchString(path)
}

var reReadOnlyChatMessageAction = regexp.MustCompile(`^/chats/\d+/messages/\d+(/reactions|/pin)?$`)

// isReadOnlyDocWriteAllowed permits a read-only role (ОКК) to:
//   - submit an approval request to the admin feed (POST /feed-events);
//   - act on an EXISTING document of its department (archive, submit,
//     send-for-signature, sign sessions, versions, ...), matched by a numeric
//     document id segment.
//
// Document creation endpoints (POST /documents, /documents/upload,
// /documents/create-from-client, /documents/create-from-lead,
// /documents/upload-with-meta) are intentionally NOT matched here, so ОКК must
// route new documents through the admin approval feed.
func isReadOnlyDocWriteAllowed(path string) bool {
	if path == "/feed-events" || path == "/api/v1/feed-events" {
		return true
	}
	return reDocAction.MatchString(path)
}
