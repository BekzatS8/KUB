package authz

const (
	RoleSales       = 10
	// RoleOperator — оператор колл-центра (ТЗ «доработки CRM КУБ», п.5):
	// первичная обработка лидов и передача в отдел продаж, без сделок,
	// документов, клиентов и настроек.
	RoleOperator    = 95
	RoleControl     = 30 // quality_control
	RoleManagement  = 40
	RoleSystemAdmin = 50
	RoleVisa        = 60
	RolePartner     = 70
	RoleHR          = 80
	RoleLegal       = 90

	// Backward-compatible alias: historically id=50 was treated as admin-staff.
	RoleAdminStaff = RoleSystemAdmin
)

type RoleMeta struct {
	ID             int
	Code           string
	LegacyName     string
	DisplayName    string
	IsSystemRole   bool
	IsBusinessRole bool
	ReadOnly       bool
}

var Roles = map[int]RoleMeta{
	RoleSales: {
		ID:             RoleSales,
		Code:           "sales",
		LegacyName:     "sales",
		DisplayName:    "Менеджер по продажам (МОП)",
		IsBusinessRole: true,
	},
	RoleOperator: {
		ID:             RoleOperator,
		Code:           "operator",
		LegacyName:     "operator",
		DisplayName:    "Оператор (колл-центр)",
		IsBusinessRole: true,
	},
	RoleControl: {
		ID:             RoleControl,
		Code:           "quality_control",
		LegacyName:     "audit",
		DisplayName:    "Отдел контроля качества",
		IsBusinessRole: true,
		ReadOnly:       true,
	},
	RoleManagement: {
		ID:             RoleManagement,
		Code:           "management",
		LegacyName:     "management",
		DisplayName:    "Руководство",
		IsBusinessRole: true,
	},
	RoleSystemAdmin: {
		ID:          RoleSystemAdmin,
		Code:        "admin",
		LegacyName:  "admin",
		DisplayName: "Администратор",
		IsSystemRole: true,
	},
	RoleVisa: {
		ID:             RoleVisa,
		Code:           "visa",
		LegacyName:     "visa",
		DisplayName:    "Отдел сопровождения клиентов (ОСК)",
		IsBusinessRole: true,
	},
	RolePartner: {
		ID:             RolePartner,
		Code:           "partner",
		LegacyName:     "partner",
		DisplayName:    "Менеджер по партнёрам",
		IsBusinessRole: true,
	},
	RoleHR: {
		ID:             RoleHR,
		Code:           "hr",
		LegacyName:     "hr",
		DisplayName:    "Отдел кадров",
		IsBusinessRole: true,
	},
	RoleLegal: {
		ID:             RoleLegal,
		Code:           "legal",
		LegacyName:     "legal",
		DisplayName:    "Офис-менеджер",
		IsBusinessRole: true,
	},
}

func NormalizeRoleCode(code string) string {
	switch code {
	case "system_admin", "admin_staff", "admin":
		return "admin"
	case "leadership", "manager", "management":
		return "management"
	case "control", "audit", "quality_control":
		return "quality_control"
	default:
		return code
	}
}

func RoleCodeByID(roleID int) string {
	if meta, ok := Roles[roleID]; ok {
		return meta.Code
	}
	return ""
}

func IsKnownRole(roleID int) bool {
	_, ok := Roles[roleID]
	return ok
}

func IsElevated(roleID int) bool {
	return roleID == RoleManagement || roleID == RoleControl || roleID == RoleSystemAdmin
}

func IsReadOnly(roleID int) bool {
	return roleID == RoleControl
}

func IsFullAccess(roleID int) bool {
	return roleID == RoleManagement || roleID == RoleSystemAdmin
}

func CanManageSystem(roleID int) bool {
	return roleID == RoleSystemAdmin
}

func CanAssignRoles(roleID int) bool {
	return roleID == RoleSystemAdmin
}

func CanAccessLogs(roleID int) bool {
	return roleID == RoleSystemAdmin
}

func CanManageIntegrations(roleID int) bool {
	return IsKnownRole(roleID)
}

func CanViewLeadershipData(roleID int) bool {
	return roleID == RoleManagement || roleID == RoleSystemAdmin
}

