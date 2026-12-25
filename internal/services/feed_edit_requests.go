package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"turcompany/internal/authz"
	"turcompany/internal/models"
)

// Чем закончилась отправка заявки.
const (
	FeedResultCreated   = "created"   // новая заявка
	FeedResultUpdated   = "updated"   // дополнена уже ожидающая
	FeedResultExists    = "exists"    // такая же заявка уже ждёт решения
	FeedResultUnchanged = "unchanged" // менять нечего, заявки нет
	FeedResultWithdrawn = "withdrawn" // автор вернул всё как было — заявка снята
)

var feedEditTypes = map[string]string{
	models.FeedEventTypePendingEditClient: "client",
	models.FeedEventTypePendingEditLead:   "lead",
	models.FeedEventTypePendingEditDeal:   "deal",
}

var feedDeleteTypes = map[string]string{
	models.FeedEventTypePendingDeleteClient:   "client",
	models.FeedEventTypePendingDeleteLead:     "lead",
	models.FeedEventTypePendingDeleteDeal:     "deal",
	models.FeedEventTypePendingDeleteDocument: "document",
}

// feedLockKey — по одной записи заявки обрабатываются по очереди.
func feedLockKey(eventType string, resourceID *int) string {
	if resourceID == nil {
		return ""
	}
	entity := feedEditTypes[eventType]
	if entity == "" {
		entity = feedDeleteTypes[eventType]
	}
	if entity == "" {
		return ""
	}
	return fmt.Sprintf("feed:%s:%d", entity, *resourceID)
}

func feedRev(payload map[string]any) int {
	v, _ := payload[feedKeyRev].(float64)
	return int(v)
}

func checkFeedRev(e *models.FeedEvent, seen *int) error {
	if seen == nil {
		return nil
	}
	payload, err := decodeFeedObject(e.Payload)
	if err != nil {
		return err
	}
	if feedRev(payload) != *seen {
		return ErrFeedEventStale
	}
	return nil
}

// Submit принимает заявку от сотрудника. На одну запись у сотрудника ждёт
// решения не больше одной правки: следующая дополняет её. basedOn — номер
// заявки, которую форма показала сотруднику; если он не совпал, прежняя правка
// не теряется, а объединяется с новой.
func (s *FeedEventService) Submit(
	ctx context.Context,
	requesterID, roleID int,
	eventType string,
	payload json.RawMessage,
	resourceID *int,
	basedOn *int,
) (*models.FeedEvent, string, error) {
	_, isEdit := feedEditTypes[eventType]
	_, isDelete := feedDeleteTypes[eventType]
	if !isEdit && !isDelete {
		e, err := s.Create(ctx, requesterID, eventType, payload, resourceID)
		return e, FeedResultCreated, err
	}
	if resourceID == nil || *resourceID <= 0 {
		return nil, "", ErrFeedResourceRequired
	}

	var out *models.FeedEvent
	result := ""
	err := s.repo.WithLock(ctx, feedLockKey(eventType, resourceID), func() error {
		var err error
		if isDelete {
			out, result, err = s.submitDelete(ctx, requesterID, eventType, payload, resourceID)
		} else {
			out, result, err = s.submitEdit(ctx, requesterID, roleID, eventType, payload, resourceID, basedOn)
		}
		return err
	})
	return out, result, err
}

func (s *FeedEventService) submitDelete(ctx context.Context, requesterID int, eventType string, payload json.RawMessage, resourceID *int) (*models.FeedEvent, string, error) {
	pending, err := s.repo.ListPendingByResource(ctx, *resourceID, []string{eventType})
	if err != nil {
		return nil, "", err
	}
	if len(pending) > 0 {
		return pending[0], FeedResultExists, nil
	}
	e, err := s.Create(ctx, requesterID, eventType, payload, resourceID)
	return e, FeedResultCreated, err
}

