package routes

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"turcompany/internal/authz"
	"turcompany/internal/handlers"
	"turcompany/internal/middleware"
)

func SetupRoutes(
	r *gin.Engine,
	userHandler *handlers.UserHandler,
	branchHandler *handlers.BranchHandler,
	clientHandler *handlers.ClientHandler,
	clientFilesHandler *handlers.ClientFilesHandler,
	clientProfileHandler *handlers.ClientProfileHandler,
	clientAvatarHandler *handlers.ClientAvatarHandler,
	clientDocsHandler *handlers.ClientDocumentsHandler,
	roleHandler *handlers.RoleHandler,
	leadHandler *handlers.LeadHandler,
	dealHandler *handlers.DealHandler,
	authHandler *handlers.AuthHandler,
	documentHandler *handlers.DocumentHandler,
	taskHandler *handlers.TaskHandler,
	signHandler *handlers.SignSessionHandler,
	signConfirmHandler *handlers.DocumentSigningConfirmationHandler,
	telegramSignHandler *handlers.TelegramSignWebhookHandler,
	reportHandler *handlers.ReportHandler,
	managerReportHandler *handlers.ManagerReportHandler, // может быть nil
	permissionHandler *handlers.PermissionHandler,
	funnelHandler *handlers.FunnelHandler,
	funnelStageHandler *handlers.FunnelStageHandler,
	funnelTransitionRuleHandler *handlers.FunnelTransitionRuleHandler,
	verifyHandler *handlers.VerifyHandler,
	integrationsHandler *handlers.IntegrationsHandler, // может быть nil
	chatHandler *handlers.ChatHandler,
	publicSignHandler *handlers.PublicDocumentSigningHandler,
	docPublicLinkHandler *handlers.DocumentPublicLinkHandler,
	publicSigningUIHandler *handlers.PublicSigningUIHandler,
	wazzupHandler *handlers.WazzupHandler,
	telephonyHandler *handlers.TelephonyHandler, // может быть nil
	orgHandler *handlers.OrganizationHandler,
	signHistoryHandler *handlers.DocumentSignHistoryHandler,
	docVersionHandler *handlers.DocumentVersionHandler,
	feedHandler *handlers.FeedHandler,
	approvalHandler *handlers.UserApprovalHandler, // может быть nil
	feedEventHandler *handlers.FeedEventHandler, // может быть nil
	driveHandler *handlers.DriveHandler, // может быть nil
	authMiddleware gin.HandlerFunc,
) *gin.Engine {

	// =====================
	// PUBLIC (no JWT)
	// =====================

	// ✅ публичный healthcheck — всегда 200
	r.GET("/healthz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	r.GET("/favicon.ico", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	auth := r.Group("/auth")
	{
		auth.POST("/login", authHandler.Login)
		// капча для формы входа (замечания заказчика 10.11.2026)
		auth.GET("/captcha", authHandler.Captcha)
		auth.POST("/refresh", authHandler.RefreshToken)
		auth.POST("/forgot-password", authHandler.ForgotPassword)
		auth.POST("/reset-password", authHandler.ResetPassword)
	}

	r.POST("/register", userHandler.Register)
	r.POST("/register/confirm", verifyHandler.ConfirmUser)
	r.POST("/register/resend", verifyHandler.ResendUser)

	if signHandler != nil {
		signPublic := r.Group("/api/v1/sign/sessions")
		{
			signPublic.GET("/id/:id/page", signHandler.ServeSessionPage)
			signPublic.POST("/id/:id/sign", signHandler.SignByID)
			// скачивание подписанного документа (pdf/docx) — только после подписания
			signPublic.GET("/id/:id/download", signHandler.DownloadSignedByID)
			signPublic.POST("/token/:token/verify", signHandler.Verify)
			signPublic.POST("/token/:token/sign", signHandler.Sign)
		}
	}
	if signConfirmHandler != nil {
		if publicSigningUIHandler != nil {
			r.GET("/sign/email/verify", publicSigningUIHandler.ServeEmailVerifyPage)
			r.GET("/sign/sms/verify", publicSigningUIHandler.ServeSMSVerifyPage)
		} else {
			r.GET("/sign/email/verify", signConfirmHandler.VerifyEmailToken)
			r.GET("/sign/sms/verify", signConfirmHandler.VerifySMSToken)
		}
		r.GET("/api/v1/sign/email/verify", signConfirmHandler.VerifyEmailToken)
		r.GET("/api/v1/sign/email/preview", signConfirmHandler.PreviewByEmailToken)
		r.GET("/api/v1/sign/sms/verify", signConfirmHandler.VerifySMSToken)
		r.GET("/api/v1/sign/sms/preview", signConfirmHandler.PreviewBySMSToken)
		r.POST("/documents/:id/sign/confirm/email", signConfirmHandler.ConfirmByEmailCode)
		r.POST("/documents/:id/sign/confirm/sms", signConfirmHandler.ConfirmBySMSCode)
	}
	if telegramSignHandler != nil {
		r.POST("/telegram/webhook", telegramSignHandler.Handle)
	}
	if publicSignHandler != nil {
		publicDocs := r.Group("/public/documents")
		{
			publicDocs.GET("/:token", publicSignHandler.GetDocument)
			publicDocs.POST("/:token/sign", publicSignHandler.SignDocument)
		}
	}

	// PUBLIC: Telegram webhook (без JWT!)
	if integrationsHandler != nil {
		r.POST("/integrations/telegram/webhook", integrationsHandler.Webhook)
	}

	if wazzupHandler != nil {
		r.POST("/integrations/wazzup/webhook/:token", wazzupHandler.Webhook)
		r.GET("/integrations/wazzup/crm/:token/users", wazzupHandler.CRMUsers)
		r.GET("/integrations/wazzup/crm/:token/users/:id", wazzupHandler.CRMUserByID)
	}

	// PUBLIC: Binotel webhook (no JWT — Binotel calls this server-to-server)
	if telephonyHandler != nil {
		r.POST("/api/v1/integrations/binotel/webhook", telephonyHandler.BinotelWebhook)
	}

	// PUBLIC: Organization contacts (no JWT — for external websites/landing pages)
	if orgHandler != nil {
		r.GET("/api/v1/public/organization/contacts", orgHandler.GetPublicContacts)
	}

	// PUBLIC: содержимое файла хранилища по временной подписанной ссылке.
	// JWT здесь нет намеренно: <img>, <video> и <iframe> не умеют слать
	// Authorization. Авторизация — подпись ссылки + перепроверка доступа.
	if driveHandler != nil {
		r.GET("/api/v1/drive/raw/:token", driveHandler.Raw)
		r.HEAD("/api/v1/drive/raw/:token", driveHandler.Raw)
		// ZIP выбранных файлов и папок — по подписанной ссылке (п.8).
		r.GET("/api/v1/drive/zip/:token", driveHandler.Zip)
	}

	// =====================
	// PROTECTED (JWT)
	// =====================
	r.Use(authMiddleware)
	// «В сети» — по любому действию сотрудника в CRM (замечание 02.12.2026).
	r.Use(middleware.PresenceTouch())
	r.Use(middleware.ReadOnlyGuard())

	if signHandler != nil {
		signProtected := r.Group("/api/v1/sign/sessions")
		{
			signProtected.POST("", signHandler.Create)
		}
	}
	if gin.Mode() != gin.ReleaseMode {
		debug := r.Group("/debug", middleware.RequireRoles(authz.RoleSystemAdmin))
		{
			if signConfirmHandler != nil {
				debug.GET("/sign-confirmations/latest", signConfirmHandler.DebugLatest)
			}
			if verifyHandler != nil {
				debug.GET("/register-verification/latest", verifyHandler.DebugLatest)
			}
		}
	}

	if permissionHandler != nil {
		r.GET("/permissions/me", permissionHandler.GetMe)
		r.GET("/api/v1/permissions/me", permissionHandler.GetMe)
	}

	if funnelHandler != nil {
		registerFunnelsRoutes(r.Group("/funnels"), funnelHandler)
		registerFunnelsRoutes(r.Group("/api/v1/funnels"), funnelHandler)
	}

	if funnelStageHandler != nil {
		registerFunnelStagesRoutes(r.Group("/funnels"), funnelStageHandler)
		registerFunnelStagesRoutes(r.Group("/api/v1/funnels"), funnelStageHandler)
		registerStagesRoutes(r.Group("/stages"), funnelStageHandler)
		registerStagesRoutes(r.Group("/api/v1/stages"), funnelStageHandler)
	}

	if funnelTransitionRuleHandler != nil {
		registerFunnelTransitionRulesRoutes(r.Group("/funnel-transition-rules"), funnelTransitionRuleHandler)
		registerFunnelTransitionRulesRoutes(r.Group("/api/v1/funnel-transition-rules"), funnelTransitionRuleHandler)
	}

	// PRIVATE (JWT): Telegram link endpoints
	if integrationsHandler != nil {
		integr := r.Group("/integrations")
		{
			integr.GET("/telegram/link", integrationsHandler.ConfirmLink)
			integr.POST("/telegram/request-link", integrationsHandler.RequestTelegramLink)
		}
	}

	if wazzupHandler != nil {
		// messenger.view guard: hr/legal have no messenger.view → 403
		wazzup := r.Group("/integrations/wazzup", middleware.RequirePermission("messenger.view", "messenger"))
		{
			wazzup.GET("/status", wazzupHandler.Status)
			// Аккаунты Wazzup (основной и дочерний) и их состояние — для меню и настроек.
			wazzup.GET("/accounts", wazzupHandler.Accounts)
			wazzup.GET("/channels", wazzupHandler.Channels)
			// Привязка канала к филиалу (админ/руководство) — enforced в хендлере.
			wazzup.PATCH("/channels/:id/branch", wazzupHandler.SetChannelBranch)
			// Несколько филиалов у канала (Instagram для нескольких филиалов).
			wazzup.GET("/channel-branches", wazzupHandler.ChannelBranches)
			wazzup.PUT("/channels/:id/branches", wazzupHandler.SetChannelBranches)
			// Удаление «мусорного» канала из справочника (админ/руководство).
			wazzup.DELETE("/channels/:id", wazzupHandler.DeleteChannel)
			// Привязка канала к отделу (выделенная линия — напр. жалобы ОКК).
			wazzup.PATCH("/channels/:id/department", wazzupHandler.SetChannelDepartment)
			// Доступ сотрудников к чатам номера (админ/руководство) — окно как
			// «Выбор ролей» в кабинете Wazzup, для аккаунта без кабинета.
			// Instagram для аккаунта без кабинета: канал через API + вход через Facebook.
			wazzup.POST("/channels/instagram", wazzupHandler.ConnectInstagram)
			wazzup.GET("/instagram/settings", wazzupHandler.InstagramSettings)
			wazzup.PUT("/instagram/settings", wazzupHandler.SaveInstagramSettings)
			wazzup.GET("/instagram/link", wazzupHandler.InstagramConnectLink)
			wazzup.POST("/instagram/login", wazzupHandler.InstagramLogin)
			wazzup.POST("/instagram/accounts", wazzupHandler.InstagramAccounts)
			wazzup.GET("/channels/:id/roles", wazzupHandler.ChannelRoles)
			wazzup.PUT("/channels/:id/roles", wazzupHandler.SetChannelRoles)
			wazzup.DELETE("/channels/:id/roles", wazzupHandler.ResetChannelRoles)
			wazzup.GET("/departments", wazzupHandler.Departments)
			// Ссылка на встроенный iframe добавления канала (White Label, админ/рук.).
			wazzup.GET("/channels/connect-link", wazzupHandler.ChannelConnectLink)
			wazzup.GET("/dialogs", wazzupHandler.Dialogs)
			wazzup.GET("/dialogs/:id/messages", wazzupHandler.DialogMessages)
			wazzup.POST("/dialogs/:id/messages", wazzupHandler.SendDialogMessage)
			wazzup.POST("/setup", wazzupHandler.Setup)
			wazzup.POST("/iframe", wazzupHandler.Iframe)
			wazzup.POST("/send", wazzupHandler.SendMessage)
		}
	}

	// TELEPHONY — JWT + telephony.view
	if telephonyHandler != nil {
		tGroup := r.Group("/api/v1/telephony", middleware.RequirePermission("telephony.view", "telephony"))
		{
			tGroup.GET("/calls", telephonyHandler.ListCalls)
			tGroup.GET("/calls/:id", telephonyHandler.GetCall)
			tGroup.POST("/calls/initiate", telephonyHandler.InitiateCall)
			tGroup.POST("/sync", telephonyHandler.SyncCalls)
		}
		// Per-entity call history (uses existing entity id param)
		clientCalls := r.Group("/api/v1/clients", middleware.RequirePermission("telephony.view", "telephony"))
		{
			clientCalls.GET("/:id/calls", telephonyHandler.ListClientCalls)
		}
		leadCalls := r.Group("/api/v1/leads", middleware.RequirePermission("telephony.view", "telephony"))
		{
			leadCalls.GET("/:id/calls", telephonyHandler.ListLeadCalls)
		}
	}

	// USERS
	profile := r.Group("/profile")
	{
		profile.GET("", userHandler.GetProfile)
		profile.PATCH("", userHandler.UpdateProfile)
		profile.POST("/avatar", userHandler.UploadProfileAvatar)
		profile.PATCH("/avatar/crop", userHandler.UpdateProfileAvatarCrop)
		profile.DELETE("/avatar", userHandler.DeleteProfileAvatar)
		profile.GET("/avatar/content", userHandler.ServeMyAvatar)
	}

	users := r.Group("/users")
	{
		users.POST("", middleware.RequirePermission("users.create", "user"), userHandler.CreateUser)
		users.GET("/me", userHandler.GetMyProfile)
		users.GET("/count", middleware.RequirePermission("users.view", "user"), userHandler.GetUserCount)
		users.GET("/count/role/:role_id", middleware.RequirePermission("users.view", "user"), userHandler.GetUserCountByRole)
		users.GET("", middleware.RequirePermission("users.view", "user"), userHandler.ListUsers)
		users.GET("/:id/avatar/content", userHandler.ServeUserAvatar)
		users.GET("/:id", middleware.RequirePermission("users.view", "user"), userHandler.GetUserByID)
		users.PUT("/:id", middleware.RequirePermission("users.update", "user"), userHandler.UpdateUser)
		// Самостоятельная смена своего пароля — любому авторизованному (подтверждая
		// текущим). Регистрируем ДО /:id/password (статический /me приоритетнее).
		users.PUT("/me/password", userHandler.ChangeOwnPassword)
		users.PUT("/:id/password", middleware.RequirePermission("users.update", "user"), userHandler.ChangeUserPassword)
		users.DELETE("/:id", middleware.RequirePermission("users.delete", "user"), userHandler.DeleteUser)
		// Блокировка/разблокировка — прямое действие для юриста (без подтверждения)
		users.POST("/:id/block", middleware.RequirePermission("users.block", "user"), userHandler.BlockUser)
		users.POST("/:id/unblock", middleware.RequirePermission("users.block", "user"), userHandler.UnblockUser)
	}

	// USER APPROVAL REQUESTS — запросы юриста/HR на create/delete, одобряемые администратором
	if approvalHandler != nil {
		// Requester (HR/Legal/Management) may view their own requests
		userReqsMy := r.Group("/api/v1/user-requests", middleware.RequireRoles(authz.RoleHR, authz.RoleLegal, authz.RoleManagement, authz.RoleSystemAdmin))
		{
			userReqsMy.GET("/my", approvalHandler.ListMyRequests)
		}
		// Admin: view all + approve/reject
		userReqs := r.Group("/api/v1/user-requests", middleware.RequireRoles(authz.RoleSystemAdmin))
		{
			userReqs.GET("", approvalHandler.List)
			userReqs.POST("/:id/approve", approvalHandler.Approve)
			userReqs.POST("/:id/reject", approvalHandler.Reject)
		}
	}

	// BRANCHES — read gated by branches.view (admin + management only);
	// create/update/delete are admin-only (RequirePermission + handler role check).
	branches := r.Group("/branches")
	{
		branches.GET("", middleware.RequirePermission("branches.view", "branch"), branchHandler.List)
		branches.GET("/:id", middleware.RequirePermission("branches.view", "branch"), branchHandler.GetByID)
		branches.POST("", middleware.RequirePermission("branches.create", "branch"), branchHandler.Create)
		branches.PUT("/:id", middleware.RequirePermission("branches.update", "branch"), branchHandler.Update)
		branches.DELETE("/:id", middleware.RequirePermission("branches.delete", "branch"), branchHandler.Delete)
	}

	// ORGANIZATION (singleton settings)
	if orgHandler != nil {
		r.GET("/api/v1/organization", orgHandler.Get)
		r.PUT("/api/v1/organization", orgHandler.Update)
	}

	// CLIENTS — guarded per action (mirrors /deals). Action gate = RequirePermission;
	// scope is still enforced in ClientService (getClientByIDWithScope + clientMatchesScope).
	// hr has no clients.* → 403 on all; legal has clients.view only → reads pass, writes → 403.
	// NOTE: /:id/profile and /:id/files/* stay service-enforced (ensureClientAccess) — untouched.
	clients := r.Group("/clients")
	{
		clients.POST("", middleware.RequirePermission("clients.create", "client"), clientHandler.Create)
		clients.GET("", middleware.RequirePermission("clients.view", "client"), clientHandler.List)
		clients.GET("/individual", middleware.RequirePermission("clients.view", "client"), clientHandler.ListIndividuals)
		clients.GET("/company", middleware.RequirePermission("clients.view", "client"), clientHandler.ListCompanies)
		clients.GET("/my", middleware.RequirePermission("clients.view", "client"), clientHandler.ListMy)
		clients.PUT("/:id", middleware.RequirePermission("clients.update", "client"), clientHandler.Update)
		clients.PATCH("/:id", middleware.RequirePermission("clients.update", "client"), clientHandler.Patch)
		clients.DELETE("/:id", middleware.RequirePermission("clients.delete", "client"), clientHandler.Delete)
		// корзина (ТЗ 04.07.2026, п.7.1)
		clients.POST("/:id/restore", middleware.RequirePermission("clients.delete", "client"), clientHandler.Restore)
		clients.DELETE("/:id/purge", middleware.RequirePermission("clients.delete", "client"), clientHandler.Purge)
		clients.POST("/:id/archive", middleware.RequirePermission("clients.update", "client"), clientHandler.Archive)
		clients.POST("/:id/unarchive", middleware.RequirePermission("clients.update", "client"), clientHandler.Unarchive)
		clients.GET("/:id/completeness", middleware.RequirePermission("clients.view", "client"), clientHandler.GetCompleteness)
		// Примечание в карточке клиента (замечание визового отдела 30.11.2026).
		clients.GET("/:id/notes", middleware.RequirePermission("clients.view", "client"), clientHandler.ListNotes)
		clients.POST("/:id/notes", middleware.RequirePermission("clients.update", "client"), clientHandler.AddNote)
		clients.PUT("/:id/notes/:noteId", middleware.RequirePermission("clients.update", "client"), clientHandler.UpdateNote)
		clients.DELETE("/:id/notes/:noteId", middleware.RequirePermission("clients.update", "client"), clientHandler.DeleteNote)
		if clientProfileHandler != nil {
			clients.GET("/:id/profile", clientProfileHandler.GetProfile)
		}
		if clientFilesHandler != nil {
			clients.POST("/:id/files", clientFilesHandler.Upload)
			clients.GET("/:id/files/primary", clientFilesHandler.ServePrimaryInline)
			clients.GET("/:id/files/primary/download", clientFilesHandler.ServePrimaryDownload)
			// вложения-документы клиента (паспорт, удостоверение, права, дипломы,
			// справки): список, загрузка, просмотр/скачивание, удаление
			clients.GET("/:id/attachments", clientFilesHandler.ListAttachments)
			clients.POST("/:id/attachments", clientFilesHandler.UploadAttachment)
			clients.GET("/:id/attachments/:fileId", clientFilesHandler.ServeAttachmentInline)
			clients.GET("/:id/attachments/:fileId/download", clientFilesHandler.ServeAttachmentDownload)
			clients.DELETE("/:id/attachments/:fileId", clientFilesHandler.DeleteAttachment)
		}
		if clientAvatarHandler != nil {
			clients.POST("/:id/avatar", middleware.RequirePermission("clients.update", "client"), clientAvatarHandler.Upload)
			clients.PATCH("/:id/avatar/crop", middleware.RequirePermission("clients.update", "client"), clientAvatarHandler.UpdateCrop)
			clients.DELETE("/:id/avatar", middleware.RequirePermission("clients.update", "client"), clientAvatarHandler.Delete)
			clients.GET("/:id/avatar/content", clientAvatarHandler.Serve)
		}
		if clientDocsHandler != nil {
			clients.GET("/:id/documents", middleware.RequirePermission("documents.view", "client"), clientDocsHandler.ListDocuments)
			clients.POST("/:id/documents", middleware.RequirePermission("documents.create", "client"), clientDocsHandler.CreateDocument)
		}
		clients.GET("/:id", middleware.RequirePermission("clients.view", "client"), clientHandler.GetByID)
	}

	// ROLES — read-only list open to HR and Legal (needed for user creation form);
	// all write operations and admin stats remain system-admin only.
	{
		rolesAdminOnly := r.Group("/roles", middleware.RequireRoles(authz.RoleSystemAdmin))
		rolesAdminOnly.POST("", roleHandler.CreateRole)
		rolesAdminOnly.GET("/count", roleHandler.GetRoleCount)
		rolesAdminOnly.GET("/with-user-counts", roleHandler.GetRolesWithUserCounts)
		rolesAdminOnly.PUT("/:id", roleHandler.UpdateRole)
		rolesAdminOnly.DELETE("/:id", roleHandler.DeleteRole)

		rolesReadable := r.Group("/roles", middleware.RequireRoles(
			authz.RoleSystemAdmin, authz.RoleManagement, authz.RoleHR, authz.RoleLegal,
		))
		rolesReadable.GET("", roleHandler.ListRoles)
		rolesReadable.GET("/:id", roleHandler.GetRoleByID)
	}

	// LEADS
	leads := r.Group("/leads")
	{
		leads.POST("", middleware.RequirePermission("leads.create", "lead"), leadHandler.Create)
		leads.GET("/:id", middleware.RequirePermission("leads.view", "lead"), leadHandler.GetByID)
		leads.PUT("/:id", middleware.RequirePermission("leads.update", "lead"), leadHandler.Update)
		leads.DELETE("/:id", middleware.RequirePermission("leads.delete", "lead"), leadHandler.Delete)
		leads.POST("/:id/archive", middleware.RequirePermission("leads.update", "lead"), leadHandler.Archive)
		leads.POST("/:id/unarchive", middleware.RequirePermission("leads.update", "lead"), leadHandler.Unarchive)
		// корзина (ТЗ 04.07.2026, п.7.1): восстановление и окончательное удаление — только админ
		leads.POST("/:id/restore", middleware.RequirePermission("leads.delete", "lead"), leadHandler.Restore)
		leads.DELETE("/:id/purge", middleware.RequirePermission("leads.delete", "lead"), leadHandler.Purge)
		// convert lead → deal is a deal-creation action: gate on deals.create
		// (visa/partner/qc/hr/legal have no deals.create → 403, same as POST /deals).
		leads.PUT("/:id/convert", middleware.RequirePermission("deals.create", "deal"), leadHandler.ConvertToDeal)
		leads.PUT("/:id/convert-with-client", middleware.RequirePermission("deals.create", "deal"), leadHandler.ConvertToDealWithClient)
		leads.GET("", middleware.RequirePermission("leads.view", "lead"), leadHandler.List)
		leads.GET("/my", middleware.RequirePermission("leads.view", "lead"), leadHandler.ListMy)
		// Лид переписки — кнопка «Профиль» в шапке чата мессенджера (ТЗ п.4).
		leads.GET("/by-chat", middleware.RequirePermission("leads.view", "lead"), leadHandler.FindByChat)
		// Передать лид другому сотруднику — админ и руководство любой, сотрудник
		// свой (замечание 03.12.2026; права проверяет сервис).
		leads.POST("/:id/assign", middleware.RequirePermission("leads.update", "lead"), leadHandler.Assign)
		leads.GET("/:id/assignees", middleware.RequirePermission("leads.update", "lead"), leadHandler.Assignees)
		// «Взять себе» — любой, кто работает с лидами, пока у лида нет ответственного.
		leads.POST("/:id/take", middleware.RequirePermission("leads.update", "lead"), leadHandler.Take)
		// Карточка лида (ТЗ «доработки CRM КУБ», п.3): краткая информация,
		// передача оператором в продажи, «Вернуть лид», объединение, история.
		leads.PUT("/:id/brief", middleware.RequirePermission("leads.update", "lead"), leadHandler.UpdateBrief)
		leads.POST("/:id/hand-to-sales", middleware.RequirePermission("leads.update", "lead"), leadHandler.HandToSales)
		leads.POST("/:id/return", middleware.RequirePermission("leads.update", "lead"), leadHandler.ReturnLead)
		leads.POST("/:id/merge", middleware.RequirePermission("leads.update", "lead"), leadHandler.MergeLeads)
		leads.GET("/:id/history", middleware.RequirePermission("leads.view", "lead"), leadHandler.History)
		leads.POST("/:id/status", middleware.RequirePermission("leads.update", "lead"), leadHandler.UpdateStatus)
		// kanban stage move (ТЗ 04.07.2026, п.1.1)
		leads.POST("/:id/move", middleware.RequirePermission("leads.update", "lead"), leadHandler.Move)
		if funnelHandler != nil {
			leads.PATCH("/:id/funnel", middleware.RequirePermission(authz.ActionLeadsMoveBetweenFunnels, "lead"), funnelHandler.MoveLeadToFunnel)
		}
	}

	if funnelHandler != nil {
		apiLeads := r.Group("/api/v1/leads")
		{
			apiLeads.PATCH("/:id/funnel", middleware.RequirePermission(authz.ActionLeadsMoveBetweenFunnels, "lead"), funnelHandler.MoveLeadToFunnel)
		}
	}

	// DEALS — guarded per action; visa/partner have no deals.* permissions → 403
	deals := r.Group("/deals")
	{
		deals.POST("", middleware.RequirePermission("deals.create", "deal"), dealHandler.Create)
		deals.GET("/:id", middleware.RequirePermission("deals.view", "deal"), dealHandler.GetByID)
		deals.PUT("/:id", middleware.RequirePermission("deals.update", "deal"), dealHandler.Update)
		deals.DELETE("/:id", middleware.RequirePermission("deals.delete", "deal"), dealHandler.Delete)
		deals.POST("/:id/archive", middleware.RequirePermission("deals.update", "deal"), dealHandler.Archive)
		deals.POST("/:id/unarchive", middleware.RequirePermission("deals.update", "deal"), dealHandler.Unarchive)
		// корзина (ТЗ 04.07.2026, п.7.1)
		deals.POST("/:id/restore", middleware.RequirePermission("deals.delete", "deal"), dealHandler.Restore)
		deals.DELETE("/:id/purge", middleware.RequirePermission("deals.delete", "deal"), dealHandler.Purge)
		deals.GET("", middleware.RequirePermission("deals.view", "deal"), dealHandler.List)
		deals.GET("/my", middleware.RequirePermission("deals.view", "deal"), dealHandler.ListMy)
		deals.POST("/:id/status", middleware.RequirePermission("deals.update", "deal"), dealHandler.UpdateStatus)
		deals.POST("/:id/move", middleware.RequirePermission("deals.update", "deal"), dealHandler.Move)
		// «Взять себе» — сделка без ответственного (например, уволенного сотрудника).
		deals.POST("/:id/take", middleware.RequirePermission("deals.update", "deal"), dealHandler.Take)
		deals.GET("/:id/history", middleware.RequirePermission("deals.view", "deal"), dealHandler.GetHistory)
	}

	// DOCUMENTS — RequirePermission guard per endpoint; public signing routes are above (no JWT)
	docs := r.Group("/documents")
	{
		docs.GET("", middleware.RequirePermission("documents.view", "document"), documentHandler.ListDocuments)
		docs.GET("/types", middleware.RequirePermission("documents.view", "document"), documentHandler.ListDocumentTypes)
		// предпросмотр шаблона (docx с подписями полей) — всем, кто видит документы
		docs.GET("/types/:doc_type/preview", middleware.RequirePermission("documents.view", "document"), documentHandler.PreviewDocumentType)
		// раскладка шаблонов по отделам — только админ (проверка в хендлере)
		docs.PUT("/types/:doc_type/departments", middleware.RequirePermission("documents.update", "document"), documentHandler.SetTemplateDepartments)
		docs.POST("", middleware.RequirePermission("documents.create", "document"), documentHandler.CreateDocument)
		docs.POST("/upload", middleware.RequirePermission("documents.create", "document"), documentHandler.Upload)
		docs.POST("/upload-with-meta", middleware.RequirePermission("documents.create", "document"), documentHandler.UploadWithMeta)
		docs.GET("/:id", middleware.RequirePermission("documents.view", "document"), documentHandler.GetDocument)
		docs.DELETE("/:id", middleware.RequirePermission("documents.delete", "document"), documentHandler.DeleteDocument)
		// корзина (ТЗ 04.07.2026, п.7.1)
		docs.POST("/:id/restore", middleware.RequirePermission("documents.delete", "document"), documentHandler.RestoreDocument)
		docs.DELETE("/:id/purge", middleware.RequirePermission("documents.delete", "document"), documentHandler.PurgeDocument)
		docs.POST("/:id/archive", middleware.RequirePermission("documents.update", "document"), documentHandler.ArchiveDocument)
		docs.POST("/:id/unarchive", middleware.RequirePermission("documents.update", "document"), documentHandler.UnarchiveDocument)
		docs.POST("/create-from-lead", middleware.RequirePermission("documents.create", "document"), documentHandler.CreateDocumentFromLead)
		docs.POST("/create-from-client", middleware.RequirePermission("documents.create", "document"), documentHandler.CreateDocumentFromClient)
		docs.GET("/deal/:dealid", middleware.RequirePermission("documents.view", "document"), documentHandler.ListDocumentsByDeal)
		docs.GET("/:id/file", middleware.RequirePermission("documents.view", "document"), documentHandler.ServeFile)
		docs.GET("/:id/download", middleware.RequirePermission("documents.download", "document"), documentHandler.Download)
		// Отправка на проверку — для всех, кто работает с документами (см.
		// authz.CanSubmitDocument в сервисе). Роут-гейт мягкий (documents.view),
		// точная граница — в сервисе (create|update + доступ к сделке + draft).
		docs.POST("/:id/submit", middleware.RequirePermission("documents.view", "document"), documentHandler.Submit)
		docs.POST("/:id/review", middleware.RequirePermission("documents.update", "document"), documentHandler.Review)
		docs.POST("/:id/send-for-signature", middleware.RequirePermission("documents.send", "document"), documentHandler.SendForSignature)
		docs.POST("/:id/sign", middleware.RequirePermission("documents.update", "document"), documentHandler.Sign)
		if signConfirmHandler != nil {
			docs.POST("/:id/sign/start", middleware.RequirePermission("documents.send", "document"), signConfirmHandler.StartSigning)
			docs.POST("/:id/sign/start/email", middleware.RequirePermission("documents.send", "document"), signConfirmHandler.StartSigningEmail)
			docs.POST("/:id/sign/start/sms", middleware.RequirePermission("documents.send", "document"), signConfirmHandler.StartSigningSMS)
			docs.GET("/:id/sign/contact-options", middleware.RequirePermission("documents.view", "document"), signConfirmHandler.ContactOptions)
			docs.GET("/:id/sign/status", middleware.RequirePermission("documents.view", "document"), signConfirmHandler.Status)
			if docPublicLinkHandler != nil {
				docs.POST("/:id/generate-sign-link", middleware.RequirePermission("documents.send", "document"), docPublicLinkHandler.GenerateSignLink)
			}
		}
		if signHistoryHandler != nil {
			docs.GET("/:id/sign/history", middleware.RequirePermission("documents.view", "document"), signHistoryHandler.GetSignHistory)
		}
		if docVersionHandler != nil {
			docs.GET("/:id/versions", middleware.RequirePermission("documents.view", "document"), docVersionHandler.ListVersions)
			docs.POST("/:id/versions", middleware.RequirePermission("documents.update", "document"), docVersionHandler.UploadVersion)
			docs.GET("/:id/versions/:vid/file", middleware.RequirePermission("documents.view", "document"), docVersionHandler.ServeVersionFile)
			docs.POST("/:id/versions/:vid/restore", middleware.RequirePermission("documents.update", "document"), docVersionHandler.RestoreVersion)
		}
	}

	// CHATS — gated by chat.view; all roles currently have it, but the guard
	// blocks future roles without it and provides explicit 403 over silent 200.
	chats := r.Group("/chats", middleware.RequirePermission("chat.view", "chat"))
	{
		chats.GET("/users", chatHandler.ListChatDirectoryUsers)
		chats.GET("", chatHandler.ListChats)
		chats.GET("/search", chatHandler.SearchChats)
		chats.GET("/unread", chatHandler.ListUnread)
		chats.GET("/status/:id", chatHandler.GetUserStatus)
		chats.GET("/:id/pins", chatHandler.ListPins)
		chats.GET("/:id/favorites", chatHandler.ListFavorites)

		chats.POST("/personal", chatHandler.CreatePersonalChat)
		chats.POST("/group", chatHandler.CreateGroupChat)

		chats.POST("/:id/add-members", chatHandler.AddMembers)
		chats.DELETE("/:id/members/:user_id", chatHandler.RemoveMember)
		chats.POST("/:id/leave", chatHandler.LeaveChat)
		chats.POST("/:id/read", chatHandler.MarkRead)
		chats.POST("/:id/upload", chatHandler.UploadAttachment)
		chats.POST("/:id/attachments", chatHandler.UploadAttachmentAlias)

		chats.DELETE("/:id", middleware.RequirePermission("chat.delete", "chat"), chatHandler.DeleteChat)

		chats.GET("/:id/info", chatHandler.GetChatInfo)
		chats.GET("/:id/search", chatHandler.SearchMessages)
		chats.GET("/:id/messages", chatHandler.ListMessages)
		chats.POST("/:id/messages", chatHandler.SendMessage)
		chats.PATCH("/:id/messages/:message_id", chatHandler.EditMessage)
		// Своё сообщение удаляет любой (у себя — любое); у всех — автор или
		// владелец/админ группы, проверка в сервисе (мессенджер, 02.12.2026).
		chats.DELETE("/:id/messages/:message_id", chatHandler.DeleteMessage)
		chats.POST("/:id/messages/:message_id/reactions", chatHandler.ReactMessage)
		chats.DELETE("/:id/messages/:message_id/reactions", chatHandler.UnreactMessage)
		chats.GET("/:id/avatar", chatHandler.GetChatAvatar)
		chats.POST("/:id/avatar", chatHandler.UploadChatAvatar)
		chats.DELETE("/:id/avatar", chatHandler.DeleteChatAvatar)
		chats.PATCH("/:id", chatHandler.RenameChat)
		chats.POST("/:id/messages/:message_id/pin", chatHandler.PinMessage)
		chats.DELETE("/:id/messages/:message_id/pin", chatHandler.UnpinMessage)
		chats.POST("/:id/messages/:message_id/favorite", chatHandler.FavoriteMessage)
		chats.DELETE("/:id/messages/:message_id/favorite", chatHandler.UnfavoriteMessage)

		chats.GET("/:id/ws", chatHandler.Stream)
		r.GET("/attachments/:id/download", chatHandler.DownloadAttachment)
	}

	// TASKS
	tasks := r.Group("/tasks",
		middleware.RequireRoles(
			authz.RoleSales,
			authz.RoleControl,
			authz.RoleManagement,
			authz.RoleSystemAdmin,
			authz.RoleVisa,
			authz.RolePartner,
			authz.RoleHR,
			authz.RoleLegal,
		),
	)
	{
		tasks.POST("", taskHandler.Create)
		tasks.GET("", taskHandler.GetAll)
		// nagging notifications (ТЗ 04.07.2026, п.4.1) — before /:id so the
		// static segment wins
		tasks.GET("/notifications", taskHandler.Notifications)
		// Список исполнителей по филиалам (ТЗ «доработки CRM КУБ», п.11).
		tasks.GET("/assignees", taskHandler.Assignees)
		tasks.POST("/notifications/ack", taskHandler.AckNotifications)
		tasks.GET("/:id", taskHandler.GetByID)
		tasks.PUT("/:id", taskHandler.Update)
		// В корзину и обратно — админ/руководство и постановщик задачи (права
		// проверяет services.CanTrashTask); окончательно — только админ.
		tasks.DELETE("/:id", taskHandler.Delete)
		tasks.POST("/:id/restore", taskHandler.Restore)
		tasks.DELETE("/:id/purge", middleware.RequirePermission("tasks.delete", "task"), taskHandler.Purge)
		tasks.POST("/:id/status", taskHandler.ChangeStatus)
		tasks.POST("/:id/assign", taskHandler.Assign)
		tasks.POST("/:id/complete", taskHandler.Complete)
		tasks.POST("/:id/remind-later", taskHandler.RemindLater)
		tasks.POST("/:id/archive", taskHandler.Archive)
		tasks.POST("/:id/unarchive", taskHandler.Unarchive)
	}

	// FEED — лента действий, видимость записей зависит от роли
	if feedHandler != nil {
		r.GET("/api/v1/feed", middleware.RequirePermission("feed.view", "feed"), feedHandler.List)
	}

	// FEED EVENTS — запросы на подтверждение от визового и других отделов
	if feedEventHandler != nil {
		for _, prefix := range []string{"/feed-events", "/api/v1/feed-events"} {
			fe := r.Group(prefix, middleware.RequirePermission("feed.view", "feed"))
			fe.POST("", feedEventHandler.Create)
			fe.GET("", feedEventHandler.List)
			fe.GET("/pending", feedEventHandler.OwnPending)
			fe.GET("/:id/changes", feedEventHandler.Changes)
			fe.POST("/:id/approve", feedEventHandler.Approve)
			fe.POST("/:id/reject", feedEventHandler.Reject)
		}
	}

	// Личные отчёты-таблицы сотрудников (ТЗ 04.07.2026, п.3):
	// свои отчёты доступны всем бизнес-ролям; список и просмотр чужих —
	// руководство/админ/КК (проверка в хендлере).
	if managerReportHandler != nil {
		reportTables := r.Group("/reports/table")
		{
			reportTables.GET("/my", managerReportHandler.ListMy)
			reportTables.POST("/my", managerReportHandler.CreateMy)
			// порядок вкладок «Мои отчёты» — до /my/:id, иначе wildcard перехватит
			reportTables.PUT("/my/order", managerReportHandler.ReorderMy)
			// корзина сотрудника — до /my/:id, отдельным путём (иначе конфликт wildcard)
			reportTables.GET("/my-trash", managerReportHandler.ListMyTrash)
			reportTables.GET("/my/:id", managerReportHandler.GetMy)
			reportTables.GET("/my/:id/export", managerReportHandler.ExportMy)
			reportTables.PUT("/my/:id", managerReportHandler.SaveMy)
			reportTables.POST("/my/:id/append-rows", managerReportHandler.AppendRowsMy)
			reportTables.DELETE("/my/:id", managerReportHandler.DeleteMy)
			reportTables.POST("/my/:id/restore", managerReportHandler.RestoreMy)
			reportTables.DELETE("/my/:id/purge", managerReportHandler.PurgeMy)
			reportTables.GET("", managerReportHandler.List)
			// поиск по названию и тексту отчётов сотрудников (п.12)
			reportTables.GET("/search", managerReportHandler.Search)
			// корзина админа — все удалённые отчёты
			reportTables.GET("/trash", managerReportHandler.ListTrash)
			reportTables.GET("/user/:id", managerReportHandler.ListByUser)
			reportTables.GET("/report/:id", managerReportHandler.GetReport)
			reportTables.POST("/report/:id/restore", managerReportHandler.RestoreReport)
			reportTables.DELETE("/report/:id/purge", managerReportHandler.PurgeReport)
			// экспорт в Excel — руководство/админ/КК; правка/удаление чужого — админ
			reportTables.GET("/report/:id/export", managerReportHandler.ExportReport)
			reportTables.PUT("/report/:id", managerReportHandler.SaveReport)
			// копировать / передать отчёт другому сотруднику — админ (21.12.2026)
			reportTables.POST("/report/:id/share", managerReportHandler.ShareReport)
			reportTables.DELETE("/report/:id", managerReportHandler.DeleteReport)
		}
	}

	// REPORTS — requires reports.view (admin, management, quality_control per permission matrix)
	reports := r.Group("/reports", middleware.RequirePermission("reports.view", "reports"))
	{
		reports.GET("/funnel", reportHandler.GetFunnel)
		reports.GET("/leads", reportHandler.GetLeadsSummary)
		reports.GET("/revenue", reportHandler.GetRevenue)
		reports.GET("/revenue/export", reportHandler.ExportRevenue)
	}

	// =====================
	// DRIVE — хранилище файлов
	// =====================
	// Смотреть может любой авторизованный: сервис показывает только то, к чему
	// у пользователя есть доступ. Управление — по праву drive.manage (админ).
	if driveHandler != nil {
		drive := r.Group("/api/v1/drive")
		{
			drive.GET("/nodes", driveHandler.List)
			drive.GET("/nodes/:id/link", driveHandler.Link)
			drive.GET("/nodes/:id/properties", driveHandler.Properties)
			// Отправка файлов клиенту: мессенджер CRM или почта (доступ к
			// файлам и мессенджеру проверяются в хендлере и сервисе).
			drive.POST("/send", driveHandler.Send)
			// Работа с содержимым: администратору — везде, сотруднику — внутри
			// папки с доступом «редактирование» (проверяет сервис).
			drive.POST("/folders", driveHandler.CreateFolder)
			drive.POST("/files", driveHandler.Upload)
			// Большие файлы — частями (каждый кусок меньше лимитов nginx и прокси).
			drive.POST("/uploads", driveHandler.StartUpload)
			drive.PUT("/uploads/:id", driveHandler.UploadChunk)
			drive.POST("/uploads/:id/complete", driveHandler.CompleteUpload)
			drive.DELETE("/uploads/:id", driveHandler.CancelUpload)
			drive.PATCH("/nodes/:id", driveHandler.Rename)
			drive.DELETE("/nodes/:id", driveHandler.Delete)
			drive.POST("/delete", driveHandler.DeleteMany)
			drive.POST("/move", driveHandler.Move)
			drive.POST("/copy", driveHandler.Copy)
			// ТЗ «доработки CRM КУБ», п.8: пароли, загрузка папками, ZIP,
			// архивировать/разархивировать.
			drive.POST("/nodes/:id/unlock", driveHandler.Unlock)
			drive.PUT("/nodes/:id/password", driveHandler.SetPassword)
			drive.POST("/folders/path", driveHandler.EnsureFolderPath)
			drive.POST("/zip-link", driveHandler.ZipLink)
			drive.POST("/archive", driveHandler.Archive)
			drive.POST("/nodes/:id/unarchive", driveHandler.Unarchive)

			manage := drive.Group("", middleware.RequirePermission("drive.manage", "drive"))
			manage.GET("/nodes/:id/shares", driveHandler.ListShares)
			manage.POST("/nodes/:id/shares", driveHandler.Share)
			manage.DELETE("/shares/:id", driveHandler.Unshare)
			manage.GET("/users", driveHandler.Users)
			manage.GET("/groups", driveHandler.ShareGroups)
			// Корзина: удалённое можно восстановить или удалить навсегда.
			manage.GET("/trash", driveHandler.Trash)
			manage.POST("/trash/restore", driveHandler.Restore)
			manage.POST("/trash/purge", driveHandler.Purge)
			manage.DELETE("/trash", driveHandler.EmptyTrash)
		}
	}

	return r
}

func registerFunnelsRoutes(group *gin.RouterGroup, funnelHandler *handlers.FunnelHandler) {
	group.GET("", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), funnelHandler.List)
	// Отделы для формы воронки и маршрут входящих в колл-центр (замечания 13.11.2026).
	group.GET("/departments", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), funnelHandler.Departments)
	group.GET("/inbound-routing", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), funnelHandler.InboundRouting)
	group.PUT("/inbound-routing", middleware.RequirePermission(authz.ActionFunnelsUpdate, "funnel"), funnelHandler.SetInboundRouting)
	group.GET("/:id", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), funnelHandler.GetByID)
	group.POST("", middleware.RequirePermission(authz.ActionFunnelsCreate, "funnel"), funnelHandler.Create)
	group.PATCH("/reorder", middleware.RequirePermission(authz.ActionFunnelsReorder, "funnel"), funnelHandler.Reorder)
	group.PATCH("/:id", middleware.RequirePermission(authz.ActionFunnelsUpdate, "funnel"), funnelHandler.Update)
	group.DELETE("/:id", middleware.RequirePermission(authz.ActionFunnelsDelete, "funnel"), funnelHandler.Delete)
}

