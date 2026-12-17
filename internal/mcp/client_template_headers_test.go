package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestTemplateHeaderRoundTripperPerRequestIsolation(t *testing.T) {
	var seenUsers []string
	var seenDepts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUsers = append(seenUsers, r.Header.Get("X-Login-User-Id"))
		seenDepts = append(seenDepts, r.Header.Get("X-Dept"))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	rt := &templateHeaderRoundTripper{
		base: http.DefaultTransport,
		templates: map[string]string{
			"X-Login-User-Id": "{{user.username}}",
			"X-Dept":          "{{header.X-Synlink-Dept}}",
		},
	}
	httpClient := &http.Client{Transport: rt}

	for _, tc := range []struct {
		user string
		dept string
	}{
		{"4600003712", "finance"},
		{"4600009999", "hr"},
	} {
		ctx := context.WithValue(context.Background(), types.UserContextKey, &types.User{Username: tc.user})
		ctx = types.WithMCPForwardHeaders(ctx, map[string]string{"X-Synlink-Dept": tc.dept})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}

	if len(seenUsers) != 2 || seenUsers[0] != "4600003712" || seenUsers[1] != "4600009999" {
		t.Fatalf("unexpected X-Login-User-Id sequence: %v", seenUsers)
	}
	if len(seenDepts) != 2 || seenDepts[0] != "finance" || seenDepts[1] != "hr" {
		t.Fatalf("unexpected X-Dept sequence: %v", seenDepts)
	}
}