func (s *FeedEventService) submitEdit(ctx context.Context, requesterID, roleID int, eventType string, raw json.RawMessage, resourceID *int, basedOn *int) (*models.FeedEvent, string, error) {
	form, err := decodeFeedObject(raw)
	if err != nil {
		return nil, "", err
	}
	for k := range form {
		if strings.HasPrefix(k, "_") {
			delete(form, k)
		}
	}
	current, err := s.currentForm(eventType, *resourceID, requesterID, roleID)
	if err != nil {
		return nil, "", err
	}
	changes := diffFeedForm(form, current)

	prev, err := s.ownPending(ctx, requesterID, eventType, *resourceID)
	if err != nil {
		return nil, "", err
	}
	if prev == nil {
		if len(changes) == 0 {
			return nil, FeedResultUnchanged, nil
		}
		s.describeChanges(changes)
		form[feedKeyChanges], form[feedKeyRev] = changes, 1
		body, err := json.Marshal(form)
		if err != nil {
			return nil, "", err
		}
		e, err := s.Create(ctx, requesterID, eventType, body, resourceID)
		return e, FeedResultCreated, err
	}

	prevPayload, err := decodeFeedObject(prev.Payload)
	if err != nil {
		return nil, "", err
	}
	prevChanges, stored := changesFromPayload(prevPayload)
	if !stored {
		prevChanges = diffFeedForm(prevPayload, current)
	}
	if basedOn == nil || *basedOn != prev.ID {
		changes = mergeFeedChanges(diffFeedForm(changesPatch(prevChanges), current), changes)
	}
	if len(changes) == 0 {
		reason := "Сотрудник вернул прежние данные — правка не нужна"
		if err := s.repo.UpdateStatus(ctx, prev.ID, models.FeedEventStatusRejected, requesterID, &reason); err != nil {
			return nil, "", err
		}
		e, err := s.repo.GetByID(ctx, prev.ID)
		return e, FeedResultWithdrawn, err
	}
	if stored && sameFeedChanges(prevChanges, changes) {
		return prev, FeedResultExists, nil
	}
	// Форма в заявке должна совпадать со списком изменений и после объединения.
	for k, v := range changesPatch(changes) {
		if lp, ok := v.(map[string]any); ok && k == "legal_profile" {
			dst, _ := form[k].(map[string]any)
			if dst == nil {
				dst = map[string]any{}
			}
			for lk, lv := range lp {
				dst[lk] = lv
			}
			form[k] = dst
			continue
		}
		form[k] = v
	}
	s.describeChanges(changes)
	form[feedKeyChanges] = changes
	form[feedKeyRev] = max(feedRev(prevPayload), 1) + 1
	form[feedKeyEditedAt] = time.Now().UTC().Format(time.RFC3339)
	body, err := json.Marshal(form)
	if err != nil {
		return nil, "", err
	}
	if err := s.repo.UpdatePendingPayload(ctx, prev.ID, body); err != nil {
		return nil, "", err
	}
	e, err := s.repo.GetByID(ctx, prev.ID)
	return e, FeedResultUpdated, err
}

// ownPending — последняя ожидающая правка этого сотрудника по записи.
func (s *FeedEventService) ownPending(ctx context.Context, requesterID int, eventType string, resourceID int) (*models.FeedEvent, error) {
	list, err := s.repo.ListPendingByResource(ctx, resourceID, []string{eventType})
	if err != nil {
		return nil, err
	}
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].RequesterID == requesterID {
			return list[i], nil
		}
	}
	return nil, nil
}

// OwnPendingEdit — неодобренная правка сотрудника и её изменения: форма
// открывается уже с ними. nil — ждущей правки нет.
func (s *FeedEventService) OwnPendingEdit(ctx context.Context, requesterID, roleID int, eventType string, resourceID int) (*models.FeedEvent, []FeedChange, error) {
	if _, ok := feedEditTypes[eventType]; !ok {
		return nil, nil, nil
	}
	e, err := s.ownPending(ctx, requesterID, eventType, resourceID)
	if err != nil || e == nil {
		return nil, nil, err
	}
	changes, err := s.changesOf(e, requesterID, roleID)
	return e, changes, err
}

