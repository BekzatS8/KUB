package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/repositories"
)

var (
	ErrFeedEventNotFound        = errors.New("feed event not found")
	ErrFeedEventAlreadyResolved = errors.New("feed event already resolved")
	// ErrFeedEventStale — автор изменил заявку, пока её рассматривали.
	ErrFeedEventStale = errors.New("feed event was edited by its author")
	// ErrFeedResourceRequired — заявка на правку или удаление без номера записи.
	ErrFeedResourceRequired = errors.New("feed event resource is required")
)

// FeedConflictError — после отправки заявки те же поля изменил кто-то ещё.
type FeedConflictError struct{ Fields []FeedChange }

func (e *FeedConflictError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		now, next := "пусто", "пусто"
		if f.NowText != nil && *f.NowText != "" {
			now = *f.NowText
		}
		if f.NewText != "" {
			next = f.NewText
		}
		parts = append(parts, fmt.Sprintf("%s — сейчас «%s», в заявке «%s»", f.Label, now, next))
	}
	return "после отправки заявки эти данные уже изменили: " + strings.Join(parts, "; ")
}

// feedClientPatcher is the minimal interface the service needs to apply
// an approved client-edit or client-delete request.
type feedClientPatcher interface {
	Patch(id int, updates map[string]any, userID, roleID int) (*models.Client, error)
	Delete(id int, userID, roleID int) error
}

// feedClientEditApplier применяет одобренную правку клиента полной формой
// (тем же кодом, что и прямое сохранение), см. handlers.ClientEditApplier.
type feedClientEditApplier interface {
	ApplyClientEdit(clientID int, payload []byte, reviewerID int) error
	// ClientEditForm — текущая карточка в виде формы, с правами вызывающего.
	ClientEditForm(clientID, userID, roleID int) (map[string]any, error)
}

// feedLeadUpdater / feedDealUpdater are the minimal interfaces needed to apply
// an approved lead/deal edit or delete request (executed with admin credentials).
type feedLeadUpdater interface {
	GetByID(id int, userID, roleID int) (*models.Leads, error)
	Update(lead *models.Leads, userID, roleID int) error
	Delete(id int, userID, roleID int) error
}

type feedDealUpdater interface {
	GetByID(id int, userID, roleID int) (*models.Deals, error)
	Update(deal *models.Deals, userID, roleID int) error
	Delete(id int, userID, roleID int) error
}

// feedDocumentCreator applies an approved ОКК/HR document request. On approval
// it runs with admin credentials so branch/scope checks pass:
//   - CreateDocumentFromClient — для pending_create_document
//   - DeleteDocument — для pending_delete_document (HR не может удалять документы
//     напрямую — заявка уходит админу, который удаляет своими правами).
type feedDocumentCreator interface {
	CreateDocumentFromClient(clientID int, clientType string, dealID int, docType string, userID, roleID int, extra map[string]string) (*models.Document, error)
	DeleteDocument(id int64, userID, roleID int) error
	// Review применяет ревью документа (approve/return) — используется одобрением
	// feed-события pending_review_document правами администратора.
	Review(id int64, action string, userID, roleID int) error
	// GetDocument нужен, чтобы отличить «документа больше нет» и «документ уже
	// проверен» от настоящей ошибки применения заявки.
	GetDocument(id int64, userID, roleID int) (*models.Document, error)
}

// feedCreateDocumentPayload is the JSON shape stored for a
// pending_create_document feed event (mirrors createDocumentFromClient).
type feedCreateDocumentPayload struct {
	ClientID   int               `json:"client_id"`
	ClientType string            `json:"client_type"`
	DealID     int               `json:"deal_id"`
	DocType    string            `json:"doc_type"`
	Extra      map[string]string `json:"extra"`
}

// feedDocumentSender применяет одобренную отправку документа на подпись
// (pending_send_document): на approve документ реально уходит клиенту правами
// администратора.
type feedDocumentSender interface {
	StartSigningForDocument(ctx context.Context, docID int64, channel, manualPhone, manualEmail, signerFullName, signerPosition string, userID, roleID int) error
}

