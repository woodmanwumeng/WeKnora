package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// FederationSpaceHandler serves the SynLink bot space endpoints. Route
// guards decide who may call each method.
type FederationSpaceHandler struct {
	spaces *federation.SpaceService
}

// NewFederationSpaceHandler returns nil when the space service is disabled.
func NewFederationSpaceHandler(spaces *federation.SpaceService) *FederationSpaceHandler {
	if spaces == nil {
		return nil
	}
	return &FederationSpaceHandler{spaces: spaces}
}

func (h *FederationSpaceHandler) fail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, federation.ErrInvalidSpace):
		_ = c.Error(apperrors.NewValidationError(err.Error()))
	case errors.Is(err, federation.ErrSpaceNotFound):
		_ = c.Error(apperrors.NewNotFoundError("bot space not found"))
	case errors.Is(err, federation.ErrHandleTaken):
		_ = c.Error(apperrors.NewConflictError("bot handle is already taken"))
	case errors.Is(err, federation.ErrFieldForbidden):
		_ = c.Error(apperrors.NewForbiddenError("only a system administrator may change this field"))
	default:
		logger.Errorf(c.Request.Context(), "Bot space request failed: %v", err)
		_ = c.Error(apperrors.NewInternalServerError("bot space request failed"))
	}
}

func respondSpaceOK(c *gin.Context, status int, data any) {
	c.JSON(status, gin.H{"success": true, "data": data})
}

// MyBots handles GET /auth/me/bots.
func (h *FederationSpaceHandler) MyBots(c *gin.Context) {
	ctx := c.Request.Context()
	userID, found := types.UserIDFromContext(ctx)
	if !found {
		_ = c.Error(apperrors.NewUnauthorizedError("authentication required"))
		return
	}
	bots, err := h.spaces.MyBots(ctx, userID)
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, bots)
}

// ListSpaces handles GET /federation/admin/spaces.
func (h *FederationSpaceHandler) ListSpaces(c *gin.Context) {
	spaces, err := h.spaces.ListSpaces(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, spaces)
}

// ListAutomations handles GET /federation/admin/automations.
func (h *FederationSpaceHandler) ListAutomations(c *gin.Context) {
	var filter federation.AdminAutomationFilter
	if rawTenant := strings.TrimSpace(c.Query("tenant_id")); rawTenant != "" {
		if tid, err := strconv.ParseUint(rawTenant, 10, 64); err == nil {
			filter.TenantID = tid
		}
	}
	if rawEnabled := strings.TrimSpace(strings.ToLower(c.Query("enabled"))); rawEnabled == "true" || rawEnabled == "false" {
		v := rawEnabled == "true"
		filter.Enabled = &v
	}
	filter.Keyword = c.Query("keyword")
	items, err := h.spaces.ListAdminAutomations(c.Request.Context(), filter)
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, items)
}

// PauseAutomation handles POST /federation/admin/automations/:id/pause.
func (h *FederationSpaceHandler) PauseAutomation(c *gin.Context) {
	if err := h.spaces.PauseAdminAutomation(c.Request.Context(), c.Param("id")); err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, gin.H{"paused": true})
}

// CreateSpace handles POST /federation/admin/spaces.
func (h *FederationSpaceHandler) CreateSpace(c *gin.Context) {
	ctx := c.Request.Context()
	var req federation.CreateSpaceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(apperrors.NewValidationError("invalid request body"))
		return
	}
	userID, _ := types.UserIDFromContext(ctx)
	space, err := h.spaces.CreateSpace(ctx, userID, req)
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusCreated, space)
}

// CheckHandle handles GET /federation/admin/spaces/handle-check.
func (h *FederationSpaceHandler) CheckHandle(c *gin.Context) {
	available, err := h.spaces.HandleAvailable(c.Request.Context(), c.Query("handle"))
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, gin.H{"available": available})
}

// DeleteSpace handles DELETE /federation/admin/spaces/:id.
func (h *FederationSpaceHandler) DeleteSpace(c *gin.Context) {
	tenantID, valid := parseTenantIDFromPath(c)
	if !valid {
		return
	}
	if err := h.spaces.DeleteSpace(c.Request.Context(), tenantID); err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// GetBotProfile handles GET /tenants/:id/bot-profile.
func (h *FederationSpaceHandler) GetBotProfile(c *gin.Context) {
	tenantID, valid := parseTenantIDFromPath(c)
	if !valid {
		return
	}
	profile, err := h.spaces.GetBotProfile(c.Request.Context(), tenantID)
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, profile)
}

// UpdateBotProfile handles PUT /tenants/:id/bot-profile.
func (h *FederationSpaceHandler) UpdateBotProfile(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, valid := parseTenantIDFromPath(c)
	if !valid {
		return
	}
	var req federation.UpdateBotProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(apperrors.NewValidationError("invalid request body"))
		return
	}
	profile, err := h.spaces.UpdateBotProfile(ctx, tenantID, req, types.IsSystemAdminFromContext(ctx))
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, profile)
}

// GetCoordinator handles GET /tenants/:id/coordinator.
func (h *FederationSpaceHandler) GetCoordinator(c *gin.Context) {
	tenantID, valid := parseTenantIDFromPath(c)
	if !valid {
		return
	}
	view, err := h.spaces.GetCoordinator(c.Request.Context(), tenantID)
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, view)
}

// UpdateCoordinator handles PUT /tenants/:id/coordinator.
func (h *FederationSpaceHandler) UpdateCoordinator(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, valid := parseTenantIDFromPath(c)
	if !valid {
		return
	}
	var req federation.UpdateCoordinatorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(apperrors.NewValidationError("invalid request body"))
		return
	}
	view, err := h.spaces.UpdateCoordinator(ctx, tenantID, req, types.IsSystemAdminFromContext(ctx))
	if err != nil {
		h.fail(c, err)
		return
	}
	respondSpaceOK(c, http.StatusOK, view)
}
