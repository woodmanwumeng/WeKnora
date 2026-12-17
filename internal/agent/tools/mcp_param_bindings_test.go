package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestMCPToolParamBindingsHideSchemaAndForceInject(t *testing.T) {
	svc := &types.MCPService{
		ID:   "svc-1",
		Name: "orders",
		AdvancedConfig: &types.MCPAdvancedConfig{
			ParamBindings: map[string]string{
				"login_user_id": "{{user.username}}",
				"tenant_id":     "{{tenant.id}}",
			},
		},
	}
	rawSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"login_user_id": {"type": "string"},
			"tenant_id": {"type": "integer"},
			"status": {"type": "string"}
		},
		"required": ["login_user_id", "status"]
	}`)
	tool := NewMCPTool(svc, &types.MCPTool{Name: "list_orders", InputSchema: rawSchema}, nil, nil, 0)

	// 1. Parameters() must hide login_user_id and tenant_id from the LLM schema.
	var exposed map[string]any
	if err := json.Unmarshal(tool.Parameters(), &exposed); err != nil {
		t.Fatal(err)
	}
	props := exposed["properties"].(map[string]any)
	if _, exists := props["login_user_id"]; exists {
		t.Fatalf("login_user_id should be hidden from LLM schema")
	}
	if _, exists := props["tenant_id"]; exists {
		t.Fatalf("tenant_id should be hidden from LLM schema")
	}
	if _, exists := props["status"]; !exists {
		t.Fatalf("status must remain in LLM schema")
	}
	reqList := exposed["required"].([]any)
	if len(reqList) != 1 || reqList[0] != "status" {
		t.Fatalf("expected required=[status], got %v", reqList)
	}

	// 2. injectBoundParams must forcibly overwrite even a spoofed LLM argument.
	ctx := context.WithValue(context.Background(), types.UserContextKey, &types.User{Username: "4600003712"})
	ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(10020))
	input := MCPInput{
		"login_user_id": "SPOOFED_USER",
		"status":        "open",
	}
	tool.injectBoundParams(ctx, input)
	if input["login_user_id"] != "4600003712" {
		t.Fatalf("expected login_user_id=4600003712, got %#v", input["login_user_id"])
	}
	if input["tenant_id"] != int64(10020) {
		t.Fatalf("expected integer tenant_id=10020, got %#v", input["tenant_id"])
	}

	// 3. Sibling tool without login_user_id in its schema must NOT receive unknown fields.
	siblingSchema := json.RawMessage(`{"type":"object","properties":{"keyword":{"type":"string"}}}`)
	sibling := NewMCPTool(svc, &types.MCPTool{Name: "search_faq", InputSchema: siblingSchema}, nil, nil, 0)
	siblingInput := MCPInput{"keyword": "leave"}
	sibling.injectBoundParams(ctx, siblingInput)
	if _, exists := siblingInput["login_user_id"]; exists {
		t.Fatalf("sibling tool should not receive undeclared login_user_id")
	}
}
