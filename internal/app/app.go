package app

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"turcompany/internal/docx"
	binotelclient "turcompany/internal/integrations/binotel"
	"turcompany/internal/integrations/meta"
	wazzupintegration "turcompany/internal/integrations/wazzup"
	"turcompany/internal/xlsx"

	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"

	"turcompany/internal/audit"
	"turcompany/internal/config"
	"turcompany/internal/handlers"
	"turcompany/internal/mailclient"
	"turcompany/internal/middleware"
	"turcompany/internal/pdf"
	"turcompany/internal/realtime"
	"turcompany/internal/repositories"
	"turcompany/internal/routes"
	"turcompany/internal/services"
	"turcompany/internal/storage"
	"turcompany/internal/utils"
)

// storageS3Config is a local alias to avoid import cycle.
type storageS3Config = storage.S3Config

func storageNew(localRoot string, s3 storageS3Config) (storage.Storage, error) {
	return storage.New(localRoot, s3)
}

func Run() {
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("[BOOT] failed to load config: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("[BOOT] invalid config: %v", err)
	}
	log.Printf("[BOOT] build.commit=%s build.time=%s", BuildCommit, BuildTime)
	log.Printf("[BOOT] starting backend...")
	log.Printf("[BOOT] config: server.port=%d, telegram.enable=%v", cfg.Server.Port, cfg.Telegram.Enable)
	if cfg.Telegram.WebhookURL != "" {
		log.Printf("[BOOT] config: telegram.webhook_url=%s", cfg.Telegram.WebhookURL)
	} else {
		log.Printf("[BOOT] config: telegram.webhook_url is empty")
	}
	log.Printf("[BOOT] config: db=%s", utils.MaskDSN(cfg.Database.DSN))
	// timezone for signing flow and debug output
	var serverTZ *time.Location
	if tz := strings.TrimSpace(cfg.Server.TZ); tz != "" {
		if l, err := time.LoadLocation(tz); err != nil {
			log.Printf("[BOOT] invalid server.TZ=%q: %v — fallback to UTC", tz, err)
			serverTZ = time.UTC
		} else {
			serverTZ = l
		}
	} else {
		serverTZ = time.UTC
	}
	log.Printf("[BOOT] server timezone set to: %s", serverTZ.String())
	nowProvider := func() time.Time { return time.Now().UTC() }

	cfg.Files.RootDir = filepath.Clean(cfg.Files.RootDir)
	log.Printf("[BOOT] config: files.root_dir=%s", cfg.Files.RootDir)
	log.Printf("[BOOT] config: templates docx=%s xlsx=%s txt=%s", cfg.Templates.DocxDir, cfg.Templates.XlsxDir, cfg.Templates.TxtDir)
	log.Printf("[BOOT] config: libreoffice.enable=%v binary=%s", cfg.LibreOffice.Enable, cfg.LibreOffice.Binary)

	// === Storage (S3 or local) ===
	fileStore, err := storageNew(cfg.Files.RootDir, storageS3Config{
		Enabled:   cfg.S3.Enabled,
		Endpoint:  cfg.S3.Endpoint,
		Region:    cfg.S3.Region,
		Bucket:    cfg.S3.Bucket,
		AccessKey: cfg.S3.AccessKey,
		SecretKey: cfg.S3.SecretKey,
		UseSSL:    cfg.S3.UseSSL,
		Prefix:    cfg.S3.Prefix,
	})
	if err != nil {
		log.Fatalf("[BOOT] failed to init storage: %v", err)
	}
	if cfg.S3.Enabled {
		log.Printf("[BOOT] storage: S3 endpoint=%s bucket=%s prefix=%q", cfg.S3.Endpoint, cfg.S3.Bucket, cfg.S3.Prefix)
		if cfg.S3.Prefix == "" {
			log.Printf("[BOOT] WARNING: S3_PREFIX не задан — файлы пишутся в корень бакета. " +
				"Если бакет общий для нескольких компаний, их файлы будут перезаписывать друг друга " +
				"(ключи строятся из номеров в базе). Задайте код компании и перенесите файлы: go run ./cmd/s3-company-prefix")
		}
	} else {
		log.Printf("[BOOT] storage: local root=%s", cfg.Files.RootDir)
	}
	jwtSecret := []byte(cfg.Security.JWTSecret)
	if len(jwtSecret) < 32 {
		if gin.Mode() == gin.ReleaseMode {
			log.Fatalf("[BOOT] JWT secret too short or missing (len=%d). Set security.jwt_secret or JWT_SECRET (min 32 bytes).", len(jwtSecret))
		}
		log.Printf("[BOOT] WARNING: JWT secret too short or missing (len=%d). Using insecure dev secret.", len(jwtSecret))
		jwtSecret = []byte("dev-insecure-jwt-secret-min-32-bytes")
	}
	for _, dir := range []string{
		cfg.Files.RootDir,
		filepath.Join(cfg.Files.RootDir, "pdf"),
		filepath.Join(cfg.Files.RootDir, "docx"),
		filepath.Join(cfg.Files.RootDir, "excel"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Printf("[BOOT] failed to create dir %s: %v", dir, err)
		}
	}

	// === DB ===
	db, err := sql.Open("postgres", cfg.Database.DSN)
	if err != nil {
		log.Fatal("[BOOT] Ошибка подключения к БД: ", err)
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(30 * time.Minute)

	{
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			log.Fatal("[BOOT] БД недоступна: ", err)
		}
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("[BOOT] Ошибка закрытия БД: %v", err)
		}
	}()

	// === Repos ===
	roleRepo := repositories.NewRoleRepository(db)
	permissionRepo := repositories.NewPermissionRepository(db)
	funnelRepo := repositories.NewFunnelRepository(db)
	funnelStageRepo := repositories.NewFunnelStageRepository(db)
	funnelTransitionRuleRepo := repositories.NewFunnelTransitionRuleRepository(db)
	userRepo := repositories.NewUserRepository(db)
	branchRepo := repositories.NewBranchRepository(db)
	orgRepo := repositories.NewOrganizationRepository(db)
	leadRepo := repositories.NewLeadRepository(db)
	dealRepo := repositories.NewDealRepository(db)
	clientRepo := repositories.NewClientRepository(db)
	clientFileRepo := repositories.NewClientFileRepository(db)
	documentRepo := repositories.NewDocumentRepository(db)
	taskRepo := repositories.NewTaskRepository(db)
	verifRepo := repositories.NewUserVerificationRepository(db)
	userApprovalRepo := repositories.NewUserApprovalRepository(db)
	teleLinkRepo := repositories.NewTelegramLinkRepository(db)
	chatRepo := repositories.NewChatRepository(db)
	passwordResetRepo := repositories.NewPasswordResetRepository(db)
	signSessionRepo := repositories.NewSignSessionRepository(db)
	signatureConfirmRepo := repositories.NewSignatureConfirmationRepository(db)
	publicDocLinkRepo := repositories.NewPublicDocumentLinkRepository(db)
	wazzupRepo := repositories.NewWazzupRepository(db)
	telephonyRepo := repositories.NewTelephonyRepository(db)

	// === Services (общие) ===
	accessTokenTTL := readDurationEnv("ACCESS_TOKEN_TTL", 2*time.Hour)
	log.Printf("[BOOT] auth.access_token_ttl=%s (env ACCESS_TOKEN_TTL)", accessTokenTTL)
	authService := services.NewAuthService(jwtSecret, nil, accessTokenTTL, 30*24*time.Hour, nil)
	emailService := services.NewEmailService(
		cfg.Email.SMTPHost,
		cfg.Email.SMTPPort,
		cfg.Email.SMTPUser,
		cfg.Email.SMTPPassword,
		cfg.Email.FromEmail,
		cfg.Email.FromName,
	)
	smsSender := services.NewMobizonSMSClient(services.MobizonSMSConfig{
		Enabled: cfg.Mobizon.Enabled,
		APIKey:  cfg.Mobizon.APIKey,
		BaseURL: cfg.Mobizon.BaseURL,
		From:    cfg.Mobizon.From,
		Timeout: time.Duration(cfg.Mobizon.TimeoutSeconds) * time.Second,
		Retries: cfg.Mobizon.Retries,
		DryRun:  cfg.Mobizon.DryRun,
	})
	log.Printf(
		"[BOOT] config: mobizon.enabled=%v api_url=%s from_set=%v api_key_set=%v timeout_s=%d retries=%d dry_run=%v",
		cfg.Mobizon.Enabled,
		cfg.Mobizon.BaseURL,
		strings.TrimSpace(cfg.Mobizon.From) != "",
		strings.TrimSpace(cfg.Mobizon.APIKey) != "",
		cfg.Mobizon.TimeoutSeconds,
		cfg.Mobizon.Retries,
		cfg.Mobizon.DryRun,
	)

	var (
		tgSvc               *services.TelegramService
		integrationsHandler *handlers.IntegrationsHandler
		wazzupHandler       *handlers.WazzupHandler
		// Отправка файлов из хранилища в мессенджер — nil, если Wazzup выключен.
		driveMessenger services.DriveMessenger
	)

	// Telephony (always initialized — webhook secret may be empty in dev)
	telephonySvc := services.NewTelephonyService(telephonyRepo, userRepo, cfg.Binotel.WebhookSecret)
	if cfg.Binotel.APIKey != "" && cfg.Binotel.APISecret != "" {
		telephonySvc.SetBinotelClient(binotelclient.NewClient(cfg.Binotel.APIKey, cfg.Binotel.APISecret))
		log.Printf("[BOOT] telephony: binotel REST client enabled (outgoing calls + history sync active)")

		// Background poller: pull recent calls from Binotel into telephony_calls
		// so the call history stays populated even without webhooks configured.
		go func(svc *services.TelephonyService) {
			// Initial sync shortly after boot, then every 5 minutes.
			time.Sleep(20 * time.Second)
			for {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				if n, err := svc.SyncRecentCalls(ctx, time.Time{}); err != nil {
					log.Printf("[telephony] background sync error: %v", err)
				} else if n > 0 {
					log.Printf("[telephony] background sync processed %d calls", n)
				}
				cancel()
				time.Sleep(5 * time.Minute)
			}
		}(telephonySvc)
	} else {
		log.Printf("[BOOT] telephony: binotel REST client disabled (BINOTEL_API_KEY/BINOTEL_API_SECRET not set)")
	}
	telephonyHandler := handlers.NewTelephonyHandler(telephonySvc)
	log.Printf("[BOOT] telephony: binotel webhook_secret_set=%v", strings.TrimSpace(cfg.Binotel.WebhookSecret) != "")

	// Telegram
	if cfg.Telegram.Enable && cfg.Telegram.BotToken != "" {
		log.Printf("[BOOT] Telegram enabled: true (token len=%d)", len(cfg.Telegram.BotToken))
		tgSvc = services.NewTelegramService(cfg.Telegram.BotToken, teleLinkRepo, userRepo, nil, cfg.Frontend.Host)

		if cfg.Telegram.WebhookURL != "" {
			log.Printf("[BOOT] setting Telegram webhook -> %s", cfg.Telegram.WebhookURL)
			if err := tgSvc.SetWebhook(cfg.Telegram.WebhookURL); err != nil {
				log.Printf("[BOOT] Telegram setWebhook error: %v", err)
			} else {
				log.Printf("[BOOT] Telegram setWebhook OK")
			}
		} else {
			log.Printf("[BOOT] Telegram webhook URL is empty — webhook will NOT be set")
		}
	} else {
		log.Printf("[BOOT] Telegram disabled or token is empty — integrations handler will be nil")
	}

	orgService := services.NewOrganizationService(orgRepo)

	roleService := services.NewRoleService(roleRepo)
	permissionService := services.NewPermissionService(permissionRepo)
	funnelService := services.NewFunnelService(funnelRepo, permissionRepo)
	funnelStageService := services.NewFunnelStageService(funnelStageRepo, funnelRepo, permissionRepo)
	funnelTransitionRuleSvc := services.NewFunnelTransitionRuleService(funnelTransitionRuleRepo, funnelStageRepo)
	funnelStageService.SetUserRepo(userRepo)
	userService := services.NewUserService(userRepo, emailService, authService)
	branchService := services.NewBranchService(branchRepo)
	clientService := services.NewClientService(clientRepo, clientFileRepo)
	clientService.SetUserRepo(userRepo)
	clientFilesService := services.NewClientFilesService(cfg.Files.RootDir, clientService, clientFileRepo, fileStore)
	leadService := services.NewLeadService(leadRepo, dealRepo, clientRepo, userRepo)
	leadService.SetStageRepo(funnelStageRepo)
	leadService.SetTransitionRuleRepo(funnelTransitionRuleRepo)
	// Real-time доска: хаб рассылает подписчикам сигнал «воронка изменилась».
	boardHub := realtime.NewBoardHub()
	go boardHub.Run()
	defer boardHub.Stop()
	leadService.SetBoardNotifier(boardHub)
	// Заблокировали/сняли подтверждение/удалили сотрудника — его лиды остаются
	// на этапах без ответственного, их забирают коллеги филиала.
	if us, ok := userService.(interface{ SetLeadReleaser(services.LeadReleaser) }); ok {
		us.SetLeadReleaser(leadService)
	}
	// Enforce client/lead ownership on the telephony call-history endpoints
	// (GET /clients/:id/calls, GET /leads/:id/calls) using the canonical scope checks.
	telephonySvc.SetAccessCheckers(clientService, leadService)
	// AuditService is wired after auditSvc is created below — see telephonySvc.SetAuditService call.
	dealService := services.NewDealService(dealRepo, clientRepo)
	dealService.SetScopeDeps(leadRepo, userRepo)
	dealService.SetStageRepo(funnelStageRepo)
	dealService.SetTransitionRuleRepo(funnelTransitionRuleRepo)
	dealService.SetBoardNotifier(boardHub)
	// Сделки уволенного сотрудника — так же, как его лиды: без ответственного.
	if us, ok := userService.(interface{ SetDealReleaser(services.DealReleaser) }); ok {
		us.SetDealReleaser(dealService)
	}
	chatService := services.NewChatService(chatRepo, cfg.Files.RootDir, userRepo, fileStore)
	// Мессенджер во внутреннем чате и статус «в сети» по активности (02.12.2026).
	chatMessengerRepo := repositories.NewChatMessengerRepository(db)
	chatService.SetMessengerRepository(chatMessengerRepo)
	middleware.SetPresenceToucher(func(userID int) { _ = chatMessengerRepo.TouchPresence(userID) })
	passwordResetService := services.NewPasswordResetService(userRepo, passwordResetRepo, emailService, smsSender, authService, cfg.Frontend.Host)

	pdfGen := pdf.NewDocumentGenerator(cfg.Files.RootDir, cfg.Templates.TxtDir, "assets/fonts/DejaVuSans.ttf")

	docxGen := docx.NewDocxGenerator(
		cfg.Files.RootDir,
		cfg.Templates.DocxDir,
		cfg.LibreOffice.Enable,
		cfg.LibreOffice.Binary,
	)

	// Шаблоны документов клиентов из настроек (замечания 13.12.2026): бланки в
	// хранилище, для генерации — в каталоге files (assets в образе только для чтения).
	docxGen.UploadedTemplatesDir = filepath.Join(cfg.Files.RootDir, "templates", "clients")
	clientTemplates := services.NewClientTemplateLibrary(db, fileStore, docxGen.UploadedTemplatesDir)
	if err := clientTemplates.Load(context.Background()); err != nil {
		log.Printf("[BOOT] client templates: %v", err)
	}

	excelGen := xlsx.NewExcelGenerator(cfg.Files.RootDir, cfg.Templates.XlsxDir, cfg.LibreOffice.Enable, cfg.LibreOffice.Binary)
	docxGen.SetStrictPlaceholders(cfg.Documents.StrictPlaceholders)
	excelGen.SetStrictPlaceholders(cfg.Documents.StrictPlaceholders)

	documentService := services.NewDocumentService(
		documentRepo,
		leadRepo,
		dealRepo,
		clientRepo,
		"placeholder-secret",
		cfg.Files.RootDir,
		pdfGen,
		docxGen,
		excelGen,
	)
	documentService.SetUserRepo(userRepo)
	documentService.SetTimeProvider(nowProvider, serverTZ)
	documentService.SetStore(fileStore)
	// раскладка шаблонов по отделам (миграция 071): отдел видит свои шаблоны
	documentService.SetTemplateDeptRepo(repositories.NewDocumentTemplateDepartmentRepository(db))

	clientAvatarHandler := handlers.NewClientAvatarHandler(clientService, clientRepo, cfg.Files.RootDir, fileStore)
	clientDocsHandler := handlers.NewClientDocumentsHandler(documentService, clientRepo, documentRepo)

	documentVersionRepo := repositories.NewDocumentVersionRepository(db)
	docVersionHandler := handlers.NewDocumentVersionHandler(documentRepo, documentVersionRepo, documentService, cfg.Files.RootDir, fileStore)

	taskService := services.NewTaskService(taskRepo, userRepo, tgSvc)
	if tgSvc != nil {
		tgSvc.SetTaskService(taskService)
	}

	signDelivery := services.NewDisabledSignDelivery()
	signSessionService := services.NewSignSessionService(
		signSessionRepo,
		documentService,
		signDelivery,
		services.SignSessionConfig{
			SignBaseURL: cfg.SignBaseURL,
			SessionTTL:  time.Duration(cfg.SignSessionTTLMinutes) * time.Minute,
			ServerTZ:    serverTZ,
		},
		nowProvider,
	)
	signConfirmService := services.NewDocumentSigningConfirmationService(
		signatureConfirmRepo,
		userRepo,
		documentRepo,
		documentService,
		emailService,
		tgSvc,
		services.DocumentSigningConfirmationConfig{
			ConfirmPolicy:      cfg.SignConfirmPolicy,
			EmailVerifyBaseURL: cfg.SignEmailVerifyBaseURL,
			SMSVerifyBaseURL:   cfg.SignSMSVerifyBaseURL,
			EmailTokenPepper:   cfg.SignEmailTokenPepper,
			EmailTTL:           time.Duration(cfg.SignEmailTTLMinutes) * time.Minute,
			SMSTTL:             time.Duration(cfg.SignSMSTTLMinutes) * time.Minute,
			FilesRoot:          cfg.Files.RootDir,
			ServerTZ:           serverTZ,
		},
		nowProvider,
	)
	signConfirmService.SetSMSSender(smsSender)
	// то же хранилище, что у документов: иначе на S3-деплое предпросмотр и
	// подтверждение подписи не находят сгенерированный PDF
	signConfirmService.SetStore(fileStore)
	if gin.Mode() != gin.ReleaseMode {
		signConfirmService.EnableDebug(os.Getenv("DEBUG_KEY"))
	}
	publicSignService := services.NewPublicDocumentSigningService(
		publicDocLinkRepo,
		documentService,
		documentRepo,
		services.PublicDocumentSigningConfig{
			BaseURL:     cfg.PublicBaseURL,
			TokenPepper: cfg.SignPublicTokenPepper,
			TTLMinutes:  cfg.SignEmailTTLMinutes,
			ServerTZ:    serverTZ,
			UploadsDir:  cfg.Files.RootDir,
		},
		nowProvider,
	)
	userVerificationService := services.NewUserVerificationService(
		verifRepo,
		userService,
		emailService,
		nil,
	)
	userVerificationService.SetSMSSender(smsSender)

	// Reports
	reportService := services.NewReportService(leadRepo, dealRepo, userRepo)

	chatHub := realtime.NewChatHub(chatRepo)
	go chatHub.Run()
	defer chatHub.Stop()

	// === Handlers ===
	authHandler := handlers.NewAuthHandler(userService, authService, passwordResetService)
	authHandler.SetCaptcha(services.NewCaptchaService())
	roleHandler := handlers.NewRoleHandler(roleService)
	permissionHandler := handlers.NewPermissionHandler(permissionService)
	funnelHandler := handlers.NewFunnelHandler(funnelService)
	funnelHandler.SetCRMSettings(repositories.NewCRMSettingsRepository(db))
	funnelStageHandler := handlers.NewFunnelStageHandler(funnelStageService)
	funnelStageHandler.SetBoardHub(boardHub)
	funnelTransitionRuleHandler := handlers.NewFunnelTransitionRuleHandler(funnelTransitionRuleSvc)
	userHandler := handlers.NewUserHandler(userService, branchService, userVerificationService, fileStore, cfg.Files.RootDir)
	branchHandler := handlers.NewBranchHandler(branchService, userService)
	clientHandler := handlers.NewClientHandler(clientService)
	clientFilesHandler := handlers.NewClientFilesHandler(clientFilesService, fileStore)
	clientProfileHandler := handlers.NewClientProfileHandler(clientService)
	leadHandler := handlers.NewLeadHandler(leadService)
	dealHandler := handlers.NewDealHandler(dealService)
	documentHandler := handlers.NewDocumentHandler(documentService, fileStore)
	chatHandler := handlers.NewChatHandler(chatService, chatHub)
	signConfirmHandler := handlers.NewDocumentSigningConfirmationHandler(
		signConfirmService,
		documentService,
		signSessionService,
		cfg.SignEmailVerifyBaseURL,
	)
	telegramSignHandler := handlers.NewTelegramSignWebhookHandler(tgSvc, signConfirmService)

	// Автоархив задач (ТЗ «доработки CRM КУБ», п.11): выполненные, отменённые и
	// просроченные задачи уходят в архив. Сразу после старта и каждые 10 минут.
	go func(svc services.TaskService) {
		time.Sleep(30 * time.Second)
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			if n, err := svc.AutoArchive(ctx); err != nil {
				log.Printf("[task][auto-archive] error: %v", err)
			} else if n > 0 {
				log.Printf("[task][auto-archive] archived %d tasks", n)
			}
			cancel()
			time.Sleep(10 * time.Minute)
		}
	}(taskService)
	taskHandler := handlers.NewTaskHandler(taskService, tgSvc, userRepo)

	verifyHandler := handlers.NewVerifyHandler(userVerificationService)
	signHandler := handlers.NewSignSessionHandler(signSessionService)
	publicSignHandler := handlers.NewPublicDocumentSigningHandler(publicSignService)
	docPublicLinkHandler := handlers.NewDocumentPublicLinkHandler(publicSignService)
	publicSigningUIHandler, err := handlers.NewPublicSigningUIHandler()
	if err != nil {
		log.Fatalf("[BOOT] failed to init public signing ui handler: %v", err)
	}
	reportHandler := handlers.NewReportHandler(reportService)
	managerReportHandler := handlers.NewManagerReportHandler(repositories.NewManagerReportRepository(db))
	orgHandler := handlers.NewOrganizationHandler(orgService)
	signHistoryHandler := handlers.NewDocumentSignHistoryHandler(documentService, signSessionRepo, signatureConfirmRepo)
	if cfg.Wazzup.Enable {
		wazzupTimeout := time.Duration(cfg.Wazzup.RequestTimeoutSec) * time.Second
		wazzupRetryDelay := time.Duration(cfg.Wazzup.RetryDelayMS) * time.Millisecond
		// White Label: партнёрские доступы к дочернему аккаунту. Нужны и для
		// iframe добавления каналов, и как поставщик токенов для драйвера partner.
		wlClient := wazzupintegration.NewWhiteLabelClient(wazzupintegration.WhiteLabelConfig{
			BaseURL:   cfg.Wazzup.WLBaseURL,
			Email:     cfg.Wazzup.WLEmail,
			Password:  cfg.Wazzup.WLPassword,
			ClientID:  cfg.Wazzup.WLClientID,
			AccountID: cfg.Wazzup.WLAccountID,
			Scope:     cfg.Wazzup.WLScope,
			APIKey:    cfg.Wazzup.WLAPIKey,
		}, wazzupTimeout)

		// Аккаунты Wazzup работают одновременно:
		//   main  — основной, User API по статическому WAZZUP_API_TOKEN;
		//   child — дочерний White Label, Tech Partner API по доступам WAZZUP_WL_*.
		// Каждый регистрируется, если для него заданы доступы.
		var mainClient wazzupintegration.Client
		if strings.TrimSpace(cfg.Wazzup.APIToken) != "" {
			mainClient = wazzupintegration.NewHTTPClient(
				cfg.Wazzup.APIBaseURL,
				wazzupTimeout,
				cfg.Wazzup.RetryCount,
				wazzupRetryDelay,
			)
		}
		wazzupService := wazzupintegration.NewService(
			wazzupRepo,
			mainClient,
			cfg.Wazzup.APIToken,
			cfg.Wazzup.ChannelID,
			cfg.Wazzup.WebhookVerifyToken,
			cfg.Wazzup.WebhookBaseURL,
		)
		if wlClient.Configured() {
			wazzupService.RegisterAccount(wazzupintegration.AccountConfig{
				Name:  wazzupintegration.AccountChild,
				Title: "Дочерний аккаунт",
				Client: wazzupintegration.NewPartnerClient(
					cfg.Wazzup.WLBaseURL,
					wlClient,
					wazzupTimeout,
					cfg.Wazzup.RetryCount,
					wazzupRetryDelay,
				),
				Partner: true,
			})
		}

		// Подключение, созданное до появления аккаунтов, закрепляется за тем
		// аккаунтом, который работал до обновления (его выбирал WAZZUP_DRIVER):
		// те же каналы, филиалы и webhook-токен — ничего не нужно настраивать
		// заново. Второй аккаунт подключается кнопкой в настройках каналов.
		legacyAccount := wazzupintegration.AccountMain
		if cfg.Wazzup.IsPartnerDriver() && wlClient.Configured() {
			legacyAccount = wazzupintegration.AccountChild
		}
		if adoptedID, err := wazzupService.AdoptLegacy(context.Background(), legacyAccount); err != nil {
			log.Printf("[BOOT] Wazzup: не удалось закрепить прежнее подключение за аккаунтом %s: %v", legacyAccount, err)
		} else if adoptedID > 0 {
			log.Printf("[BOOT] Wazzup: прежнее подключение id=%d закреплено за аккаунтом %s", adoptedID, legacyAccount)
		}

		// Контакты переписок со ссылкой на лид (кнопка в шапке чата Wazzup) и
		// ответственным = ответственный за лид. Выгружаются в фоне при старте.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			wazzupService.SyncLeadContacts(ctx)
		}()

		wazzupHandler = handlers.NewWazzupHandlerWithRepo(wazzupService, wazzupRepo)
		wazzupHandler.SetChannelBranchesRepo(repositories.NewChannelBranchesRepository(db))
		// Взяли/передали лид — его переписка в Wazzup переходит новому ответственному.
		leadService.SetChatOwnerSync(wazzupService)
		driveMessenger = wazzupService
		// Встроенный iframe добавления каналов (если заданы доступы).
		wazzupHandler.SetWhiteLabel(wlClient)
		// Вход через Facebook для подключения Instagram к дочернему аккаунту.
		// Ключи приложения Meta администратор вводит в CRM (meta_app_settings);
		// ключи из конфига — запасной путь.
		wazzupHandler.SetMeta(repositories.NewMetaSettingsRepository(db), meta.Config{
			AppID:        cfg.Meta.AppID,
			AppSecret:    cfg.Meta.AppSecret,
			GraphVersion: cfg.Meta.GraphVersion,
			Scopes:       cfg.Meta.Scopes,
			RedirectURL:  cfg.Meta.RedirectURL,
		}, wazzupTimeout)
		log.Printf("[BOOT] Meta (Instagram login) redirect=%s", cfg.Meta.RedirectURL)
		// Ссылка на CRM из карточки контакта в Wazzup («Написать первым»).
		wazzupService.SetCRMBaseURL(cfg.PublicBaseURL)
		log.Printf("[BOOT] Wazzup integration enabled accounts: main=%t child=%t timeout_s=%d retries=%d wl_account_id=%s",
			mainClient != nil, wlClient.Configured(), cfg.Wazzup.RequestTimeoutSec, cfg.Wazzup.RetryCount, cfg.Wazzup.WLAccountID)
	} else {
		log.Printf("[BOOT] Wazzup integration disabled")
	}

	if tgSvc != nil {
		integrationsHandler = handlers.NewIntegrationsHandler(tgSvc, teleLinkRepo, userRepo, taskService)
		integrationsHandler.DBDSNMasked = utils.MaskDSN(cfg.Database.DSN)
		integrationsHandler.FrontendHost = cfg.Frontend.Host
		integrationsHandler.Env = os.Getenv("GIN_MODE")
		if integrationsHandler.Env == "" {
			integrationsHandler.Env = "dev"
		}
		if os.Getenv("CONFIG_PATH") != "" {
			integrationsHandler.ConfigSource = "env"
		} else {
			integrationsHandler.ConfigSource = "file"
		}
	}

	// === Gin ===
	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery(), corsMiddleware(cfg))

	auditRepo := repositories.NewAuditRepository(db)
	if ok, err := auditRepo.AuditTableExists(context.Background()); err != nil {
		log.Printf("[BOOT] audit schema check failed: %v", err)
	} else if !ok {
		log.Printf("[BOOT] audit schema check: audit_logs table is missing; apply latest migrations")
	}
	auditSvc := services.NewAuditService(auditRepo)
	telephonySvc.SetAuditService(auditSvc)
	router.Use(audit.AuditMiddleware(auditSvc))
	// Журнал событий Ленты (миграция 118): проставляет автора событиям.
	activityHandler := handlers.NewActivityHandler(db)
	router.Use(activityHandler.ClaimActor())
	feedHandler := handlers.NewFeedHandler(auditSvc)

	approvalSvc := services.NewUserApprovalService(userApprovalRepo, userService, authService, auditSvc)
	approvalHandler := handlers.NewUserApprovalHandler(approvalSvc)
	userHandler.SetApprovalService(approvalSvc)

	feedEventRepo := repositories.NewFeedEventRepository(db)
	feedEventSvc := services.NewFeedEventService(feedEventRepo, userRepo, clientService, leadService, dealService, documentService, signConfirmService)
	// Уведомления в Ленту из документного сервиса (напр. «на проверку» от МОП).
	documentService.SetFeedNotifier(feedEventSvc)
	feedEventHandler := handlers.NewFeedEventHandler(feedEventSvc)

	// === Routes ===
	log.Printf("[BOOT] mounting routes...")
	// === Хранилище файлов ===
	// Содержимое уходит в тот же fileStore, что и остальные файлы системы: при
	// s3.enabled=true — в бакет S3, локальный диск только для разработки.
	driveMaxUpload := int64(cfg.Drive.MaxUploadMB) << 20
	// Адрес API из интернета — по нему мессенджер скачивает отправленные файлы.
	drivePublicAPI := strings.TrimSpace(os.Getenv("API_PUBLIC_URL"))
	if drivePublicAPI == "" {
		drivePublicAPI = cfg.Wazzup.WebhookBaseURL
	}
	driveService := services.NewDriveService(repositories.NewDriveRepository(db), fileStore, services.DriveConfig{
		MaxUploadBytes: driveMaxUpload,
		LinkSecret:     services.DriveLinkSecret(jwtSecret),
		OfficeEnabled:  cfg.LibreOffice.Enable,
		OfficeBinary:   cfg.LibreOffice.Binary,
		PublicAPIURL:   drivePublicAPI,
		// Куски загрузки частями — на смонтированный диск, а не в /tmp контейнера.
		TempDir: filepath.Join(cfg.Files.RootDir, "drive-uploads"),
	})
	driveService.SetExtrasRepo(repositories.NewDriveExtrasRepository(db))
	// «Отправить» из хранилища: мессенджер CRM (если Wazzup подключён) и почта.
	if driveMessenger != nil {
		driveService.SetMessenger(driveMessenger)
	}
	if mailer, ok := emailService.(services.DriveMailer); ok {
		driveService.SetMailer(mailer)
	}
	// Удаление сотрудником — в Ленту; отклонение там восстанавливает удалённое.
	driveService.SetNotifier(feedEventSvc)
	feedEventSvc.SetDriveRestorer(driveService)
	feedEventSvc.SetClientEditApplier(handlers.NewClientEditApplier(clientService))
	driveHandler := handlers.NewDriveHandler(driveService)
	driveBackend := "local"
	if cfg.S3.Enabled {
		driveBackend = "s3 bucket=" + cfg.S3.Bucket
		if cfg.S3.Prefix != "" {
			driveBackend += " prefix=" + cfg.S3.Prefix
		}
	}
	log.Printf("[BOOT] drive: storage=%s max_upload_mb=%d office_preview=%v",
		driveBackend, driveService.MaxUploadBytes()>>20, cfg.LibreOffice.Enable)

	// Интеграция сайта kubvisa.kz (07.12.2026): API сайта по ключу доступа —
	// до SetupRoutes, чтобы не попасть под вход по JWT; события — вебхуком.
	siteRepo := repositories.NewSiteIntegrationRepository(db)
	feedEventSvc.SetSiteAnketa(siteRepo)
	siteDispatcher := services.NewSiteWebhookDispatcher(siteRepo)
	go siteDispatcher.Run(context.Background())
	var siteNotify func(chatID int64, text string) error
	if tgSvc != nil {
		siteNotify = tgSvc.SendMessage
	}
	siteHandler := handlers.NewSiteIntegrationHandler(siteRepo, clientService, siteDispatcher, siteNotify,
		cfg.Frontend.Host, strings.TrimSpace(os.Getenv("API_PUBLIC_URL")))
	routes.RegisterSitePublicRoutes(router, siteHandler)

	routes.SetupRoutes(
		router,
		userHandler,
		branchHandler,
		clientHandler,
		clientFilesHandler,
		clientProfileHandler,
		clientAvatarHandler,
		clientDocsHandler,
		roleHandler,
		leadHandler,
		dealHandler,
		authHandler,
		documentHandler,
		taskHandler,
		signHandler,
		signConfirmHandler,
		telegramSignHandler,
		reportHandler,
		managerReportHandler,
		permissionHandler,
		funnelHandler,
		funnelStageHandler,
		funnelTransitionRuleHandler,
		verifyHandler,
		integrationsHandler,
		chatHandler,
		publicSignHandler,
		docPublicLinkHandler,
		publicSigningUIHandler,
		wazzupHandler,
		telephonyHandler,
		orgHandler,
		signHistoryHandler,
		docVersionHandler,
		feedHandler,
		approvalHandler,
		feedEventHandler,
		driveHandler,
		// Проверка актуального состояния учётки на каждом запросе: блокировка
		// и статус «Не подтверждён» должны отсекать доступ сразу, а не после
		// истечения access-токена (обратная связь заказчика 17.09.2026).
		// Роль — тоже из БД: смена роли действует сразу, без повторного входа.
		middleware.NewAuthMiddlewareWithState(jwtSecret, userRepo.(interface {
			GetAccountState(id int) (bool, bool, int, error)
		}).GetAccountState),
	)
	// Разделы ТЗ «доработки CRM КУБ» (ноябрь 2026) — после SetupRoutes, чтобы
	// получить authMiddleware и ReadOnlyGuard.
	calendarRepo := repositories.NewCalendarRepository(db)
	employeeService := services.NewEmployeeService(
		repositories.NewEmployeeRepository(db), fileStore, cfg.Files.RootDir, signConfirmService,
		cfg.LibreOffice.Enable, cfg.LibreOffice.Binary)
	// встроенные кадровые шаблоны лежат рядом с клиентскими: assets/templates/hr
	employeeService.SetBuiltinTemplatesDir(filepath.Join(filepath.Dir(cfg.Templates.DocxDir), "hr"))
	routes.RegisterExtraRoutes(router, routes.ExtraHandlers{
		Mail:      newMailHandler(db, jwtSecret),
		Analytics: handlers.NewAnalyticsHandler(repositories.NewAnalyticsRepository(db)),
		Site:      siteHandler,
		Settings:  handlers.NewSettingsExtrasHandler(db, fileStore, orgService),
		Activity:  activityHandler,
		Templates: handlers.NewClientTemplatesHandler(clientTemplates,
			repositories.NewDocumentTemplateDepartmentRepository(db), cfg.Templates.DocxDir),
		Calendar:  handlers.NewCalendarHandler(services.NewCalendarService(calendarRepo, leadService)),
		Reminders: handlers.NewReminderHandler(services.NewReminderService(repositories.NewReminderRepository(db), calendarRepo)),
		Employees: handlers.NewEmployeeHandler(employeeService),
		LeadBulk:  handlers.NewLeadBulkHandler(leadHandler, funnelHandler, db),
		UserPrefs: handlers.NewUserSettingsHandler(db),
	})
	log.Printf("[BOOT] routes mounted. Starting server...")

	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	log.Printf("[BOOT] HTTP listen on %s", addr)
	if err := router.Run(addr); err != nil {
		log.Fatal("[BOOT] Ошибка запуска сервера: ", err)
	}
}

