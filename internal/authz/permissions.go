package authz

import (
	"strings"

	"turcompany/internal/models"
)

const (
	ActionFeedView                = "feed.view"
	ActionFunnelsView             = "funnels.view"
	ActionFunnelsCreate           = "funnels.create"
	ActionFunnelsUpdate           = "funnels.update"
	ActionFunnelsDelete           = "funnels.delete"
	ActionFunnelsReorder          = "funnels.reorder"
	ActionLeadsMoveBetweenFunnels = "leads.move_between_funnels"
)

type UserContext struct {
	UserID         int
	RoleID         int
	RoleCode       string
	DepartmentID   *int
	DepartmentCode string
	BranchID       *int
}

type Permission struct {
	Action string
	Scope  string
}

var allActions = []string{
	"feed.view",
	"leads.view", "leads.create", "leads.update", "leads.delete", "leads.transfer_manager", "leads.move_between_funnels",
	"deals.view", "deals.create", "deals.update", "deals.delete",
	"clients.view", "clients.create", "clients.update", "clients.delete", "clients.export",
	"documents.view", "documents.create", "documents.update", "documents.delete", "documents.send", "documents.download",
	"tasks.view", "tasks.create", "tasks.update", "tasks.delete",
	"users.view", "users.create", "users.update", "users.delete", "users.block", "users.move_department", "users.move_branch",
	"branches.view", "branches.create", "branches.update", "branches.delete",
	"funnels.view", "funnels.create", "funnels.update", "funnels.delete", "funnels.reorder",
	"reports.view",
	"chat.view", "chat.delete",
	"messenger.view",
	"telephony.view",
	"approvals.view", "approvals.create", "approvals.approve", "approvals.reject",
	// Хранилище: создание папок, загрузка, удаление и выдача доступов. Выдаётся
	// только администратору (он получает все действия через ScopeAll). Просмотр
	// отдельного права не требует — каждый видит то, что ему открыли.
	"drive.manage",
}

var baseRolePermissions = map[string][]Permission{
	"admin": permissionsForScope(ScopeAll, allActions...),
	"management": append(
		permissionsForScope(ScopeRelatedDepartments,
			"feed.view", "leads.view", "leads.create", "leads.update", "leads.transfer_manager", "leads.move_between_funnels",
			"deals.view", "deals.create", "deals.update",
			"clients.view", "clients.create", "clients.update",
			"documents.view", "documents.create", "documents.update", "documents.send",
			"tasks.view", "tasks.create", "tasks.update", "reports.view", "chat.view", "messenger.view", "telephony.view", "funnels.view",
			// Раздел «Пользователи» руководству закрыт (ТЗ «Доработки Ziperion» п.6);
			// users.view остаётся — списки сотрудников в фильтрах и формах.
			"users.view",
			"branches.view",
		),
		Permission{Action: "approvals.create", Scope: ScopeOwn},
	),
	// quality_control (ОКК): наблюдатель по всем основным сущностям (лиды,
	// сделки, задачи, клиенты, чат, мессенджер, телефония — только просмотр по
	// связанным отделам), НО со своими документами своего отдела работает:
	//   - documents.view/download/send/update — действия над уже существующими
	//     документами своего отдела (скачать, отправить на подпись, архив/сабмит).
	//   - documents.create НЕ выдаётся: создание документа уходит на одобрение
	//     администратора через Ленту (feed_events, approvals.create). ОКК видит
	//     статус своих заявок в Ленте (feed.view).
	//   - documents.delete НЕ выдаётся: удалять документы может только админ.
	// Прямые write-эндпоинты документов разблокированы точечно в ReadOnlyGuard;
	// эндпоинты создания остаются заблокированными, чтобы шли через одобрение.
	"quality_control": append(
		permissionsForScope(ScopeRelatedDepartments,
			"feed.view", "leads.view", "deals.view", "clients.view",
			"tasks.view", "reports.view", "chat.view", "messenger.view", "telephony.view", "funnels.view",
		),
		permissionsForScope(ScopeDepartment,
			"documents.view", "documents.update", "documents.send", "documents.download",
			"approvals.create",
		)...,
	),
	// sales: documents.create добавлен (ТЗ 04.07.2026, п.2.3/3): менеджеры
	// создают/загружают свои отчёты и документы отдела в scope 'sales'.
	"sales": permissionsForScope(ScopeDepartment,
		"feed.view", "leads.view", "leads.create", "leads.update", "deals.view", "deals.create", "deals.update",
		"clients.view", "clients.create", "clients.update", "documents.view", "documents.create", "documents.send",
		"tasks.view", "tasks.create", "tasks.update", "chat.view", "messenger.view", "telephony.view", "funnels.view", "approvals.create",
	),
	// visa (Отдел сопровождения): сделки — только просмотр, все сделки своего
	// филиала (их оформляет отдел продаж), без создания и правки (08.12 и
	// 10.12.2026). Клиентов добавляет сам (clients.create, 10.12.2026).
	// visa: documents.create добавлен (ТЗ 04.07.2026, п.2.1): у отдела свои
	// документы/отчёты в scope 'visa'.
	"visa": permissionsForScope(ScopeDepartment,
		"feed.view", "leads.view", "leads.create", "leads.update", "deals.view", "clients.view", "clients.create", "clients.update",
		"documents.view", "documents.create", "documents.send",
		"tasks.view", "tasks.create", "tasks.update", "chat.view", "messenger.view", "telephony.view", "funnels.view", "approvals.create",
	),
	// partner: no deals.* (partner dept works with leads/clients only)
	// partner sees all clients (общая база) and all dept leads (by funnel/department)
	// partner — только просмотр клиентов, без редактирования (обратная связь 20.07.2026).
	// partner: documents.create добавлен (ТЗ 04.07.2026, п.2.1): у партнёрского
	// отдела свои Excel-отчёты в scope 'partner'.
	"partner": permissionsForScope(ScopeDepartment,
		"feed.view", "leads.view", "leads.create", "leads.update", "clients.view",
		"documents.view", "documents.create",
		"tasks.view", "tasks.create", "tasks.update", "chat.view", "messenger.view", "telephony.view", "funnels.view", "approvals.create",
	),
	// operator (колл-центр, ТЗ «доработки CRM КУБ», п.5): лиды своего филиала —
	// новые нераспределённые и свои (заполнение «Краткой информации»,
	// передача в отдел продаж), мессенджер по своим лидам, звонки по своим
	// лидам, календарь встреч. Без сделок/воронок отделов, клиентов,
	// документов, финансов, сотрудников, пользователей, настроек, отчётов и
	// без удаления лидов.
	"operator": permissionsForScope(ScopeOwn,
		"leads.view", "leads.update", "messenger.view", "telephony.view",
	),
	// hr: employee/document management; no leads/deals/messenger.
	// Пользователи — только просмотр и блокировка, без создания/редактирования/
	// удаления (обратная связь 20.07.2026).
	"hr": append(
		permissionsForScope(ScopeDepartment,
			"feed.view",
			"users.view", "users.block",
			"documents.view", "documents.create", "documents.update", "documents.send", "documents.download",
			"tasks.view", "tasks.create", "tasks.update", "chat.view", "telephony.view", "approvals.create",
		),
		// branches.view — read-only список филиалов для карточки пользователя
		Permission{Action: "branches.view", Scope: ScopeAll},
	),
	// legal: clients (просмотр) + документы + мессенджер; no leads/deals.
	// Пользователями юрист не управляет (обратная связь 20.07.2026): users.* и
	// branches.view убраны, добавлен messenger.view.
	"legal": permissionsForScope(ScopeDepartment,
		"feed.view", "clients.view",
		"documents.view", "documents.create", "documents.update", "documents.send", "documents.download",
		"tasks.view", "tasks.create", "tasks.update", "chat.view", "messenger.view", "telephony.view", "approvals.create",
	),
}

