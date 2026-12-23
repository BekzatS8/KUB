package services

import (
	"context"
	"errors"
	"log"
	"sort"
	"strings"
	"time"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/repositories"
)

// Ответственный за лид: передача (админ/руководство), «Взять себе» (любой
// сотрудник филиала, пока лид ничей) и освобождение лидов уволенного
// сотрудника.

// ErrLeadTaken — лид уже в работе у другого сотрудника.
var ErrLeadTaken = errors.New("lead already has a responsible")

// LeadAssignError — назначить этого сотрудника нельзя; Msg — причина для
// администратора.
type LeadAssignError struct{ Msg string }

func (e *LeadAssignError) Error() string { return "lead assign: " + e.Msg }

// LeadAssignee — сотрудник, которому можно передать лид.
type LeadAssignee struct {
	ID              int    `json:"id"`
	Name            string `json:"name"`
	RoleID          int    `json:"role_id"`
	BranchID        *int   `json:"branch_id,omitempty"`
	BranchName      string `json:"branch_name,omitempty"`
	IsElevated      bool   `json:"is_elevated"`
	OtherBranch     bool   `json:"other_branch"`
	OtherDepartment bool   `json:"other_department"`
}

func userDisplayName(u *models.User) string {
	name := strings.TrimSpace(strings.Join([]string{u.LastName, u.FirstName}, " "))
	if name == "" {
		name = strings.TrimSpace(u.CompanyName)
	}
	if name == "" {
		name = u.Email
	}
	return name
}

// ownerIsFree — лид без рабочего ответственного: владельца нет, он
// заблокирован или не подтверждён. Такой лид берёт себе любой сотрудник
// филиала. Без UserRepo — не рискуем: лид занят.
//
// Лид на админе/руководстве больше НЕ считается ничьим (ТЗ «доработки CRM
// КУБ», п.9): входящие лиды теперь создаются без ответственного, а если админ
// сам назначил себя ответственным — это его лид. Для сделок «парковка» на
// руководстве остаётся (ownerIsFreeFor).
func (s *LeadService) ownerIsFree(ownerID int) bool {
	return leadOwnerIsFreeFor(s.UserRepo, ownerID)
}

// leadOwnerIsFreeFor — правило «ничей» для лидов: нет владельца, либо он
// заблокирован/не подтверждён/удалён.
func leadOwnerIsFreeFor(users repositories.UserRepository, ownerID int) bool {
	if ownerID == 0 {
		return true
	}
	if users == nil {
		return false
	}
	active, _, err := users.GetAccountStatus(ownerID)
	if err != nil {
		return false
	}
	// Ничей — только у заблокированного/удалённого: лиды сотрудника без
	// подтверждения остаются за ним (замечания заказчика 10.11.2026).
	return !active
}

// ownerIsFreeFor — общее правило «ничей» для лидов и сделок.
func ownerIsFreeFor(users repositories.UserRepository, ownerID int) bool {
	if ownerID == 0 {
		return true
	}
	if users == nil {
		return false
	}
	// Сделки — по тому же правилу, что лиды: ничьими их делает блокировка,
	// а не снятие подтверждения.
	if active, _, err := users.GetAccountStatus(ownerID); err == nil && !active {
		return true
	}
	owner, err := users.GetByID(ownerID)
	if err != nil || owner == nil {
		return false
	}
	return authz.IsElevated(owner.RoleID)
}

// claimsOwnershipOnMove reports whether moving the card also hands the lead to
// the actor. A manager taking a card off the board becomes responsible for it
// when nobody is really working it yet (see ownerIsFree). A lead already owned
// by another working manager keeps its owner: dragging a colleague's card must
// not silently take it from them. Admin/management move cards without taking
// them over.
func (s *LeadService) claimsOwnershipOnMove(lead *models.Leads, userID, roleID int) bool {
	if authz.IsElevated(roleID) {
		return false
	}
	if lead.OwnerID == userID {
		return false
	}
	return s.ownerIsFree(lead.OwnerID)
}

// decorateOwner заполняет имя ответственного и признак «ничей» для карточки.
func (s *LeadService) decorateOwner(lead *models.Leads) {
	if lead == nil {
		return
	}
	free := s.ownerIsFree(lead.OwnerID)
	lead.Unassigned = &free
	if lead.OwnerID != 0 && s.UserRepo != nil {
		if owner, err := s.UserRepo.GetByID(lead.OwnerID); err == nil && owner != nil {
			lead.OwnerName = userDisplayName(owner)
		}
	}
}

