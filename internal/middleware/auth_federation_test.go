package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestFederationPathsAreNoAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(Auth(nil, nil, nil, nil, nil))
	router.Any("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	tests := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/api/v1/auth/federation/token", http.StatusNoContent},
		{http.MethodPost, "/api/v1/auth/federation/users", http.StatusNoContent},
		{http.MethodGet, "/api/v1/auth/federation/sso", http.StatusNoContent},
		{http.MethodGet, "/api/v1/auth/federation/token", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/auth/federation/sso", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/auth/federation/x", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/auth/federation/x", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/auth/federation/token/extra", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/auth/federation", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, w.Code, tt.want)
		}
	}
}
