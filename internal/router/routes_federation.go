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

// RegisterFederationSpaceRoutes wires the SynLink bot space endpoints. None
// is declared for API keys, so the API-key gate denies them.
func RegisterFederationSpaceRoutes(r *gin.RouterGroup, h *handler.FederationSpaceHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	r.GET("/auth/me/bots", h.MyBots)

	admin := r.Group("/federation/admin/spaces", g.SystemAdmin())
	admin.GET("", h.ListSpaces)
	admin.POST("", h.CreateSpace)
	admin.GET("/handle-check", h.CheckHandle)
	admin.DELETE("/:id", h.DeleteSpace)

	adminAuto := r.Group("/federation/admin/automations", g.SystemAdmin())
	adminAuto.GET("", h.ListAutomations)
	adminAuto.POST("/:id/pause", h.PauseAutomation)

	space := r.Group("/tenants/:id", g.PathTenantMatch())
	space.GET("/bot-profile", g.Viewer(), h.GetBotProfile)
	space.PUT("/bot-profile", g.AdminOrSystemAdmin(), h.UpdateBotProfile)
	space.GET("/coordinator", g.AdminOrSystemAdmin(), h.GetCoordinator)
	space.PUT("/coordinator", g.AdminOrSystemAdmin(), h.UpdateCoordinator)
}
