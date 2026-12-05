package handler

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/handler/dto"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type federationService interface {
	Exchange(ctx context.Context, assertion string) (*types.LoginResponse, error)
	Provision(ctx context.Context, assertion string) (*federation.ProvisionResult, error)
	SSO(ctx context.Context, ticket string) (*types.OIDCCallbackResponse, error)
}

// embeddedRedirect limits where an SSO login may land: the box-im management
// page embeds WeKnora under /embedded/{tenantId}/{page}. Anything else falls
// back to the frontend root so the ticket cannot be used as an open redirect.
var embeddedRedirect = regexp.MustCompile(`^/embedded/[0-9]{1,19}(/[A-Za-z0-9_-]+)*$`)

// ssoLanding returns the frontend path an SSO login lands on.
func ssoLanding(c *gin.Context) string {
	redirect := strings.TrimSpace(c.Query("redirect"))
	if redirect == "" {
		return "/"
	}
	if !embeddedRedirect.MatchString(redirect) {
		logger.Warnf(c.Request.Context(), "Federation SSO ignored redirect outside /embedded/")
		return "/"
	}
	return redirect
}

type FederationHandler struct {
	service federationService
	cfg     *config.Config
}

type federationAssertionRequest struct {
	Assertion string `json:"assertion"`
}

func NewFederationHandler(svc *federation.Service, cfg *config.Config) *FederationHandler {
	if svc == nil {
		return nil
	}
	return newFederationHandler(svc, cfg)
}

func newFederationHandler(svc federationService, cfg *config.Config) *FederationHandler {
	return &FederationHandler{service: svc, cfg: cfg}
}

type federationFailureBody struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type federationProvisionBody struct {
	Success bool                        `json:"success"`
	Data    *federation.ProvisionResult `json:"data"`
}

func federationFailure(c *gin.Context, status int, message string) {
	c.JSON(status, federationFailureBody{Success: false, Message: message})
}

func (h *FederationHandler) bindAssertion(c *gin.Context) (string, bool) {
	var req federationAssertionRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Assertion) == "" {
		federationFailure(c, http.StatusBadRequest, "assertion is required")
		return "", false
	}
	return strings.TrimSpace(req.Assertion), true
}

func (h *FederationHandler) respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, federation.ErrInvalidAssertion):
		logger.Warnf(c.Request.Context(), "Federation assertion rejected: %v", err)
		federationFailure(c, http.StatusUnauthorized, "invalid federation assertion")
	case errors.Is(err, federation.ErrUserDisabled):
		federationFailure(c, http.StatusForbidden, "account is disabled")
	case errors.Is(err, federation.ErrPlaceholderConflict):
		logger.Errorf(c.Request.Context(), "Federation identity conflict: %v", err)
		federationFailure(c, http.StatusConflict, "federated identity conflict")
	default:
		logger.Errorf(c.Request.Context(), "Federation request failed: %v", err)
		federationFailure(c, http.StatusInternalServerError, "internal error")
	}
}

func (h *FederationHandler) Token(c *gin.Context) {
	assertion, ok := h.bindAssertion(c)
	if !ok {
		return
	}
	resp, err := h.service.Exchange(c.Request.Context(), assertion)
	if err != nil {
		h.respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, dto.NewAuthLoginResponse(resp))
}

func (h *FederationHandler) Provision(c *gin.Context) {
	assertion, ok := h.bindAssertion(c)
	if !ok {
		return
	}
	result, err := h.service.Provision(c.Request.Context(), assertion)
	if err != nil {
		h.respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, federationProvisionBody{Success: true, Data: result})
}

func (h *FederationHandler) SSO(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	frontend := frontendBaseURLFor(h.cfg) + ssoLanding(c)
	failure := frontend + "#oidc_error=federation_failed"

	ticket := strings.TrimSpace(c.Query("ticket"))
	if ticket == "" {
		c.Redirect(http.StatusFound, failure)
		return
	}
	resp, err := h.service.SSO(ctx, ticket)
	if err != nil {
		logger.Warnf(ctx, "Federation SSO failed: %v", err)
		c.Redirect(http.StatusFound, failure)
		return
	}
	if resp == nil || !resp.Success {
		c.Redirect(http.StatusFound, failure)
		return
	}
	payload, err := encodeOIDCCallbackPayload(resp)
	if err != nil {
		logger.Errorf(ctx, "Failed to encode federation SSO payload: %v", err)
		c.Redirect(http.StatusFound, failure)
		return
	}
	c.Redirect(http.StatusFound, frontend+"#oidc_result="+urlQueryEscape(payload))
}
