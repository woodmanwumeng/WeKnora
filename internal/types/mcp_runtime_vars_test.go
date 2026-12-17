package types

import (
	"context"
	"net/http"
	"testing"
)

func TestResolveMCPTemplate(t *testing.T) {
	ctx := context.Background()
	ctx = context.WithValue(ctx, UserContextKey, &User{
		ID:       "wk-uuid-123",
		Username: "4600003712",
		Email:    "boxim-10086@boxim.local",
	})
	ctx = context.WithValue(ctx, TenantIDContextKey, uint64(10020))
	ctx = context.WithValue(ctx, RequestIDContextKey, "req-abc")
	ctx = WithMCPForwardHeaders(ctx, map[string]string{
		"X-Synlink-Dept":      "finance",
		"X-Synlink-Boxim-Uid": "10086",
	})

	cases := []struct {
		tpl     string
		want    string
		hasVar  bool
		wantOK  bool
	}{
		{"plain-value", "plain-value", false, true},
		{"{{user.username}}", "4600003712", true, true},
		{"Bearer {{ user.username }}:{{tenant.id}}", "Bearer 4600003712:10020", true, true},
		{"{{user.id}}", "wk-uuid-123", true, true},
		{"{{user.email}}", "boxim-10086@boxim.local", true, true},
		{"{{user.boxim_id}}", "10086", true, true},
		{"{{request.id}}", "req-abc", true, true},
		{"{{header.X-Synlink-Dept}}", "finance", true, true},
		{"{{header.x-synlink-dept}}", "finance", true, true},
		{"{{header.X-Synlink-Missing}}", "", true, false},
		{"{{unknown.var}}", "", true, false},
	}

	for _, tc := range cases {
		got, hasVar, ok := ResolveMCPTemplate(ctx, tc.tpl)
		if got != tc.want || hasVar != tc.hasVar || ok != tc.wantOK {
			t.Errorf("ResolveMCPTemplate(%q) = (%q, %v, %v), want (%q, %v, %v)",
				tc.tpl, got, hasVar, ok, tc.want, tc.hasVar, tc.wantOK)
		}
	}
}

func TestExtractSynlinkForwardHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("X-Synlink-Login-User", "4600003712")
	h.Set("X-Synlink-Dept", "rd")
	h.Set("Authorization", "Bearer secret-should-not-be-captured")
	h.Set("Cookie", "sid=secret")

	got := ExtractSynlinkForwardHeaders(h)
	if len(got) != 2 {
		t.Fatalf("expected 2 headers, got %v", got)
	}
	if got["x-synlink-login-user"] != "4600003712" || got["x-synlink-dept"] != "rd" {
		t.Fatalf("unexpected extracted headers: %v", got)
	}
}

func TestCoerceMCPParamValue(t *testing.T) {
	if v := CoerceMCPParamValue("4600003712", "string"); v != "4600003712" {
		t.Fatalf("string coercion failed: %#v", v)
	}
	if v := CoerceMCPParamValue("4600003712", "integer"); v != int64(4600003712) {
		t.Fatalf("integer coercion failed: %#v", v)
	}
	if v := CoerceMCPParamValue("true", "boolean"); v != true {
		t.Fatalf("boolean coercion failed: %#v", v)
	}
	if v := CoerceMCPParamValue("not-a-num", "integer"); v != "not-a-num" {
		t.Fatalf("invalid integer should fall back to string: %#v", v)
	}
}
