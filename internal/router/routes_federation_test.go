package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/gin-gonic/gin"
)

func TestFederationRoutesAbsentWhenDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterFederationRoutes(engine.Group("/api/v1"), nil)

	for _, tt := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/auth/federation/token"},
		{http.MethodPost, "/api/v1/auth/federation/users"},
		{http.MethodGet, "/api/v1/auth/federation/sso"},
	} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", tt.method, tt.path, w.Code)
		}
	}
}

func TestFederationRoutesRegisteredWhenEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	h := handler.NewFederationHandler(&federation.Service{}, &config.Config{})
	RegisterFederationRoutes(engine.Group("/api/v1"), h)

	registered := map[string]bool{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"POST /api/v1/auth/federation/token",
		"POST /api/v1/auth/federation/users",
		"GET /api/v1/auth/federation/sso",
	} {
		if !registered[want] {
			t.Errorf("route %s not registered", want)
		}
	}
}
