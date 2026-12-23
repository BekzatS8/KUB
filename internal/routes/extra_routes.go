package routes

import (
	"github.com/gin-gonic/gin"

	"turcompany/internal/handlers"
	"turcompany/internal/authz"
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
	Site      *handlers.SiteIntegrationHandler
	Settings  *handlers.SettingsExtrasHandler
	Templates *handlers.ClientTemplatesHandler
	Activity  *handlers.ActivityHandler
	LeadBulk  *handlers.LeadBulkHandler
	UserPrefs *handlers.UserSettingsHandler
}

// RegisterSitePublicRoutes — API для сервера сайта kubvisa.kz (07.12.2026).
// Вход по ключу доступа сайта, без JWT, поэтому вызывать ДО SetupRoutes.
func RegisterSitePublicRoutes(r *gin.Engine, h *handlers.SiteIntegrationHandler) {
	if h == nil {
		return
	}
	site := r.Group("/site/v1", h.Auth())
	{
		site.POST("/leads", h.CreateLead)
		site.POST("/contacts/lookup", h.Lookup)
		site.GET("/contacts/:id/cases", h.Cases)
		site.GET("/contacts/:id/leads", h.ContactLeads)
		site.GET("/contacts/:id/tickets", h.ContactTickets)
		site.POST("/tickets", h.CreateTicket)
		site.POST("/tickets/:id/messages", h.AddTicketMessage)
		site.GET("/dictionaries", h.Dictionaries)
		site.GET("/events", h.Events)
	}
}