// feedSendDocumentPayload — JSON отправки на подпись, отложенной на одобрение.
type feedSendDocumentPayload struct {
	DocumentID     int64  `json:"document_id"`
	Channel        string `json:"channel"`
	ManualPhone    string `json:"manual_phone"`
	ManualEmail    string `json:"manual_email"`
	SignerFullName string `json:"signer_full_name"`
	SignerPosition string `json:"signer_position"`
}

// feedDriveRestorer возвращает из корзины удалённое сотрудником в хранилище,
// когда администратор отклоняет событие drive_delete.
type feedDriveRestorer interface {
	RestoreFromFeed(ctx context.Context, reviewerID int, payload json.RawMessage) error
}

// feedSiteAnketa — анкета клиента с сайта (pending_site_client): одобрение
// создаёт или дополняет карточку клиента, отклонение — только отмечает анкету.
type feedSiteAnketa interface {
	ApproveSiteAnketa(ctx context.Context, reqID int64) (clientID int, created bool, err error)
	RejectSiteAnketa(ctx context.Context, reqID int64, reason string) error
}

// siteAnketaRequestID — номер заявки сайта из payload события.
func siteAnketaRequestID(payload json.RawMessage) (int64, error) {
	var p struct {
		SiteRequestID int64 `json:"site_request_id"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return 0, err
	}
	if p.SiteRequestID == 0 {
		return 0, errors.New("empty site_request_id in payload")
	}
	return p.SiteRequestID, nil
}

type FeedEventService struct {
	siteAnketa    feedSiteAnketa
	driveRestorer feedDriveRestorer
	repo          *repositories.FeedEventRepository
	userRepo      repositories.UserRepository
	clientPatcher feedClientPatcher
	clientEditor  feedClientEditApplier
	leadUpdater   feedLeadUpdater
	dealUpdater   feedDealUpdater
	docCreator    feedDocumentCreator
	docSender     feedDocumentSender
}

func NewFeedEventService(
	repo *repositories.FeedEventRepository,
	userRepo repositories.UserRepository,
	clientPatcher feedClientPatcher,
	leadUpdater feedLeadUpdater,
	dealUpdater feedDealUpdater,
	docCreator feedDocumentCreator,
	docSender feedDocumentSender,
) *FeedEventService {
	return &FeedEventService{
		repo:          repo,
		userRepo:      userRepo,
		clientPatcher: clientPatcher,
		leadUpdater:   leadUpdater,
		dealUpdater:   dealUpdater,
		docCreator:    docCreator,
		docSender:     docSender,
	}
}

// SetDriveRestorer подключает хранилище: отклонение drive_delete восстанавливает
// удалённое.
func (s *FeedEventService) SetDriveRestorer(r feedDriveRestorer) { s.driveRestorer = r }

// SetSiteAnketa подключает анкеты клиентов с сайта.
func (s *FeedEventService) SetSiteAnketa(a feedSiteAnketa) { s.siteAnketa = a }

// SetClientEditApplier подключает применение правок клиента полной формой.
func (s *FeedEventService) SetClientEditApplier(a feedClientEditApplier) { s.clientEditor = a }

// Create stores a new pending feed event. The requester's display name is
// resolved from the user repo and stored for display without extra joins.
func (s *FeedEventService) Create(
	ctx context.Context,
	requesterID int,
	eventType string,
	payload json.RawMessage,
	resourceID *int,
) (*models.FeedEvent, error) {
	name := ""
	if s.userRepo != nil {
		if u, err := s.userRepo.GetByID(requesterID); err == nil && u != nil {
			name = strings.TrimSpace(u.FirstName + " " + u.LastName)
		}
	}

	e := &models.FeedEvent{
		EventType:     eventType,
		RequesterID:   requesterID,
		RequesterName: name,
		Payload:       payload,
		ResourceID:    resourceID,
	}
	if err := s.repo.Create(ctx, e); err != nil {
		return nil, err
	}
	return e, nil
}

// List returns feed events visible to the caller:
//   - admin sees everything
//   - other roles see only their own events
func (s *FeedEventService) List(
	ctx context.Context,
	callerID, callerRoleID int,
	status string,
	limit, offset int,
) ([]*models.FeedEvent, error) {
	// Админ и руководство видят все заявки (для одобрения); остальные — только свои.
	var requesterFilter *int
	if callerRoleID != authz.RoleSystemAdmin && callerRoleID != authz.RoleManagement {
		requesterFilter = &callerID
	}
	events, err := s.repo.List(ctx, requesterFilter, status, limit, offset)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return []*models.FeedEvent{}, nil
		}
		return nil, err
	}
	if events == nil {
		return []*models.FeedEvent{}, nil
	}
	return events, nil
}

// FeedReviewOptions — что видел проверяющий, когда нажал кнопку.
type FeedReviewOptions struct {
	// Rev — номер версии заявки на его экране; nil — не проверять.
	Rev *int
	// Force — применить, даже если те же поля уже изменил кто-то ещё.
	Force bool
}

// Approve применяет заявку и отмечает её одобренной.
func (s *FeedEventService) Approve(ctx context.Context, eventID, reviewerID int) (*models.FeedEvent, error) {
	return s.ApproveWith(ctx, eventID, reviewerID, FeedReviewOptions{Force: true})
}

// ApproveWith — одобрение из Ленты: с проверкой, что заявку не изменили, пока
// её смотрели, и что её поля с тех пор не изменил кто-то другой.
func (s *FeedEventService) ApproveWith(ctx context.Context, eventID, reviewerID int, opts FeedReviewOptions) (*models.FeedEvent, error) {
	e, err := s.repo.GetByID(ctx, eventID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFeedEventNotFound
		}
		return nil, err
	}
	key := feedLockKey(e.EventType, e.ResourceID)
	if key == "" {
		return s.approveLocked(ctx, eventID, reviewerID, opts)
	}
	var out *models.FeedEvent
	err = s.repo.WithLock(ctx, key, func() error {
		var aerr error
		out, aerr = s.approveLocked(ctx, eventID, reviewerID, opts)
		return aerr
	})
	return out, err
}

func (s *FeedEventService) approveLocked(ctx context.Context, eventID, reviewerID int, opts FeedReviewOptions) (*models.FeedEvent, error) {
	e, err := s.repo.GetByID(ctx, eventID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFeedEventNotFound
		}
		return nil, err
	}
	if e.Status != models.FeedEventStatusPending {
		return nil, ErrFeedEventAlreadyResolved
	}

	if err := checkFeedRev(e, opts.Rev); err != nil {
		return nil, err
	}
	if !opts.Force {
		if err := s.checkConflicts(e, reviewerID); err != nil {
			return nil, err
		}
	}

	// Apply the action before marking approved, so failures roll back the status.
	if err := s.applyEvent(ctx, e, reviewerID); err != nil {
		resourceID := 0
		if e.ResourceID != nil {
			resourceID = *e.ResourceID
		}
		log.Printf("[feed][approve][failed] event_id=%d type=%s resource_id=%d requester_id=%d reviewer_id=%d err=%v",
			e.ID, e.EventType, resourceID, e.RequesterID, reviewerID, err)
		return nil, fmt.Errorf("%s: %w", feedEventActionLabel(e.EventType), translateFeedApplyError(err))
	}

	if err := s.repo.UpdateStatus(ctx, eventID, models.FeedEventStatusApproved, reviewerID, nil); err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, eventID)
}

// ResolveDocumentRequests закрывает заявки Ленты по документу, который
// ревьюер (админ/руководство/ОКК) проверил прямо в карточке документа.
// Раньше заявки оставались висеть, и документ уходил клиенту на подпись,
// только когда администратор отдельно одобрял их в Ленте.
//   - approve: заявка на проверку считается одобренной, а отложенная отправка
//     на подпись выполняется (документ уходит клиенту);
//   - return: обе заявки отклоняются — документ вернули на доработку.
//
// Ошибки отправки не откатывают утверждение: заявка остаётся в Ленте, их
// возвращают вызывающему для сообщения пользователю.
func (s *FeedEventService) ResolveDocumentRequests(ctx context.Context, docID int64, action string, reviewerID int) (sent bool, errs []error) {
	events, err := s.repo.ListPendingByResource(ctx, int(docID), []string{
		models.FeedEventTypePendingReviewDocument, models.FeedEventTypePendingSendDocument,
	})
	if err != nil {
		log.Printf("[feed][doc-review] list pending doc=%d: %v", docID, err)
		return false, []error{err}
	}
	for _, e := range events {
		switch action {
		case "approve":
			// Одна отправка на документ: повторные заявки (менеджер нажал
			// «Отправить» дважды) закрываем без второго СМС клиенту.
			if e.EventType == models.FeedEventTypePendingSendDocument && sent {
				if uerr := s.repo.UpdateStatus(ctx, e.ID, models.FeedEventStatusApproved, reviewerID, nil); uerr != nil {
					errs = append(errs, uerr)
				}
				continue
			}
			if _, aerr := s.Approve(ctx, e.ID, reviewerID); aerr != nil && !errors.Is(aerr, ErrFeedEventAlreadyResolved) {
				log.Printf("[feed][doc-review] approve event=%d type=%s doc=%d: %v", e.ID, e.EventType, docID, aerr)
				errs = append(errs, aerr)
				continue
			}
			if e.EventType == models.FeedEventTypePendingSendDocument {
				sent = true
			}
		case "return":
			reason := "Документ возвращён на доработку"
			if _, rerr := s.Reject(ctx, e.ID, reviewerID, reason); rerr != nil && !errors.Is(rerr, ErrFeedEventAlreadyResolved) {
				errs = append(errs, rerr)
			}
		}
	}
	return sent, errs
}

// Reject marks the event as rejected with an optional reason.
func (s *FeedEventService) Reject(ctx context.Context, eventID, reviewerID int, reason string) (*models.FeedEvent, error) {
	return s.RejectWith(ctx, eventID, reviewerID, reason, FeedReviewOptions{})
}

// RejectWith — отклонение из Ленты с проверкой версии заявки.
func (s *FeedEventService) RejectWith(ctx context.Context, eventID, reviewerID int, reason string, opts FeedReviewOptions) (*models.FeedEvent, error) {
	e, err := s.repo.GetByID(ctx, eventID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFeedEventNotFound
		}
		return nil, err
	}
	key := feedLockKey(e.EventType, e.ResourceID)
	if key == "" {
		return s.rejectLocked(ctx, eventID, reviewerID, reason, opts)
	}
	var out *models.FeedEvent
	err = s.repo.WithLock(ctx, key, func() error {
		var rerr error
		out, rerr = s.rejectLocked(ctx, eventID, reviewerID, reason, opts)
		return rerr
	})
	return out, err
}

func (s *FeedEventService) rejectLocked(ctx context.Context, eventID, reviewerID int, reason string, opts FeedReviewOptions) (*models.FeedEvent, error) {
	e, err := s.repo.GetByID(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if e.Status != models.FeedEventStatusPending {
		return nil, ErrFeedEventAlreadyResolved
	}

	if err := checkFeedRev(e, opts.Rev); err != nil {
		return nil, err
	}

	// Отклонить удаление в хранилище — значит вернуть удалённое на место.
	if e.EventType == models.FeedEventTypeDriveDelete && s.driveRestorer != nil {
		if err := s.driveRestorer.RestoreFromFeed(ctx, reviewerID, e.Payload); err != nil {
			return nil, fmt.Errorf("восстановление файлов: %w", err)
		}
	}

	if e.EventType == models.FeedEventTypePendingSiteClient && s.siteAnketa != nil {
		if reqID, perr := siteAnketaRequestID(e.Payload); perr == nil {
			if err := s.siteAnketa.RejectSiteAnketa(ctx, reqID, reason); err != nil {
				return nil, fmt.Errorf("анкета с сайта: %w", err)
			}
		}
	}

	var reasonPtr *string
	if reason != "" {
		reasonPtr = &reason
	}
	if err := s.repo.UpdateStatus(ctx, eventID, models.FeedEventStatusRejected, reviewerID, reasonPtr); err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, eventID)
}

// applyEvent executes the pending action: for pending_edit_client it patches
// the client record using the stored JSON payload.
func (s *FeedEventService) applyEvent(ctx context.Context, e *models.FeedEvent, reviewerID int) error {
	if handled, err := s.applyChanges(e, reviewerID); handled {
		return err
	}
	switch e.EventType {
	case models.FeedEventTypePendingEditClient:
		if e.ResourceID != nil && s.clientEditor != nil {
			return s.clientEditor.ApplyClientEdit(*e.ResourceID, e.Payload, reviewerID)
		}
		if s.clientPatcher == nil || e.ResourceID == nil {
			return errors.New("cannot apply client edit: missing client patcher or resource_id")
		}
		var updates map[string]any
		if err := json.Unmarshal(e.Payload, &updates); err != nil {
			return err
		}
		_, err := s.clientPatcher.Patch(*e.ResourceID, updates, reviewerID, authz.RoleSystemAdmin)
		return err

	case models.FeedEventTypePendingEditLead:
		if s.leadUpdater == nil || e.ResourceID == nil {
			return errors.New("cannot apply lead edit: missing lead updater or resource_id")
		}
		// Заявка старого образца (форма целиком): накладываем её на текущий лид —
		// в форме нет телефона, источника и филиала, и раньше они стирались.
		return s.applyLeadPatch(*e.ResourceID, e.Payload, reviewerID)

	case models.FeedEventTypePendingEditDeal:
		if s.dealUpdater == nil || e.ResourceID == nil {
			return errors.New("cannot apply deal edit: missing deal updater or resource_id")
		}
		return s.applyDealPatch(*e.ResourceID, e.Payload, reviewerID)

	case models.FeedEventTypePendingDeleteClient:
		if s.clientPatcher == nil || e.ResourceID == nil {
			return errors.New("cannot apply client delete: missing client patcher or resource_id")
		}
		// Applied with admin credentials so scope/ownership checks pass.
		return s.clientPatcher.Delete(*e.ResourceID, reviewerID, authz.RoleSystemAdmin)

	case models.FeedEventTypePendingDeleteLead:
		if s.leadUpdater == nil || e.ResourceID == nil {
			return errors.New("cannot apply lead delete: missing lead updater or resource_id")
		}
		return s.leadUpdater.Delete(*e.ResourceID, reviewerID, authz.RoleSystemAdmin)

	case models.FeedEventTypePendingDeleteDeal:
		if s.dealUpdater == nil || e.ResourceID == nil {
			return errors.New("cannot apply deal delete: missing deal updater or resource_id")
		}
		return s.dealUpdater.Delete(*e.ResourceID, reviewerID, authz.RoleSystemAdmin)

	case models.FeedEventTypePendingCreateDocument:
		if s.docCreator == nil {
			return errors.New("cannot apply document create: missing document creator")
		}
		var p feedCreateDocumentPayload
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return err
		}
		// Created with admin credentials so branch/scope checks pass.
		_, err := s.docCreator.CreateDocumentFromClient(
			p.ClientID, p.ClientType, p.DealID, p.DocType,
			reviewerID, authz.RoleSystemAdmin, p.Extra,
		)
		return err

	case models.FeedEventTypePendingDeleteDocument:
		if s.docCreator == nil || e.ResourceID == nil {
			return errors.New("cannot apply document delete: missing document service or resource_id")
		}
		// Deleted with admin credentials (CanHardDeleteBusinessEntity).
		return s.docCreator.DeleteDocument(int64(*e.ResourceID), reviewerID, authz.RoleSystemAdmin)

	case models.FeedEventTypePendingReviewDocument:
		if s.docCreator == nil || e.ResourceID == nil {
			return errors.New("cannot apply document review: missing document service or resource_id")
		}
		docID := int64(*e.ResourceID)
		// Ревью-approve правами администратора (under_review → approved).
		err := s.docCreator.Review(docID, "approve", reviewerID, authz.RoleSystemAdmin)
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "invalid status") {
			// Админ мог утвердить документ напрямую в карточке — заявка при этом
			// осталась висеть в Ленте и потом падала с «invalid status».
			// Считаем такую заявку уже выполненной, а не ошибочной.
			if doc, gerr := s.docCreator.GetDocument(docID, reviewerID, authz.RoleSystemAdmin); gerr == nil && doc != nil && doc.Status != "draft" && doc.Status != "under_review" {
				log.Printf("[feed][approve][already_applied] event_id=%d type=%s document_id=%d status=%s",
					e.ID, e.EventType, docID, doc.Status)
				return nil
			}
		}
		return err

	case models.FeedEventTypePendingSendDocument:
		if s.docSender == nil {
			return errors.New("cannot apply document send: missing document sender")
		}
		var p feedSendDocumentPayload
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return err
		}
		if p.DocumentID == 0 && e.ResourceID != nil {
			p.DocumentID = int64(*e.ResourceID)
		}
		if p.DocumentID == 0 {
			return errors.New("cannot apply document send: empty document_id in payload")
		}
		if strings.TrimSpace(p.Channel) == "" {
			return errors.New("cannot apply document send: empty channel in payload")
		}
		// Отправка выполняется правами администратора, одобрившего заявку.
		return s.docSender.StartSigningForDocument(
			ctx, p.DocumentID, p.Channel, p.ManualPhone, p.ManualEmail,
			p.SignerFullName, p.SignerPosition, reviewerID, authz.RoleSystemAdmin,
		)

	case models.FeedEventTypePendingSiteClient:
		if s.siteAnketa == nil {
			return errors.New("cannot apply site anketa: not configured")
		}
		reqID, err := siteAnketaRequestID(e.Payload)
		if err != nil {
			return err
		}
		clientID, created, err := s.siteAnketa.ApproveSiteAnketa(ctx, reqID)
		if err == nil {
			log.Printf("[feed][site_anketa] event_id=%d request=%d client=%d created=%v", e.ID, reqID, clientID, created)
		}
		return err

	default:
		// For event types not wired to an apply action (create_lead, create_deal,
		// create_client — not used by the UI), approve simply records the decision.
		return nil
	}
}

// feedEventActionLabel — человекочитаемое название действия для сообщения об
// ошибке одобрения: админ должен видеть, ЧТО именно не удалось применить.
func feedEventActionLabel(eventType string) string {
	switch eventType {
	case models.FeedEventTypePendingSendDocument:
		return "отправка документа на подпись"
	case models.FeedEventTypePendingReviewDocument:
		return "проверка документа"
	case models.FeedEventTypePendingCreateDocument:
		return "создание документа"
	case models.FeedEventTypePendingDeleteDocument:
		return "удаление документа"
	case models.FeedEventTypePendingSiteClient:
		return "анкета клиента с сайта"
	case models.FeedEventTypePendingEditClient:
		return "редактирование клиента"
	case models.FeedEventTypePendingDeleteClient:
		return "удаление клиента"
	case models.FeedEventTypePendingEditLead, models.FeedEventTypePendingDeleteLead:
		return "изменение лида"
	case models.FeedEventTypePendingEditDeal, models.FeedEventTypePendingDeleteDeal:
		return "изменение сделки"
	default:
		return "применение заявки"
	}
}

// translateFeedApplyError переводит технические ошибки применения заявки в
// понятный админу текст. Раньше в тост уходило английское «signer phone is
// required» или вовсе ничего (при массовом одобрении — только счётчик ошибок).
func translateFeedApplyError(err error) error {
	if err == nil {
		return nil
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "not found"):
		return errors.New("объект заявки не найден — возможно, он уже удалён")
	case strings.Contains(text, "forbidden"):
		return errors.New("недостаточно прав на применение заявки")
	case strings.Contains(text, "invalid status"):
		return errors.New("объект уже в другом статусе — действие выполнено или отменено ранее")
	case strings.Contains(text, "signer phone is required"):
		return errors.New("у клиента не указан телефон для отправки SMS — заполните его в карточке клиента")
	case strings.Contains(text, "signer email is required"):
		return errors.New("у клиента не указан e-mail для отправки — заполните его в карточке клиента")
	case strings.Contains(text, "sms sending is disabled") || strings.Contains(text, "sms sender is nil"):
		return errors.New("отправка SMS отключена в настройках сервера")
	case strings.Contains(text, "sms api key"):
		return errors.New("не настроен ключ SMS-провайдера")
	case strings.Contains(text, "verify base url"):
		return errors.New("не настроен адрес страницы подписания (sign verify base URL)")
	case strings.Contains(text, "unsupported signing channel"):
		return errors.New("некорректный канал отправки в заявке (ожидается SMS или e-mail)")
	case strings.Contains(text, "context deadline exceeded") || strings.Contains(text, "timeout"):
		return errors.New("превышено время ожидания провайдера отправки — попробуйте ещё раз")
	default:
		return err
	}
}
