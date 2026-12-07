package handlers

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/repositories"
	"turcompany/internal/services"
)

type BranchHandler struct {
	branchService services.BranchService
	userService   services.UserService
}

func NewBranchHandler(branchService services.BranchService, userService services.UserService) *BranchHandler {
	return &BranchHandler{branchService: branchService, userService: userService}
}

func (h *BranchHandler) List(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !authz.IsKnownRole(roleID) {
		forbidden(c, "Forbidden")
		return
	}
	if roleID != authz.RoleSystemAdmin && roleID != authz.RoleManagement {
		me, err := h.userService.GetUserByID(userID)
		if err != nil || me == nil || me.BranchID == nil {
			forbidden(c, "Forbidden")
			return
		}
		branch, err := h.branchService.GetBranchByID(*me.BranchID)
		if err != nil || branch == nil {
			notFound(c, ValidationFailed, "Branch not found")
			return
		}
		c.JSON(http.StatusOK, []*models.Branch{branch})
		return
	}
	branches, err := h.branchService.ListBranches()
	if err != nil {
		internalError(c, "Failed to list branches")
		return
	}
	c.JSON(http.StatusOK, branches)
}

func (h *BranchHandler) GetByID(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if !authz.IsKnownRole(roleID) {
		forbidden(c, "Forbidden")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid branch ID")
		return
	}

	if roleID != authz.RoleSystemAdmin && roleID != authz.RoleManagement {
		me, err := h.userService.GetUserByID(userID)
		if err != nil || me == nil {
			unauthorized(c, "Unauthorized")
			return
		}
		if me.BranchID == nil || *me.BranchID != id {
			forbidden(c, "Forbidden")
			return
		}
	}

	branch, err := h.branchService.GetBranchByID(id)
	if err != nil || branch == nil {
		notFound(c, ValidationFailed, "Branch not found")
		return
	}
	c.JSON(http.StatusOK, branch)
}

func (h *BranchHandler) Create(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Only system admin can manage branches")
		return
	}
	var req struct {
		Name     string `json:"name"`
		Code     string `json:"code"`
		Address  string `json:"address"`
		Phone    string `json:"phone"`
		Email    string `json:"email"`
		IsActive *bool  `json:"is_active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid branch payload")
		return
	}
	if req.Name == "" || req.Code == "" {
		badRequest(c, "name and code are required")
		return
	}
	branch := &models.Branch{Name: req.Name, Code: req.Code, Address: req.Address, Phone: req.Phone, Email: req.Email, IsActive: true}
	if req.IsActive != nil {
		branch.IsActive = *req.IsActive
	}
	if err := h.branchService.CreateBranch(branch); err != nil {
		log.Printf("Create branch error: %v", err)
		internalError(c, "Failed to create branch")
		return
	}
	c.JSON(http.StatusCreated, branch)
}

func (h *BranchHandler) Update(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Only system admin can manage branches")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid branch ID")
		return
	}
	var req models.Branch
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Invalid branch payload")
		return
	}
	req.ID = id
	if err := h.branchService.UpdateBranch(&req); err != nil {
		internalError(c, "Failed to update branch")
		return
	}
	updated, _ := h.branchService.GetBranchByID(id)
	c.JSON(http.StatusOK, updated)
}

func (h *BranchHandler) Delete(c *gin.Context) {
	_, roleID := getUserAndRole(c)
	if roleID != authz.RoleSystemAdmin {
		forbidden(c, "Only system admin can manage branches")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Invalid branch ID")
		return
	}
	if _, err := h.branchService.GetBranchByID(id); err != nil {
		notFound(c, NotFoundCode, "Филиал не найден")
		return
	}
	// ?move_to=ID — перенести всё привязанное к филиалу в другой филиал и
	// удалить. Без него филиал с данными не удаляется: в ответе 409 —
	// что именно к нему привязано.
	var target *int
	if raw := c.Query("move_to"); raw != "" {
		t, err := strconv.Atoi(raw)
		if err != nil || t <= 0 || t == id {
			badRequest(c, "Выберите другой филиал, куда перенести данные")
			return
		}
		if _, err := h.branchService.GetBranchByID(t); err != nil {
			badRequest(c, "Филиал, куда переносить данные, не найден")
			return
		}
		target = &t
	}
	if err := h.branchService.DeleteBranchMovingTo(id, target); err != nil {
		if errors.Is(err, repositories.ErrBranchInUse) {
			usage, _ := h.branchService.BranchUsage(id)
			c.JSON(http.StatusConflict, gin.H{
				"error_code": ConflictCode,
				"message":    "К филиалу привязаны данные — выберите филиал, куда их перенести",
				"usage":      usage,
			})
			return
		}
		log.Printf("[branches][delete][err] id=%d move_to=%v: %v", id, target, err)
		internalError(c, "Не удалось удалить филиал")
		return
	}
	log.Printf("[branches][delete] id=%d move_to=%v", id, target)
	c.JSON(http.StatusOK, gin.H{"message": "Branch deleted"})
}
