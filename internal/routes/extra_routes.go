package routes

import (
	"github.com/gin-gonic/gin"

	"turcompany/internal/handlers"
	"turcompany/internal/middleware"
)

// ExtraHandlers — разделы ТЗ «доработки CRM КУБ» (ноябрь 2026), подключаемые
// отдельно от SetupRoutes, чтобы не раздувать его длинную сигнатуру. Любой из
// обработчиков может быть nil.
type ExtraHandlers struct {
	Calendar  *handlers.CalendarHandler
	Employees *handlers.EmployeeHandler
	Reminders *handlers.ReminderHandler
	Mail      *handlers.MailHandler
	Analytics *handlers.AnalyticsHandler
}

// RegisterExtraRoutes регистрирует разделы, требующие входа. Вызывать СТРОГО
// после SetupRoutes: там на движок вешаются authMiddleware и ReadOnlyGuard, и
// только маршруты, добавленные после этого, их получают.
func RegisterExtraRoutes(r *gin.Engine, h ExtraHandlers) {
	if h.Calendar != nil {
		cal := r.Group("/calendar")
		{
			cal.GET("/events", h.Calendar.List)
			cal.POST("/events", h.Calendar.Create)
			cal.PUT("/events/:id", h.Calendar.Update)
			cal.DELETE("/events/:id", h.Calendar.Delete)
		}
	}
	// Всплывающие напоминания о встречах и задачах (замечание 03.12.2026) —
	// у каждого свои, доступны всем вошедшим.
	if h.Reminders != nil {
		rem := r.Group("/reminders")
		{
			rem.GET("/due", h.Reminders.Due)
			rem.POST("/:kind/:id/snooze", h.Reminders.Snooze)
			rem.POST("/:kind/:id/dismiss", h.Reminders.Dismiss)
			rem.POST("/:kind/:id/reschedule", h.Reminders.Reschedule)
		}
	}
	// Модуль «Почта» (04.12.2026): у каждого свой ящик, доступно всем вошедшим.
	if h.Mail != nil {
		m := r.Group("/mail")
		{
			m.GET("/presets", h.Mail.Presets)
			m.GET("/account", h.Mail.GetAccount)
			m.PUT("/account", h.Mail.SaveAccount)
			m.PATCH("/account", h.Mail.UpdateSignature)
			m.DELETE("/account", h.Mail.DeleteAccount)
			m.GET("/folders", h.Mail.Folders)
			m.POST("/sync", h.Mail.Sync)
			m.GET("/unread-count", h.Mail.UnreadCount)
			m.GET("/messages", h.Mail.Messages)
			m.GET("/messages/:id", h.Mail.Message)
			m.PATCH("/messages/:id", h.Mail.UpdateFlags)
			m.DELETE("/messages/:id", h.Mail.Delete)
			m.POST("/messages/:id/move", h.Mail.Move)
			m.GET("/messages/:id/attachments/:idx", h.Mail.Attachment)
			m.POST("/send", h.Mail.Send)
		}
	}
	// Раздел «Аналитика» (04.12.2026) — по праву reports.view, как прочие отчёты.
	if h.Analytics != nil {
		an := r.Group("/reports/analytics", middleware.RequirePermission("reports.view", "reports"))
		{
			an.GET("", h.Analytics.Get)
			an.GET("/options", h.Analytics.Options)
		}
	}
	// Сотрудники и кадровые документы (п.1–2). Доступ — админ, руководство, офис-менеджер,
	// отдел кадров; шаблоны загружают админ и кадры (проверяет сервис).
	if h.Employees != nil {
		emp := r.Group("/employees")
		{
			emp.GET("", h.Employees.List)
			emp.POST("", h.Employees.Create)
			emp.GET("/positions", h.Employees.Positions)
			emp.GET("/templates", h.Employees.ListTemplates)
			emp.POST("/templates", h.Employees.UploadTemplate)
			emp.GET("/templates/:id/file", h.Employees.TemplateFile)
			emp.DELETE("/templates/:id", h.Employees.DeleteTemplate)
			emp.GET("/:id", h.Employees.Get)
			emp.PUT("/:id", h.Employees.Update)
			emp.POST("/:id/photo", h.Employees.UploadPhoto)
			emp.GET("/:id/photo", h.Employees.Photo)
			emp.GET("/:id/documents", h.Employees.ListDocuments)
			emp.POST("/:id/documents", h.Employees.IssueDocuments)
			emp.POST("/:id/documents/:docId/send", h.Employees.SendDocument)
			emp.POST("/:id/documents/:docId/revoke", h.Employees.RevokeDocument)
			emp.GET("/:id/documents/:docId/file", h.Employees.DocumentFile)
		}
	}
}
