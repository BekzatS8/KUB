package handlers

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/repositories"
	"turcompany/internal/services"
)

type LeadHandler struct {
	Service leadService
}

type leadService interface {
	Create(lead *models.Leads, userID, roleID int) (int64, error)
	Update(lead *models.Leads, userID, roleID int) error
	GetByID(id int, userID, roleID int) (*models.Leads, error)
	GetByIDWithArchiveScope(id int, userID, roleID int, scope repositories.ArchiveScope) (*models.Leads, error)
	Delete(id int, userID, roleID int) error
	ListForRole(userID, roleID, limit, offset int, scope repositories.ArchiveScope, filter repositories.LeadListFilter) ([]*models.Leads, error)
	ListMyWithArchiveScope(ownerID, limit, offset int, scope repositories.ArchiveScope) ([]*models.Leads, error)
	ListMyWithFilterAndArchiveScope(ownerID, limit, offset int, scope repositories.ArchiveScope, filter repositories.LeadListFilter) ([]*models.Leads, error)
	AssignOwner(id, assigneeID, userID, roleID int) error
	UpdateStatus(id int, to string, userID, roleID int) error
	MoveToStage(id, stageID, userID, roleID int) error
	ArchiveLead(id, userID, roleID int, reason string) error
	UnarchiveLead(id, userID, roleID int) error
	ConvertLeadToDeal(leadID int, amount float64, currency string, ownerID, userID, roleID int, clientID int, clientType string) (*models.Deals, error)
	ConvertLeadToDealWithClientData(leadID int, amount float64, currency string, ownerID, userID, roleID int, clientData *models.Client) (*models.Deals, error)
}

type leadPaginationService interface {
	ListForRoleWithTotal(userID, roleID, limit, offset int, scope repositories.ArchiveScope, filter repositories.LeadListFilter) ([]*models.Leads, int, error)
	ListMyWithFilterAndArchiveScopeAndTotal(ownerID, limit, offset int, scope repositories.ArchiveScope, filter repositories.LeadListFilter) ([]*models.Leads, int, error)
}

func NewLeadHandler(service *services.LeadService) *LeadHandler {
	return &LeadHandler{Service: service}
}

func (h *LeadHandler) Create(c *gin.Context) {
	var lead models.Leads
	if err := c.ShouldBindJSON(&lead); err != nil {
		badRequest(c, "Invalid payload")
		return
	}

	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "Read-only role")
		return
	}

	// статус по умолчанию, owner и финальная логика — внутри сервиса
	if lead.Status == "" {
		lead.Status = "new"
	}

	id, err := h.Service.Create(&lead, userID, roleID)
	if err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, err.Error())
			return
		}
		internalError(c, "Failed to create lead")
		return
	}
	lead.ID = int(id)
	c.JSON(http.StatusCreated, lead)
}

func (h *LeadHandler) Update(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "Read-only role")
		return
	}

	current, err := h.Service.GetByID(id, userID, roleID)
	if err != nil || current == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}

	var body models.Leads
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	body.ID = id
	if err := h.Service.Update(&body, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, err.Error())
			return
		}
		internalError(c, "Failed to update lead")
		return
	}
	updated, _ := h.Service.GetByID(id, userID, roleID)
	c.JSON(200, updated)
}

func (h *LeadHandler) GetByID(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	userID, roleID := getUserAndRole(c)
	// Карточка открывает и архивные лиды — как у сделок: из «Лиды → Архив»
	// ссылка вела на «Лид не найден» (замечание 21.12.2026).
	var lead *models.Leads
	if a, ok := h.Service.(interface {
		GetByIDWithArchiveScope(id int, userID, roleID int, scope repositories.ArchiveScope) (*models.Leads, error)
	}); ok {
		lead, err = a.GetByIDWithArchiveScope(id, userID, roleID, repositories.ArchiveScopeAll)
	} else {
		lead, err = h.Service.GetByID(id, userID, roleID)
	}
	if err != nil || lead == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		// Лид объединён с другим — карточка откроет основной лид (ссылки из
		// мессенджера и уведомлений на влитый лид, замечание 20.11.2026).
		if m, ok := h.Service.(interface{ MergedInto(int) int }); ok && err == nil {
			if target := m.MergedInto(id); target > 0 {
				writeErrorWithDetails(c, http.StatusNotFound, LeadNotFoundCode, "Lead merged", gin.H{"merged_into_id": target})
				return
			}
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}
	c.JSON(200, lead)
}