// RegisterExtraRoutes регистрирует разделы, требующие входа. Вызывать СТРОГО
// после SetupRoutes: там на движок вешаются authMiddleware и ReadOnlyGuard, и
// только маршруты, добавленные после этого, их получают.
func RegisterExtraRoutes(r *gin.Engine, h ExtraHandlers) {
	// Массовые действия с лидами и очистка корзины (21.12.2026); права — в обработчике.
	if h.LeadBulk != nil {
		r.POST("/leads/bulk", h.LeadBulk.Bulk)
		r.GET("/leads/ids", h.LeadBulk.IDs)
		r.DELETE("/leads/trash", h.LeadBulk.EmptyTrash)
	}
	// Личные настройки просмотра и ночной режим (ТЗ «Доработки Ziperion» п.3–4).
	if h.UserPrefs != nil {
		r.GET("/me/settings", h.UserPrefs.Get)
		r.PUT("/me/settings/:key", h.UserPrefs.Save)
	}
	// Замечания 13.12.2026: логотип организации, соцсети и интересы в профиле.
	if h.Settings != nil {
		r.GET("/api/v1/organization/logo", h.Settings.OrgLogo)
		r.POST("/api/v1/organization/logo", h.Settings.UploadOrgLogo)
		r.DELETE("/api/v1/organization/logo", h.Settings.DeleteOrgLogo)
		r.GET("/branches/options", h.Settings.BranchOptions)
		r.GET("/profile/extras", h.Settings.GetProfileExtras)
		r.PUT("/profile/extras", h.Settings.SaveProfileExtras)
	}
	// Журнал событий Ленты (замечания 11.12.2026).
	if h.Activity != nil {
		r.GET("/api/v1/activity", h.Activity.List)
		r.GET("/api/v1/feed/all", middleware.RequirePermission("feed.view", "feed"), h.Activity.Unified)
		// Удалить из ленты / очистить ленту — только админ (21.12.2026).
		r.POST("/api/v1/feed/all/hide", middleware.RequireRoles(authz.RoleSystemAdmin), h.Activity.HideItems)
		r.POST("/api/v1/feed/all/clear", middleware.RequireRoles(authz.RoleSystemAdmin), h.Activity.ClearAll)
	}
	// Шаблоны документов клиентов из настроек (без программиста).
	if h.Templates != nil {
		tpl := r.Group("/documents/templates")
		{
			tpl.GET("", h.Templates.List)
			tpl.POST("", h.Templates.Upload)
			tpl.PUT("/:code", h.Templates.Update)
			tpl.DELETE("/:code/file", h.Templates.ResetFile)
			tpl.GET("/:code/file", h.Templates.Download)
		}
	}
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
			m.GET("/accounts", h.Mail.Accounts)
			m.GET("/account", h.Mail.GetAccount)
			m.PUT("/account", h.Mail.SaveAccount)
			m.PATCH("/account", h.Mail.UpdateSignature)
			m.DELETE("/account", h.Mail.DeleteAccount)
			m.GET("/folders", h.Mail.Folders)
			m.POST("/folders", h.Mail.CreateFolder)
			m.PATCH("/folders/:id", h.Mail.RenameFolder)
			m.DELETE("/folders/:id", h.Mail.DeleteFolder)
			m.POST("/messages/bulk", h.Mail.Bulk)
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
	// Интеграция сайта kubvisa.kz: настройки (админ, руководство) и обращения
	// клиентов из личного кабинета для сотрудников.
	if h.Site != nil {
		cfg := r.Group("/integrations/site")
		{
			cfg.GET("/settings", h.Site.GetSettings)
			cfg.PUT("/settings", h.Site.SaveSettings)
			cfg.POST("/api-key", h.Site.RotateAPIKey)
			cfg.DELETE("/api-key", h.Site.RevokeAPIKey)
			cfg.POST("/webhook-secret", h.Site.RotateWebhookSecret)
			cfg.POST("/webhook-test", h.Site.TestWebhook)
			cfg.GET("/stage-titles", h.Site.GetStageTitles)
			cfg.PUT("/stage-titles", h.Site.SaveStageTitles)
			cfg.GET("/events", h.Site.EventLog)
		}
		st := r.Group("/site-tickets")
		{
			// Раздел «Обращения с сайта» — только админ (руководству закрыт: ТЗ
			// «Доработки Ziperion» п.6).
			// Обращение из карточки клиента (/:id, ответ, статус) — как раньше.
			sectionOnly := middleware.RequireRoles(authz.RoleSystemAdmin)
			st.GET("", sectionOnly, h.Site.StaffList)
			st.GET("/count", sectionOnly, h.Site.StaffCount)
			st.GET("/requests", sectionOnly, h.Site.StaffLeadRequests)
			// Убрать из раздела удалённые на сайте заявки и вопросы (22.12.2026).
			st.POST("/requests/hide", sectionOnly, h.Site.StaffHideRequests)
			st.POST("/hide", sectionOnly, h.Site.StaffHideTickets)
			st.GET("/:id", h.Site.StaffGet)
			st.POST("/:id/reply", h.Site.StaffReply)
			st.PATCH("/:id", h.Site.StaffSetStatus)
		}
		r.GET("/clients/:id/site-tickets", h.Site.ClientTickets)
		// Ссылка на анкету клиента на сайте (15.12.2026).
		r.POST("/site-anketa/links", h.Site.CreateAnketaLink)
		r.GET("/site-anketa/links/:id", h.Site.GetAnketaLink)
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
			emp.DELETE("/trash", h.Employees.EmptyTrash)
			emp.GET("/:id", h.Employees.Get)
			emp.PUT("/:id", h.Employees.Update)
			emp.DELETE("/:id", h.Employees.Delete)
			emp.POST("/:id/restore", h.Employees.Restore)
			emp.DELETE("/:id/purge", h.Employees.Purge)
			emp.POST("/:id/photo", h.Employees.UploadPhoto)
			emp.GET("/:id/photo", h.Employees.Photo)
			emp.DELETE("/:id/photo", h.Employees.DeletePhoto)
			emp.GET("/:id/files", h.Employees.ListFiles)
			emp.POST("/:id/files", h.Employees.UploadFile)
			emp.GET("/:id/files/:fileId", h.Employees.FileContent)
			emp.DELETE("/:id/files/:fileId", h.Employees.DeleteFile)
			emp.GET("/:id/documents", h.Employees.ListDocuments)
			emp.POST("/:id/documents", h.Employees.IssueDocuments)
			emp.POST("/:id/documents/:docId/send", h.Employees.SendDocument)
			emp.POST("/:id/documents/:docId/revoke", h.Employees.RevokeDocument)
			emp.GET("/:id/documents/:docId/file", h.Employees.DocumentFile)
		}
	}
}