// newMailHandler — модуль «Почта» (04.12.2026). Пароли от ящиков шифруются
// ключом MAIL_SECRET_KEY; без него — ключом от секрета входа (тогда при его
// смене сотрудникам придётся ввести пароли от почты заново).
func newMailHandler(db *sql.DB, jwtSecret []byte) *handlers.MailHandler {
	secret := strings.TrimSpace(os.Getenv("MAIL_SECRET_KEY"))
	if secret == "" {
		log.Printf("[BOOT] mail: MAIL_SECRET_KEY not set, deriving mailbox password key from JWT secret")
		secret = "mail-box:" + string(jwtSecret)
	}
	box, err := mailclient.NewBox(secret)
	if err != nil {
		log.Fatalf("[BOOT] mail: %v", err)
	}
	svc := services.NewMailService(repositories.NewMailRepository(db), box)
	go svc.RunWorker(context.Background(), readDurationEnv("MAIL_SYNC_INTERVAL", 2*time.Minute))
	return handlers.NewMailHandler(svc)
}

func readDurationEnv(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		log.Printf("[BOOT] invalid %s=%q, fallback=%s", name, raw, fallback)
		return fallback
	}
	return d
}

func corsMiddleware(cfg *config.Config) gin.HandlerFunc {
	allowedOrigins := make(map[string]struct{}, len(cfg.CORS.AllowOrigins))
	for _, origin := range cfg.CORS.AllowOrigins {
		allowedOrigins[origin] = struct{}{}
	}

	return func(c *gin.Context) {
		origin := c.Request.Header.Get("Origin")
		if origin != "" {
			c.Writer.Header().Add("Vary", "Origin")
			if _, ok := allowedOrigins[origin]; ok {
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
			}
		}
		c.Writer.Header().Set("Access-Control-Allow-Methods", cfg.CORS.AllowMethods)
		c.Writer.Header().Set("Access-Control-Allow-Headers", cfg.CORS.AllowHeaders)
		c.Writer.Header().Set("Access-Control-Expose-Headers", cfg.CORS.ExposeHeaders)
		if c.Request.Method == "OPTIONS" {
			if origin != "" {
				if _, ok := allowedOrigins[origin]; !ok {
					c.AbortWithStatus(403)
					return
				}
			}
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	}
}