func (h *LeadHandler) Delete(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	userID, roleID := getUserAndRole(c)
	if !authz.CanHardDeleteBusinessEntity(roleID) {
		forbidden(c, "Forbidden")
		return
	}

	lead, err := h.Service.GetByIDWithArchiveScope(id, userID, roleID, repositories.ArchiveScopeAll)
	if err != nil || lead == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}

	if err := h.Service.Delete(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, err.Error())
			return
		}
		internalError(c, "Failed to delete lead")
		return
	}
	c.Status(204)
}

type archiveLeadRequest struct {
	Reason string `json:"reason"`
}

func (h *LeadHandler) Archive(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	var req archiveLeadRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		badRequest(c, "Invalid payload")
		return
	}
	userID, roleID := getUserAndRole(c)
	if err := h.Service.ArchiveLead(id, userID, roleID, req.Reason); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, err.Error())
			return
		}
		if errors.Is(err, services.ErrLeadNotFound) {
			notFound(c, LeadNotFoundCode, "Lead not found")
			return
		}
		internalError(c, "Failed to archive lead")
		return
	}
	updated, _ := h.Service.GetByIDWithArchiveScope(id, userID, roleID, repositories.ArchiveScopeAll)
	c.JSON(http.StatusOK, updated)
}

func (h *LeadHandler) Unarchive(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	userID, roleID := getUserAndRole(c)
	if err := h.Service.UnarchiveLead(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, err.Error())
			return
		}
		if errors.Is(err, services.ErrLeadNotFound) {
			notFound(c, LeadNotFoundCode, "Lead not found")
			return
		}
		if errors.Is(err, services.ErrNotArchived) {
			badRequest(c, "Lead is not archived")
			return
		}
		internalError(c, "Failed to unarchive lead")
		return
	}
	updated, _ := h.Service.GetByID(id, userID, roleID)
	c.JSON(http.StatusOK, updated)
}

// --- Assign ---
type assignLeadRequest struct {
	AssigneeID int    `json:"assignee_id" binding:"required"`
	Comment    string `json:"comment"`
}

func (h *LeadHandler) Assign(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	var req assignLeadRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}

	actorID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "Read-only role")
		return
	}

	lead, err := h.Service.GetByID(id, actorID, roleID)
	if err != nil || lead == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}

	if err := h.Service.AssignOwner(id, req.AssigneeID, actorID, roleID); err != nil {
		writeLeadOwnerError(c, err, "Failed to assign lead")
		return
	}
	updated, _ := h.Service.GetByID(id, actorID, roleID)
	c.JSON(http.StatusOK, updated)
}

// --- UpdateStatus ---
type updateLeadStatusRequest struct {
	To      string `json:"to" binding:"required"`
	Comment string `json:"comment"`
}

// Restore возвращает лид из корзины (ТЗ 04.07.2026, п.7.1; только админ).
func (h *LeadHandler) Restore(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	userID, roleID := getUserAndRole(c)
	svc, ok := h.Service.(*services.LeadService)
	if !ok {
		internalError(c, "Restore is not supported")
		return
	}
	if err := svc.RestoreLead(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		internalError(c, "Failed to restore lead")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Purge окончательно удаляет лид из корзины (только админ).
func (h *LeadHandler) Purge(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	userID, roleID := getUserAndRole(c)
	svc, ok := h.Service.(*services.LeadService)
	if !ok {
		internalError(c, "Purge is not supported")
		return
	}
	if err := svc.PurgeLead(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		internalError(c, "Failed to purge lead")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type moveLeadStageRequest struct {
	StageID int `json:"stage_id" binding:"required"`
}

// Move moves a lead to another stage of its funnel (kanban drag&drop,
// ТЗ 04.07.2026, п.1.1).
func (h *LeadHandler) Move(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	var req moveLeadStageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}

	userID, roleID := getUserAndRole(c)
	if err := h.Service.MoveToStage(id, req.StageID, userID, roleID); err != nil {
		switch {
		case errors.Is(err, services.ErrForbidden), errors.Is(err, services.ErrReadOnly):
			forbidden(c, "Forbidden")
		case errors.Is(err, services.ErrLeadNotFound):
			notFound(c, LeadNotFoundCode, "Lead not found")
		case errors.Is(err, repositories.ErrLeadStageMismatch):
			conflict(c, InvalidStatusCode, "Stage does not belong to lead funnel")
		default:
			internalError(c, "Failed to move lead")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (h *LeadHandler) UpdateStatus(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	var req updateLeadStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}

	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "Read-only role")
		return
	}

	lead, err := h.Service.GetByID(id, userID, roleID)
	if err != nil || lead == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}

	if req.To == "converted" {
		badRequest(c, "Use /leads/:id/convert for conversion")
		return
	}

	if err := h.Service.UpdateStatus(id, req.To, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, err.Error())
			return
		}
		badRequest(c, "Failed to update lead status")
		return
	}

	updated, _ := h.Service.GetByID(id, userID, roleID)
	c.JSON(http.StatusOK, updated)
}