// decorateOwners — то же, что decorateOwner, для списка лидов одним запросом.
// Ошибку не пробрасываем: список важнее подписей.
func (s *LeadService) decorateOwners(leads []*models.Leads) {
	if s.Repo == nil || len(leads) == 0 {
		return
	}
	ids := []int{}
	seen := map[int]bool{}
	for _, l := range leads {
		if l != nil && l.OwnerID != 0 && !seen[l.OwnerID] {
			seen[l.OwnerID] = true
			ids = append(ids, l.OwnerID)
		}
	}
	owners, err := s.Repo.OwnerInfo(ids)
	if err != nil {
		log.Printf("[lead][owners] failed to load owner names: %v", err)
		return
	}
	for _, l := range leads {
		if l == nil {
			continue
		}
		// Как ownerIsFree: неизвестного владельца не считаем ничьим.
		free := l.OwnerID == 0
		if info, ok := owners[l.OwnerID]; ok && l.OwnerID != 0 {
			l.OwnerName = info.Name
			free = !info.Working
		}
		l.Unassigned = &free
	}
}

// checkAssignee — можно ли передать лид этому сотруднику: он работает в
// системе, работает с лидами и видит лид (тот же филиал; руководство и админ
// видят все филиалы).
func (s *LeadService) checkAssignee(lead *models.Leads, assigneeID int) (*models.User, error) {
	if s.UserRepo == nil {
		return nil, &LeadAssignError{Msg: "Справочник сотрудников недоступен"}
	}
	assignee, err := s.UserRepo.GetByID(assigneeID)
	if err != nil || assignee == nil {
		return nil, &LeadAssignError{Msg: "Сотрудник не найден"}
	}
	active, verified, err := s.UserRepo.GetAccountStatus(assigneeID)
	if err != nil {
		return nil, err
	}
	if !active || !verified {
		return nil, &LeadAssignError{Msg: "Сотрудник заблокирован или не подтверждён"}
	}
	if !authz.CanWorkWithLeads(assignee.RoleID) {
		return nil, &LeadAssignError{Msg: "Этот сотрудник не работает с лидами"}
	}
	return assignee, nil
}

// checkTransferScope — руководитель передаёт только лиды своего филиала (ТЗ
// «Доработки Ziperion» п.7).
func (s *LeadService) checkTransferScope(lead *models.Leads, userID, roleID int) error {
	if roleID != authz.RoleManagement {
		return nil
	}
	scope, err := resolveLeadScope(userID, roleID, s.UserRepo)
	if err != nil {
		return err
	}
	if !leadMatchesScope(scope, lead) {
		return ErrForbidden
	}
	return nil
}

// canTransferLead — кто может передать лид другому сотруднику: админ — любой,
// руководство — любой в своём филиале (checkTransferScope); продавец (и другие, кто работает с лидами) — свой лид
// (замечание 03.12.2026).
func canTransferLead(lead *models.Leads, userID, roleID int) bool {
	if roleID == authz.RoleManagement || roleID == authz.RoleSystemAdmin {
		return true
	}
	if authz.IsReadOnly(roleID) || !authz.CanWorkWithLeads(roleID) {
		return false
	}
	return lead.OwnerID == userID && !leadReadOnlyFor(lead, roleID)
}

// AssignOwner передаёт лид сотруднику (админ и руководство — любой лид,
// сотрудник — свой).
func (s *LeadService) AssignOwner(id, assigneeID, userID, roleID int) error {
	lead, err := s.Repo.GetByID(id)
	if err != nil {
		return err
	}
	if lead == nil {
		return ErrLeadNotFound
	}
	if !canTransferLead(lead, userID, roleID) {
		return ErrForbidden
	}
	if err := s.checkTransferScope(lead, userID, roleID); err != nil {
		return err
	}
	assignee, err := s.checkAssignee(lead, assigneeID)
	if err != nil {
		return err
	}
	// Сотрудник другого филиала видит только лиды своего филиала — лид
	// переезжает к нему вместе с ответственностью.
	if (!authz.IsElevated(assignee.RoleID) || assignee.RoleID == authz.RoleManagement) && assignee.BranchID != nil &&
		(lead.BranchID == nil || *lead.BranchID != *assignee.BranchID) {
		if err := s.Repo.UpdateOwnerAndBranch(id, assigneeID, *assignee.BranchID); err != nil {
			return err
		}
	} else if err := s.Repo.UpdateOwner(id, assigneeID); err != nil {
		return err
	}
	log.Printf("[lead][assign] lead=%d owner %d -> %d by user=%d", id, lead.OwnerID, assigneeID, userID)
	s.syncChatOwner(id, assigneeID)
	s.notifyLeadBoard(lead)
	return nil
}

