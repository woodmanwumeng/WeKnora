package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

const federationTestFrontend = "https://im.example.com/weknora"

type fakeFederationService struct {
	exchange  func(ctx context.Context, assertion string) (*types.LoginResponse, error)
	provision func(ctx context.Context, assertion string) (*federation.ProvisionResult, error)
	sso       func(ctx context.Context, ticket string) (*types.OIDCCallbackResponse, error)
}

func (f *fakeFederationService) Exchange(ctx context.Context, assertion string) (*types.LoginResponse, error) {
	return f.exchange(ctx, assertion)
}

func (f *fakeFederationService) Provision(ctx context.Context, assertion string) (*federation.ProvisionResult, error) {
	return f.provision(ctx, assertion)
}

func (f *fakeFederationService) SSO(ctx context.Context, ticket string) (*types.OIDCCallbackResponse, error) {
	return f.sso(ctx, ticket)
}

func newFederationTestRouter(svc federationService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := newFederationHandler(svc, &config.Config{FrontendBaseURL: federationTestFrontend})
	r := gin.New()
	r.POST("/auth/federation/token", h.Token)
	r.POST("/auth/federation/users", h.Provision)
	r.GET("/auth/federation/sso", h.SSO)
	return r
}

func federationPost(r *gin.Engine, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestNewFederationHandlerNilService(t *testing.T) {
	if h := NewFederationHandler(nil, &config.Config{}); h != nil {
		t.Fatalf("handler = %v, want nil when federation is disabled", h)
	}
}

func TestFederationTokenEndpoint(t *testing.T) {
	var gotAssertion string
	r := newFederationTestRouter(&fakeFederationService{
		exchange: func(_ context.Context, assertion string) (*types.LoginResponse, error) {
			gotAssertion = assertion
			return &types.LoginResponse{
				Success:      true,
				User:         &types.User{ID: "u1", Email: "boxim-1@im.synlink.local"},
				Memberships:  []types.Membership{},
				Token:        "access-token",
				RefreshToken: "refresh-token",
			}, nil
		},
	})

	w := federationPost(r, "/auth/federation/token", `{"assertion":"jwt-1"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if gotAssertion != "jwt-1" {
		t.Fatalf("assertion = %q, want jwt-1", gotAssertion)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["success"] != true || body["token"] != "access-token" || body["refresh_token"] != "refresh-token" {
		t.Fatalf("unexpected body: %v", body)
	}
	memberships, ok := body["memberships"].([]any)
	if !ok || len(memberships) != 0 {
		t.Fatalf("memberships = %v, want empty array", body["memberships"])
	}
	if body["user"] == nil {
		t.Fatalf("user missing: %v", body)
	}
}

func TestFederationTokenInvalidAssertion(t *testing.T) {
	r := newFederationTestRouter(&fakeFederationService{
		exchange: func(context.Context, string) (*types.LoginResponse, error) {
			return nil, fmt.Errorf("%w: %w: kid abc-secret-detail", federation.ErrInvalidAssertion, federation.ErrReplay)
		},
	})

	w := federationPost(r, "/auth/federation/token", `{"assertion":"bad"}`)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	want := `{"success":false,"message":"invalid federation assertion"}`
	if strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("body = %s, want %s", w.Body.String(), want)
	}
}

func TestFederationTokenMissingBody(t *testing.T) {
	called := false
	r := newFederationTestRouter(&fakeFederationService{
		exchange: func(context.Context, string) (*types.LoginResponse, error) {
			called = true
			return nil, nil
		},
	})

	for _, body := range []string{``, `{}`, `{"assertion":""}`, `{"assertion":"  "}`, `not-json`} {
		w := federationPost(r, "/auth/federation/token", body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, w.Code)
		}
	}
	if called {
		t.Fatal("service must not be called for an invalid body")
	}
}

func TestFederationErrorMapping(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		status  int
		message string
	}{
		{"disabled", fmt.Errorf("wrap: %w", federation.ErrUserDisabled), http.StatusForbidden, "account is disabled"},
		{"conflict", fmt.Errorf("wrap: %w", federation.ErrPlaceholderConflict), http.StatusConflict, "federated identity conflict"},
		{"other", fmt.Errorf("db password=hunter2 unreachable"), http.StatusInternalServerError, "internal error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFederationTestRouter(&fakeFederationService{
				exchange: func(context.Context, string) (*types.LoginResponse, error) { return nil, tt.err },
			})
			w := federationPost(r, "/auth/federation/token", `{"assertion":"x"}`)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			want := fmt.Sprintf(`{"success":false,"message":%q}`, tt.message)
			if strings.TrimSpace(w.Body.String()) != want {
				t.Fatalf("body = %s, want %s", w.Body.String(), want)
			}
		})
	}
}

func TestFederationUsersEndpoint(t *testing.T) {
	r := newFederationTestRouter(&fakeFederationService{
		provision: func(_ context.Context, assertion string) (*federation.ProvisionResult, error) {
			if assertion != "jwt-2" {
				t.Errorf("assertion = %q, want jwt-2", assertion)
			}
			return &federation.ProvisionResult{UserID: "u2", Email: "boxim-2@im.synlink.local", Created: true}, nil
		},
	})

	w := federationPost(r, "/auth/federation/users", `{"assertion":"jwt-2"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			UserID  string `json:"user_id"`
			Email   string `json:"email"`
			Created bool   `json:"created"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body.Success || body.Data.UserID != "u2" || body.Data.Email != "boxim-2@im.synlink.local" || !body.Data.Created {
		t.Fatalf("unexpected body: %s", w.Body.String())
	}
}

func TestFederationUsersErrors(t *testing.T) {
	r := newFederationTestRouter(&fakeFederationService{
		provision: func(context.Context, string) (*federation.ProvisionResult, error) {
			return nil, fmt.Errorf("%w: expired at 12:00", federation.ErrInvalidAssertion)
		},
	})
	if w := federationPost(r, "/auth/federation/users", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing assertion status = %d, want 400", w.Code)
	}
	w := federationPost(r, "/auth/federation/users", `{"assertion":"x"}`)
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "expired") {
		t.Fatalf("status = %d body = %s, want 401 without detail", w.Code, w.Body.String())
	}
}

func federationGetSSO(r *gin.Engine, ticket string) *httptest.ResponseRecorder {
	target := "/auth/federation/sso"
	if ticket != "" {
		target += "?ticket=" + url.QueryEscape(ticket)
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestFederationSSORedirect(t *testing.T) {
	r := newFederationTestRouter(&fakeFederationService{
		sso: func(_ context.Context, ticket string) (*types.OIDCCallbackResponse, error) {
			if ticket != "ticket-1" {
				t.Errorf("ticket = %q, want ticket-1", ticket)
			}
			return &types.OIDCCallbackResponse{
				Success:      true,
				User:         &types.User{ID: "u3"},
				Memberships:  []types.Membership{},
				Token:        "access-token",
				RefreshToken: "refresh-token",
				IsNewUser:    true,
			}, nil
		},
	})

	w := federationGetSSO(r, "ticket-1")

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", w.Code)
	}
	location := w.Header().Get("Location")
	prefix := federationTestFrontend + "/#oidc_result="
	if !strings.HasPrefix(location, prefix) {
		t.Fatalf("location = %q, want prefix %q", location, prefix)
	}
	escaped := strings.TrimPrefix(location, prefix)
	payload, err := url.QueryUnescape(escaped)
	if err != nil {
		t.Fatalf("unescape: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if decoded["success"] != true || decoded["token"] != "access-token" {
		t.Fatalf("unexpected payload: %v", decoded)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := w.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
}

func TestFederationSSOError(t *testing.T) {
	want := federationTestFrontend + "/#oidc_error=federation_failed"
	r := newFederationTestRouter(&fakeFederationService{
		sso: func(context.Context, string) (*types.OIDCCallbackResponse, error) {
			return nil, fmt.Errorf("%w: ticket expired", federation.ErrInvalidAssertion)
		},
	})

	for name, ticket := range map[string]string{"service error": "expired", "missing ticket": ""} {
		w := federationGetSSO(r, ticket)
		if w.Code != http.StatusFound {
			t.Fatalf("%s: status = %d, want 302", name, w.Code)
		}
		if got := w.Header().Get("Location"); got != want {
			t.Fatalf("%s: location = %q, want %q", name, got, want)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", name, got)
		}
		if got := w.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy = %q, want no-referrer", name, got)
		}
	}
}

func TestFederationSSOUnsuccessfulResponse(t *testing.T) {
	r := newFederationTestRouter(&fakeFederationService{
		sso: func(context.Context, string) (*types.OIDCCallbackResponse, error) {
			return &types.OIDCCallbackResponse{Success: false, Message: "nope"}, nil
		},
	})
	w := federationGetSSO(r, "t")
	if got := w.Header().Get("Location"); got != federationTestFrontend+"/#oidc_error=federation_failed" {
		t.Fatalf("location = %q", got)
	}
}

func TestFederationSSORedirectToEmbeddedPage(t *testing.T) {
	r := newFederationTestRouter(&fakeFederationService{
		sso: func(context.Context, string) (*types.OIDCCallbackResponse, error) {
			return &types.OIDCCallbackResponse{Success: true, User: &types.User{ID: "u3"}, Token: "t"}, nil
		},
	})
	cases := map[string]string{
		"/embedded/10001/agents":         federationTestFrontend + "/embedded/10001/agents#oidc_result=",
		"/embedded/10001":                federationTestFrontend + "/embedded/10001#oidc_result=",
		"https://evil.example/":          federationTestFrontend + "/#oidc_result=",
		"//evil.example/embedded/1":      federationTestFrontend + "/#oidc_result=",
		"/platform/knowledge-bases":      federationTestFrontend + "/#oidc_result=",
		"/embedded/1/../../platform":     federationTestFrontend + "/#oidc_result=",
		"/embedded/10001/agents?x=1#y=2": federationTestFrontend + "/#oidc_result=",
	}
	for redirect, want := range cases {
		req := httptest.NewRequest(http.MethodGet,
			"/auth/federation/sso?ticket=t1&redirect="+url.QueryEscape(redirect), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if location := w.Header().Get("Location"); !strings.HasPrefix(location, want) {
			t.Errorf("redirect %q: location = %q, want prefix %q", redirect, location, want)
		}
	}
}