// --- Convert ---
type ConvertLeadByIDRequest struct {
	Amount     float64 `json:"amount" binding:"required" example:"50000"`
	Currency   string  `json:"currency" binding:"required" example:"USD"`
	ClientID   int     `json:"client_id" binding:"required" example:"1"`
	ClientType string  `json:"client_type" binding:"required" example:"individual"`
}

type ConvertLeadWithClientRequest struct {
	Amount            float64 `json:"amount" binding:"required" example:"50000"`
	Currency          string  `json:"currency" binding:"required" example:"USD"`
	ClientType        string  `json:"client_type" binding:"required" example:"individual"`
	ClientName        string  `json:"client_name" binding:"required"`
	ClientBinIin      string  `json:"client_bin_iin"`
	ClientAddress     string  `json:"client_address"`
	ClientContactInfo string  `json:"client_contact_info"`
	Phone             string  `json:"phone"`
	Email             string  `json:"email"`

	CompanyName        string `json:"company_name"`
	Bin                string `json:"bin"`
	LegalAddress       string `json:"legal_address"`
	ContactPersonName  string `json:"contact_person_name"`
	ContactPersonPhone string `json:"contact_person_phone"`
	ContactPersonEmail string `json:"contact_person_email"`
}

func (h *LeadHandler) ConvertToDeal(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "Read-only role")
		return
	}
	lead, err := h.Service.GetByID(id, userID, roleID)
	if err != nil || lead == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}

	var req ConvertLeadByIDRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if req.Amount <= 0 || strings.TrimSpace(req.Currency) == "" || req.ClientID <= 0 || strings.TrimSpace(req.ClientType) == "" {
		badRequest(c, "Invalid payload")
		return
	}

	deal, convErr := h.Service.ConvertLeadToDeal(id, req.Amount, req.Currency, lead.OwnerID, userID, roleID, req.ClientID, req.ClientType)
	if convErr != nil {
		log.Printf(
			"lead conversion failed: lead_id=%d user_id=%d role_id=%d client_id=%d client_type=%q err=%v",
			id, userID, roleID, req.ClientID, req.ClientType, convErr,
		)
		if errors.Is(convErr, services.ErrClientNotFound) {
			notFound(c, ClientNotFoundCode, "Client not found")
			return
		}
		if isLeadConversionBadRequestError(convErr) {
			badRequest(c, convErr.Error())
			return
		}
		if errors.Is(convErr, services.ErrDealAlreadyExists) && deal != nil {
			c.JSON(http.StatusConflict, deal)
			return
		}
		internalError(c, convErr.Error())
		return
	}
	c.JSON(201, deal)
}

func (h *LeadHandler) ConvertToDealWithClient(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}

	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "Read-only role")
		return
	}
	lead, err := h.Service.GetByID(id, userID, roleID)
	if err != nil || lead == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		notFound(c, LeadNotFoundCode, "Lead not found")
		return
	}

	var req ConvertLeadWithClientRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid payload")
		return
	}
	if req.Amount <= 0 || strings.TrimSpace(req.Currency) == "" || strings.TrimSpace(req.ClientType) == "" {
		badRequest(c, "Invalid payload")
		return
	}
	client, mapErr := buildClientFromConvertWithClientRequest(req)
	if mapErr != nil {
		badRequest(c, "Invalid payload")
		return
	}
	deal, convErr := h.Service.ConvertLeadToDealWithClientData(id, req.Amount, req.Currency, lead.OwnerID, userID, roleID, client)
	if convErr != nil {
		log.Printf(
			"lead conversion with client failed: lead_id=%d user_id=%d role_id=%d client_id=%d client_type=%q err=%v",
			id, userID, roleID, 0, req.ClientType, convErr,
		)
		if isLeadConversionBadRequestError(convErr) {
			badRequest(c, convErr.Error())
			return
		}
		if errors.Is(convErr, services.ErrDealAlreadyExists) && deal != nil {
			c.JSON(http.StatusConflict, deal)
			return
		}
		internalError(c, convErr.Error())
		return
	}
	c.JSON(201, deal)
}