// TakeLead — «Взять себе»: сотрудник забирает ничей лид своего филиала.
func (s *LeadService) TakeLead(id, userID, roleID int) error {
	if authz.IsReadOnly(roleID) {
		return ErrReadOnly
	}
	if !authz.CanWorkWithLeads(roleID) {
		return ErrForbidden
	}
	lead, err := s.Repo.GetByID(id)
	if err != nil {
		return err
	}
	if lead == nil {
		return ErrLeadNotFound
	}
	scope, err := resolveLeadScope(userID, roleID, s.UserRepo)
	if err != nil {
		return err
	}
	if !leadMatchesScope(scope, lead) {
		return ErrForbidden
	}
	if leadReadOnlyFor(lead, roleID) {
		return ErrReadOnly
	}
	if lead.OwnerID == userID {
		return nil
	}
	if !s.ownerIsFree(lead.OwnerID) {
		return ErrLeadTaken
	}
	// Лид чужого филиала виден сотруднику только через общий канал — взяв его,
	// сотрудник забирает лид в свой филиал (как при передаче лида).
	var ok bool
	if scope.Kind == ScopeKindBranch && scope.BranchID != nil &&
		(lead.BranchID == nil || *lead.BranchID != *scope.BranchID) &&
		containsInt(lead.SharedBranchIDs, *scope.BranchID) {
		ok, err = s.Repo.ClaimOwnerToBranch(id, userID, lead.OwnerID, *scope.BranchID)
	} else {
		ok, err = s.Repo.ClaimOwner(id, userID, lead.OwnerID)
	}
	if err != nil {
		return err
	}
	if !ok {
		return ErrLeadTaken
	}
	log.Printf("[lead][take] lead=%d owner %d -> %d", id, lead.OwnerID, userID)
	s.syncChatOwner(id, userID)
	s.notifyLeadBoard(lead)
	return nil
}