func CanViewAllBusinessData(roleID int) bool {
	return roleID == RoleManagement || roleID == RoleControl || roleID == RoleSystemAdmin
}

func CanHardDeleteBusinessEntity(roleID int) bool {
	return roleID == RoleSystemAdmin
}

func CanArchiveBusinessEntity(roleID int) bool {
	if roleID == RoleSystemAdmin {
		return true
	}

	role, ok := Roles[roleID]
	if !ok {
		return false
	}

	return role.IsBusinessRole && !role.ReadOnly
}

func CanAccessAllBusinessDataIncludingAdmin(roleID int) bool {
	return CanViewAllBusinessData(roleID) || roleID == RoleSystemAdmin
}

// CanViewUsers returns true for roles that have users.view permission.
// This matches baseRolePermissions in permissions.go: management, admin,
// quality_control (read-only), hr, and legal all carry users.view.
func CanViewUsers(roleID int) bool {
	switch roleID {
	case RoleManagement, RoleSystemAdmin, RoleControl, RoleHR, RoleLegal:
		return true
	default:
		return false
	}
}

func CanProcessDocuments(roleID int) bool {
	// quality_control (RoleControl) is a read-only observer — excluded here.
	return roleID == RoleManagement || roleID == RoleSystemAdmin ||
		roleID == RoleVisa || roleID == RolePartner ||
		roleID == RoleHR || roleID == RoleLegal
}

// CanSubmitDocument — кто может отправить документ на проверку. Это базовое
// действие для любого, кто работает с документами: создаёт (sales/visa/partner)
// ИЛИ редактирует (management/quality_control/hr/legal/admin) их. Раньше сабмит
// требовал строго documents.update, из-за чего менеджер по продажам (только
// documents.create) получал 403. Реальная граница доступа — доступ к сделке
// документа (проверяется в сервисе) и статус draft.
func CanSubmitDocument(roleID int) bool {
	code := RoleCodeByID(roleID)
	return HasPermission(code, "documents.create") || HasPermission(code, "documents.update")
}

func CanWorkWithLeads(roleID int) bool {
	switch roleID {
	case RoleSales, RoleManagement, RoleSystemAdmin, RoleVisa, RolePartner, RoleOperator:
		return true
	default:
		return false
	}
}

func CanAccessTasks(roleID int) bool {
	switch roleID {
	case RoleManagement, RoleControl, RoleSales, RoleSystemAdmin, RoleVisa, RolePartner, RoleHR, RoleLegal:
		return true
	default:
		return false
	}
}

func CanUseChat(roleID int) bool {
	switch roleID {
	case RoleManagement, RoleSystemAdmin:
		return true
	case RoleControl, RoleSales, RoleVisa, RolePartner, RoleHR, RoleLegal:
		return true
	default:
		return false
	}
}

func CanSendChatMessage(roleID int) bool {
	return CanUseChat(roleID)
}

func CanWriteChat(roleID int) bool {
	return CanUseChat(roleID)
}

func CanStartPersonalChat(roleID int) bool {
	return CanUseChat(roleID)
}

func CanMarkReadChat(roleID int) bool {
	return CanUseChat(roleID)
}

func CanCreateChatGroup(roleID int) bool {
	return CanUseChat(roleID)
}

func CanViewChatParticipantProfile(roleID int) bool {
	return CanUseChat(roleID)
}

// CanManageFunnels controls who may create/edit/delete funnels, stages, and
// funnel transition rules. Only system admins can do this — per the role matrix
// "Руководство" (management) may NOT edit/add/delete/reorder funnels (view only).
func CanManageFunnels(roleID int) bool {
	return roleID == RoleSystemAdmin
}

// IsOperator — роль оператора колл-центра.
func IsOperator(roleID int) bool { return roleID == RoleOperator }

// CanMoveLeadBetweenDepartments — перенос лида в воронку другого отдела из
// карточки: только руководство и админ (ТЗ «доработки CRM КУБ», вопросы к
// заказчику). Оператор передаёт лид в продажи отдельной кнопкой.
func CanMoveLeadBetweenDepartments(roleID int) bool {
	return roleID == RoleManagement || roleID == RoleSystemAdmin
}