// EventChanges — что именно меняет заявка. Для ожидающей отмечает поля, которые
// после её отправки изменил кто-то ещё. Видят проверяющие и автор.
func (s *FeedEventService) EventChanges(ctx context.Context, eventID, userID, roleID int) ([]FeedChange, error) {
	e, err := s.repo.GetByID(ctx, eventID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFeedEventNotFound
		}
		return nil, err
	}
	reviewer := roleID == authz.RoleSystemAdmin || roleID == authz.RoleManagement
	if !reviewer && e.RequesterID != userID {
		return nil, ErrFeedEventNotFound
	}
	if _, ok := feedEditTypes[e.EventType]; !ok || e.ResourceID == nil {
		return nil, nil
	}
	if e.Status != models.FeedEventStatusPending {
		payload, err := decodeFeedObject(e.Payload)
		if err != nil {
			return nil, err
		}
		changes, _ := changesFromPayload(payload)
		return changes, nil
	}
	if reviewer {
		roleID = authz.RoleSystemAdmin
	}
	changes, err := s.changesOf(e, userID, roleID)
	if err != nil {
		return nil, err
	}
	current, err := s.currentForm(e.EventType, *e.ResourceID, userID, roleID)
	if err != nil {
		return nil, err
	}
	conflicts := map[string]string{}
	for _, c := range s.withNow(feedConflicts(changes, current), current) {
		conflicts[c.Field] = *c.NowText
	}
	for i := range changes {
		if now, ok := conflicts[changes[i].Field]; ok {
			changes[i].NowText = &now
		}
	}
	return changes, nil
}

func (s *FeedEventService) changesOf(e *models.FeedEvent, userID, roleID int) ([]FeedChange, error) {
	payload, err := decodeFeedObject(e.Payload)
	if err != nil {
		return nil, err
	}
	if changes, ok := changesFromPayload(payload); ok {
		return changes, nil
	}
	current, err := s.currentForm(e.EventType, *e.ResourceID, userID, roleID)
	if err != nil {
		return nil, err
	}
	changes := diffFeedForm(payload, current)
	s.describeChanges(changes)
	return changes, nil
}

func (s *FeedEventService) checkConflicts(e *models.FeedEvent, reviewerID int) error {
	if _, ok := feedEditTypes[e.EventType]; !ok || e.ResourceID == nil {
		return nil
	}
	payload, err := decodeFeedObject(e.Payload)
	if err != nil {
		return err
	}
	changes, ok := changesFromPayload(payload)
	if !ok {
		return nil
	}
	current, err := s.currentForm(e.EventType, *e.ResourceID, reviewerID, authz.RoleSystemAdmin)
	if err != nil {
		return fmt.Errorf("%s: %w", feedEventActionLabel(e.EventType), translateFeedApplyError(err))
	}
	if list := feedConflicts(changes, current); len(list) > 0 {
		return &FeedConflictError{Fields: s.withNow(list, current)}
	}
	return nil
}

// applyChanges применяет заявку со списком изменений: меняются только
// перечисленные поля. handled=false — заявка другого вида или старого образца.
func (s *FeedEventService) applyChanges(e *models.FeedEvent, reviewerID int) (handled bool, err error) {
	if _, ok := feedEditTypes[e.EventType]; !ok || e.ResourceID == nil {
		return false, nil
	}
	payload, err := decodeFeedObject(e.Payload)
	if err != nil {
		return true, err
	}
	changes, ok := changesFromPayload(payload)
	if !ok {
		return false, nil
	}
	patch, err := json.Marshal(changesPatch(changes))
	if err != nil {
		return true, err
	}
	switch e.EventType {
	case models.FeedEventTypePendingEditClient:
		if s.clientEditor == nil {
			return true, errors.New("cannot apply client edit: missing client editor")
		}
		return true, s.clientEditor.ApplyClientEdit(*e.ResourceID, patch, reviewerID)
	case models.FeedEventTypePendingEditLead:
		return true, s.applyLeadPatch(*e.ResourceID, patch, reviewerID)
	default:
		return true, s.applyDealPatch(*e.ResourceID, patch, reviewerID)
	}
}