// Assignees — все, кому можно передать лид: работающие сотрудники, которые
// работают с лидами, из любого филиала. OtherBranch — лид переедет в филиал
// сотрудника; OtherDepartment — воронка лида чужого отдела, на доске он её
// не увидит (лид можно перенести в его воронку в карточке).
func (s *LeadService) Assignees(id, userID, roleID int) ([]LeadAssignee, error) {
	lead, err := s.Repo.GetByID(id)
	if err != nil {
		return nil, err
	}
	if lead == nil {
		return nil, ErrLeadNotFound
	}
	if !canTransferLead(lead, userID, roleID) {
		return nil, ErrForbidden
	}
	if err := s.checkTransferScope(lead, userID, roleID); err != nil {
		return nil, err
	}
	users, err := s.Repo.AssignableUsers([]int{authz.RoleSales, authz.RoleVisa, authz.RolePartner, authz.RoleManagement, authz.RoleSystemAdmin})
	if err != nil {
		return nil, err
	}
	funnelDept := ""
	if lead.FunnelID != nil {
		funnelDept, _ = s.Repo.FunnelDepartmentCode(*lead.FunnelID)
	}
	out := make([]LeadAssignee, 0, len(users))
	for _, u := range users {
		elevated := authz.IsElevated(u.RoleID)
		a := LeadAssignee{ID: u.ID, Name: u.Name, RoleID: u.RoleID, BranchID: u.BranchID, BranchName: u.BranchName, IsElevated: elevated}
		if !elevated || u.RoleID == authz.RoleManagement {
			a.OtherBranch = lead.BranchID != nil && u.BranchID != nil && *u.BranchID != *lead.BranchID
		}
		if !elevated {
			dept := u.DepartmentCode
			if dept == "" {
				dept = roleDepartmentCode(u.RoleID)
			}
			a.OtherDepartment = funnelDept != "" && dept != "" && dept != funnelDept
		}
		out = append(out, a)
	}
	// Сначала свой филиал, потом другие филиалы, руководство — в конце.
	rank := func(a LeadAssignee) int {
		switch {
		case a.IsElevated:
			return 2
		case a.OtherBranch:
			return 1
		default:
			return 0
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if rank(out[i]) != rank(out[j]) {
			return rank(out[i]) < rank(out[j])
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// roleDepartmentCode — отдел по роли, если у сотрудника он не задан.
func roleDepartmentCode(roleID int) string {
	switch roleID {
	case authz.RoleSales:
		return "sales"
	case authz.RoleVisa:
		return "visa"
	case authz.RolePartner:
		return "partner"
	}
	return ""
}

// ReleaseLeadsOf снимает ответственного с рабочих лидов сотрудника, которого
// заблокировали, лишили подтверждения или удалили. Лиды остаются на своих
// этапах и в своём филиале — их видят и забирают себе коллеги.
func (s *LeadService) ReleaseLeadsOf(userID int) (int, error) {
	if s.Repo == nil || userID <= 0 {
		return 0, nil
	}
	count, funnels, err := s.Repo.ReleaseOwner(userID)
	if err != nil {
		return count, err
	}
	if count > 0 {
		log.Printf("[lead][release] user=%d leads=%d funnels=%v", userID, count, funnels)
	}
	if s.BoardNotifier != nil {
		for _, f := range funnels {
			s.BoardNotifier.NotifyBoardChanged(f)
		}
	}
	return count, nil
}

func (s *LeadService) notifyLeadBoard(lead *models.Leads) {
	if s.BoardNotifier != nil && lead != nil && lead.FunnelID != nil {
		s.BoardNotifier.NotifyBoardChanged(*lead.FunnelID)
	}
}

// LeadChatOwnerSync — переписка лида в мессенджере переходит новому
// ответственному (Wazzup: роль «Менеджер» видит только своих клиентов).
type LeadChatOwnerSync interface {
	AssignChatOwner(ctx context.Context, transport, chatID string, crmUserID int)
}

// SetChatOwnerSync подключает передачу переписки вместе с лидом.
func (s *LeadService) SetChatOwnerSync(sync LeadChatOwnerSync) {
	s.chatOwnerSync = sync
}

// syncChatOwner — после смены ответственного за лид передаём ему и переписку
// (WhatsApp по телефону или чат Telegram/Instagram лида). Ошибки не мешают
// передаче лида — они в логе интеграции.
func (s *LeadService) syncChatOwner(leadID, ownerID int) {
	if s.chatOwnerSync == nil || s.Repo == nil || ownerID <= 0 {
		return
	}
	lead, err := s.Repo.GetByID(leadID)
	if err != nil || lead == nil {
		return
	}
	// Все переписки лида: после объединения их несколько (WhatsApp и Instagram).
	chats := lead.MessengerChats
	if len(chats) == 0 && lead.Phone != "" {
		chats = []models.LeadMessengerChat{{Transport: "whatsapp", ChatID: lead.Phone}}
	}
	if len(chats) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, c := range chats {
		s.chatOwnerSync.AssignChatOwner(ctx, c.Transport, c.ChatID, ownerID)
	}
}

// LeadMergeSync — мессенджер узнаёт об объединении лидов: ссылка из чата
// влитого лида должна вести на основной лид (замечание 20.11.2026).
type LeadMergeSync interface {
	LeadsMerged(ctx context.Context, targetID, sourceID, crmOwnerID int)
}

// syncLeadMerge — после объединения: переписки основного лида — его
// ответственному, сделка влитого лида в Wazzup ведёт на основной.
func (s *LeadService) syncLeadMerge(targetID, sourceID int) {
	ms, ok := s.chatOwnerSync.(LeadMergeSync)
	if !ok || s.Repo == nil {
		return
	}
	lead, err := s.Repo.GetByID(targetID)
	if err != nil || lead == nil || lead.OwnerID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ms.LeadsMerged(ctx, targetID, sourceID, lead.OwnerID)
}

// MergedInto — куда влит объединённый лид; 0 — не объединялся.
func (s *LeadService) MergedInto(id int) int {
	if s.Repo == nil {
		return 0
	}
	return s.Repo.MergedInto(id)
}