func isLeadConversionBadRequestError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, services.ErrClientTypeRequired) || errors.Is(err, services.ErrClientTypeMismatch) {
		return true
	}
	errText := err.Error()
	return strings.Contains(errText, "invalid client_type") ||
		strings.Contains(errText, "lead is not in a convertible status") ||
		strings.Contains(errText, "client_type is required") ||
		strings.Contains(errText, "client_type does not match")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func buildClientFromConvertWithClientRequest(req ConvertLeadWithClientRequest) (*models.Client, error) {
	clientType := strings.ToLower(strings.TrimSpace(req.ClientType))
	if clientType == "" {
		return nil, services.ErrClientTypeRequired
	}
	client := &models.Client{ClientType: clientType, ContactInfo: req.ClientContactInfo}
	switch clientType {
	case models.ClientTypeLegal:
		client.Name = firstNonEmpty(req.CompanyName, req.ClientName)
		client.BinIin = firstNonEmpty(req.Bin, req.ClientBinIin)
		client.Address = firstNonEmpty(req.LegalAddress, req.ClientAddress)
		client.Phone = firstNonEmpty(req.ContactPersonPhone, req.Phone)
		client.Email = firstNonEmpty(req.ContactPersonEmail, req.Email)
		client.LegalProfile = &models.ClientLegalProfile{
			CompanyName:        firstNonEmpty(req.CompanyName, req.ClientName),
			BIN:                firstNonEmpty(req.Bin, req.ClientBinIin),
			LegalAddress:       firstNonEmpty(req.LegalAddress, req.ClientAddress),
			ContactPersonName:  strings.TrimSpace(req.ContactPersonName),
			ContactPersonPhone: firstNonEmpty(req.ContactPersonPhone, req.Phone),
			ContactPersonEmail: firstNonEmpty(req.ContactPersonEmail, req.Email),
		}
	case models.ClientTypeIndividual:
		client.Name = strings.TrimSpace(req.ClientName)
		client.BinIin = strings.TrimSpace(req.ClientBinIin)
		client.Address = strings.TrimSpace(req.ClientAddress)
		client.Phone = strings.TrimSpace(req.Phone)
		client.Email = strings.TrimSpace(req.Email)
	default:
		return nil, errors.New("invalid client_type")
	}
	if strings.TrimSpace(client.Name) == "" {
		return nil, errors.New("client name is required")
	}
	return client, nil
}

func (h *LeadHandler) List(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	// sales is NOT blocked here: ListForRole resolves their scope to own
	// department/branch, so they get their leads instead of a 403 banner
	// (ТЗ 04.07.2026, п.10.b).

	paginate := isPaginatedMode(c)
	page := 1
	size := 100
	if paginate {
		page, size = normalizedPageAndSize(c)
	} else {
		page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
		size, _ = strconv.Atoi(c.DefaultQuery("size", "100"))
		if page < 1 {
			page = 1
		}
		if size < 1 {
			size = 100
		}
	}
	offset := offsetFromPage(page, size)

	scope, ok := archiveScopeFromQuery(c)
	if !ok {
		badRequest(c, "Invalid archive filter")
		return
	}
	filter, err := leadListFilterFromQuery(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}

	if paginate {
		pSvc, ok := h.Service.(leadPaginationService)
		if !ok {
			internalError(c, "Pagination is not supported")
			return
		}
		leads, total, err := pSvc.ListForRoleWithTotal(userID, roleID, size, offset, scope, filter)
		if err != nil {
			if errors.Is(err, services.ErrForbidden) {
				forbidden(c, "Forbidden")
				return
			}
			log.Printf("lead list failed: user_id=%d role_id=%d scope=%s filter=%+v err=%v", userID, roleID, scope, filter, err)
			internalError(c, "Failed to list leads")
			return
		}
		c.JSON(http.StatusOK, models.PaginatedResponse[*models.Leads]{Items: leads, Pagination: buildPaginationMeta(page, size, total)})
		return
	}

	leads, err := h.Service.ListForRole(userID, roleID, size, offset, scope, filter)
	if err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		log.Printf("lead list failed: user_id=%d role_id=%d scope=%s filter=%+v err=%v", userID, roleID, scope, filter, err)
		internalError(c, "Failed to list leads")
		return
	}
	c.JSON(http.StatusOK, leads)
}