func (s *FeedEventService) applyLeadPatch(id int, patch []byte, reviewerID int) error {
	if s.leadUpdater == nil {
		return errors.New("cannot apply lead edit: missing lead updater")
	}
	lead, err := s.leadUpdater.GetByID(id, reviewerID, authz.RoleSystemAdmin)
	if err != nil {
		return err
	}
	if lead == nil {
		return errors.New("lead not found")
	}
	if err := json.Unmarshal(patch, lead); err != nil {
		return err
	}
	lead.ID = id
	return s.leadUpdater.Update(lead, reviewerID, authz.RoleSystemAdmin)
}

func (s *FeedEventService) applyDealPatch(id int, patch []byte, reviewerID int) error {
	if s.dealUpdater == nil {
		return errors.New("cannot apply deal edit: missing deal updater")
	}
	deal, err := s.dealUpdater.GetByID(id, reviewerID, authz.RoleSystemAdmin)
	if err != nil {
		return err
	}
	if deal == nil {
		return ErrDealNotFound
	}
	if err := json.Unmarshal(patch, deal); err != nil {
		return err
	}
	deal.ID = id
	return s.dealUpdater.Update(deal, reviewerID, authz.RoleSystemAdmin)
}

// currentForm — запись из базы в виде формы, с правами вызывающего.
func (s *FeedEventService) currentForm(eventType string, id, userID, roleID int) (map[string]any, error) {
	pick := func(v any, fields []string) (map[string]any, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		all, err := decodeFeedObject(b)
		if err != nil {
			return nil, err
		}
		out := map[string]any{}
		for _, f := range fields {
			out[f] = all[f]
		}
		return out, nil
	}
	switch eventType {
	case models.FeedEventTypePendingEditClient:
		if s.clientEditor == nil {
			return nil, errors.New("client editor is not configured")
		}
		return s.clientEditor.ClientEditForm(id, userID, roleID)
	case models.FeedEventTypePendingEditLead:
		lead, err := s.leadUpdater.GetByID(id, userID, roleID)
		if err != nil {
			return nil, err
		}
		if lead == nil {
			return nil, ErrLeadNotFound
		}
		return pick(lead, feedLeadFields)
	default:
		deal, err := s.dealUpdater.GetByID(id, userID, roleID)
		if err != nil {
			return nil, err
		}
		if deal == nil {
			return nil, ErrDealNotFound
		}
		return pick(deal, feedDealFields)
	}
}

func (s *FeedEventService) describeChanges(changes []FeedChange) {
	for i := range changes {
		ch := &changes[i]
		ch.OldText, ch.NewText = s.valueText(ch.Field, ch.Old), s.valueText(ch.Field, ch.New)
	}
}

func (s *FeedEventService) withNow(list []FeedChange, current map[string]any) []FeedChange {
	cur := flattenFeedForm(current)
	for i := range list {
		now := s.valueText(list[i].Field, cur[list[i].Field])
		list[i].NowText = &now
	}
	return list
}

// valueText — значение словами; ответственного показываем по имени.
func (s *FeedEventService) valueText(field string, v any) string {
	if id, ok := v.(float64); ok && field == "owner_id" && id > 0 && s.userRepo != nil {
		if u, err := s.userRepo.GetByID(int(id)); err == nil && u != nil {
			if name := strings.TrimSpace(u.FirstName + " " + u.LastName); name != "" {
				return name
			}
		}
	}
	return feedValueText(field, v)
}