func permissionsForScope(scope string, actions ...string) []Permission {
	out := make([]Permission, 0, len(actions))
	for _, action := range actions {
		out = append(out, Permission{Action: action, Scope: scope})
	}
	return out
}

func PermissionsForRole(roleCode string) []Permission {
	roleCode = NormalizeRoleCode(strings.TrimSpace(strings.ToLower(roleCode)))
	perms := baseRolePermissions[roleCode]
	out := make([]Permission, len(perms))
	copy(out, perms)
	return out
}

func PermissionAssignmentsForRole(roleCode string) []models.PermissionAssignment {
	perms := PermissionsForRole(roleCode)
	out := make([]models.PermissionAssignment, 0, len(perms))
	for _, perm := range perms {
		out = append(out, models.PermissionAssignment{Action: perm.Action, Scope: perm.Scope})
	}
	return out
}

func PermissionScopesForRole(roleCode string) map[string]string {
	return PermissionScopes(PermissionsForRole(roleCode))
}

func PermissionScopes(perms []Permission) map[string]string {
	out := map[string]string{}
	for _, perm := range perms {
		if ScopeRank(perm.Scope) >= ScopeRank(out[perm.Action]) {
			out[perm.Action] = perm.Scope
		}
	}
	return out
}

func HasPermission(roleCode, action string) bool {
	action = strings.TrimSpace(action)
	if action == "" {
		return true
	}
	for _, perm := range PermissionsForRole(roleCode) {
		if perm.Action == action {
			return true
		}
	}
	return false
}

func Can(user UserContext, action, resource string) bool {
	roleCode := strings.TrimSpace(user.RoleCode)
	if roleCode == "" {
		roleCode = RoleCodeByID(user.RoleID)
	}
	return HasPermission(roleCode, action)
}

func MenuSectionsForRole(roleCode string) []string {
	return MenuSectionsForScopes(PermissionScopesForRole(roleCode))
}

func MenuSectionsForScopes(scopes map[string]string) []string {
	items := []struct {
		action string
		key    string
	}{
		{"feed.view", "feed"},
		{"reports.view", "reports"},
		{"documents.view", "documents"},
		{"tasks.view", "tasks"},
		{"clients.view", "clients"},
		{"chat.view", "chat"},
		{"messenger.view", "messenger"},
		{"telephony.view", "telephony"},
		{"leads.view", "sales.leads"},
		{"deals.view", "sales.deals"},
		{"users.view", "settings.users"},
		{"branches.view", "settings.branches"},
		{"funnels.view", "settings.funnels"},
		{"approvals.view", "approvals"},
	}
	out := []string{}
	for _, item := range items {
		if _, ok := scopes[item.action]; ok {
			out = append(out, item.key)
		}
	}
	return out
}