// GET /leads/my?page=&size=
func (h *LeadHandler) ListMy(c *gin.Context) {
	userID, _ := getUserAndRole(c)

	paginate := isPaginatedMode(c)
	page := 1
	size := 100
	if paginate {
		page, size = normalizedPageAndSize(c)
	} else {
		page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
		size, _ = strconv.Atoi(c.DefaultQuery("size", "100"))
		if page < 1 {
			page = 1
		}
		if size < 1 {
			size = 100
		}
	}
	offset := offsetFromPage(page, size)

	scope, ok := archiveScopeFromQuery(c)
	if !ok {
		badRequest(c, "Invalid archive filter")
		return
	}
	filter, err := leadListFilterFromQuery(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}

	if paginate {
		pSvc, ok := h.Service.(leadPaginationService)
		if !ok {
			internalError(c, "Pagination is not supported")
			return
		}
		leads, total, err := pSvc.ListMyWithFilterAndArchiveScopeAndTotal(userID, size, offset, scope, filter)
		if err != nil {
			if errors.Is(err, services.ErrForbidden) {
				forbidden(c, "Forbidden")
				return
			}
			log.Printf("lead list my failed: user_id=%d scope=%s filter=%+v err=%v", userID, scope, filter, err)
			internalError(c, "Failed to list leads")
			return
		}
		c.JSON(http.StatusOK, models.PaginatedResponse[*models.Leads]{Items: leads, Pagination: buildPaginationMeta(page, size, total)})
		return
	}

	leads, err := h.Service.ListMyWithFilterAndArchiveScope(userID, size, offset, scope, filter)
	if err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		log.Printf("lead list my failed: user_id=%d scope=%s filter=%+v err=%v", userID, scope, filter, err)
		internalError(c, "Failed to list leads")
		return
	}
	c.JSON(http.StatusOK, leads)
}

func leadListFilterFromQuery(c *gin.Context) (repositories.LeadListFilter, error) {
	filter := repositories.LeadListFilter{}
	filter.Query = strings.TrimSpace(c.Query("q"))
	filter.Status = strings.ToLower(strings.TrimSpace(c.Query("status")))
	if filter.Status != "" && !isAllowedLeadStatus(filter.Status) {
		return repositories.LeadListFilter{}, errors.New("Invalid status")
	}
	filter.StatusGroup = strings.ToLower(strings.TrimSpace(c.Query("status_group")))
	if filter.StatusGroup != "" && filter.StatusGroup != "active" && filter.StatusGroup != "closed" && filter.StatusGroup != "all" {
		return repositories.LeadListFilter{}, errors.New("Invalid status_group")
	}
	filter.NoDeal = c.Query("no_deal") == "1" || c.Query("no_deal") == "true"
	filter.FunnelID, _ = strconv.Atoi(c.Query("funnel_id"))
	filter.StageID, _ = strconv.Atoi(c.Query("stage_id"))
	filter.OwnerID, _ = strconv.Atoi(c.Query("owner_id"))
	filter.OwnerScope = strings.ToLower(strings.TrimSpace(c.Query("owner")))
	switch filter.OwnerScope {
	case "", "all", "mine", "own", "new":
	default:
		return repositories.LeadListFilter{}, errors.New("Invalid owner")
	}
	filter.ViewerID, _ = getUserAndRole(c)
	// source=whatsapp или несколько каналов через запятую, как на доске.
	sources := []string{}
	for _, src := range strings.Split(strings.ToLower(c.Query("source")), ",") {
		if src = strings.TrimSpace(src); src == "" {
			continue
		}
		switch src {
		case "whatsapp", "telegram", "instagram", "web", "website", "site", "phone", "binotel", "manual":
			sources = append(sources, src)
		default:
			return repositories.LeadListFilter{}, errors.New("Invalid source")
		}
	}
	switch len(sources) {
	case 0:
	case 1:
		filter.Source = sources[0]
	default:
		filter.Sources = sources
	}
	filter.SortBy = strings.ToLower(strings.TrimSpace(c.Query("sort_by")))
	switch filter.SortBy {
	case "", "created_at", "status", "title", "phone", "source", "branch", "stage", "owner":
	default:
		return repositories.LeadListFilter{}, errors.New("Invalid sort_by")
	}
	filter.Order = strings.ToLower(strings.TrimSpace(c.Query("order")))
	if filter.Order != "" && filter.Order != "asc" && filter.Order != "desc" {
		return repositories.LeadListFilter{}, errors.New("Invalid order")
	}
	if raw := strings.TrimSpace(c.Query("branch_id")); raw != "" {
		branchID, err := strconv.Atoi(raw)
		if err != nil || branchID <= 0 {
			return repositories.LeadListFilter{}, errors.New("Invalid branch_id")
		}
		filter.BranchID = &branchID
	}
	return filter, nil
}

func isAllowedLeadStatus(status string) bool {
	switch status {
	case "new", "in_progress", "confirmed", "converted", "cancelled":
		return true
	default:
		return false
	}
}