// registerFunnelStagesRoutes registers /:id/stages, /:id/stages/reorder and
// /:id/board under a funnels group (kanban board + stage list/create/reorder).
func registerFunnelStagesRoutes(group *gin.RouterGroup, h *handlers.FunnelStageHandler) {
	group.GET("/:id/stages", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), h.ListStages)
	group.POST("/:id/stages", middleware.RequirePermission(authz.ActionFunnelsUpdate, "funnel"), h.CreateStage)
	group.PATCH("/:id/stages/reorder", middleware.RequirePermission(authz.ActionFunnelsReorder, "funnel"), h.ReorderStages)
	group.GET("/:id/board", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), h.Board)
	group.GET("/:id/board/ws", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), h.BoardStream)
}

// registerStagesRoutes registers top-level /stages/:id endpoints for updating,
// deleting and duplicating individual funnel stages.
func registerStagesRoutes(group *gin.RouterGroup, h *handlers.FunnelStageHandler) {
	group.PATCH("/:id", middleware.RequirePermission(authz.ActionFunnelsUpdate, "funnel"), h.UpdateStage)
	group.DELETE("/:id", middleware.RequirePermission(authz.ActionFunnelsDelete, "funnel"), h.DeleteStage)
	group.POST("/:id/duplicate", middleware.RequirePermission(authz.ActionFunnelsCreate, "funnel"), h.DuplicateStage)
}

// registerFunnelTransitionRulesRoutes registers CRUD endpoints for admin-configured
// automatic cross-funnel transition rules.
func registerFunnelTransitionRulesRoutes(group *gin.RouterGroup, h *handlers.FunnelTransitionRuleHandler) {
	group.GET("", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), h.List)
	group.GET("/:id", middleware.RequirePermission(authz.ActionFunnelsView, "funnel"), h.Get)
	group.POST("", middleware.RequirePermission(authz.ActionFunnelsCreate, "funnel"), h.Create)
	group.PUT("/:id", middleware.RequirePermission(authz.ActionFunnelsUpdate, "funnel"), h.Update)
	group.DELETE("/:id", middleware.RequirePermission(authz.ActionFunnelsDelete, "funnel"), h.Delete)
	group.PATCH("/:id/toggle", middleware.RequirePermission(authz.ActionFunnelsUpdate, "funnel"), h.ToggleActive)
}
