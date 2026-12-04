package router

import (
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/gin-gonic/gin"
)

func RegisterFederationRoutes(r *gin.RouterGroup, h *handler.FederationHandler) {
	if h == nil {
		return
	}
	publicAuthRL := middleware.PublicAuthRateLimit()
	r.POST("/auth/federation/token", h.Token)
	r.POST("/auth/federation/users", h.Provision)
	r.GET("/auth/federation/sso", publicAuthRL, h.SSO)
}
