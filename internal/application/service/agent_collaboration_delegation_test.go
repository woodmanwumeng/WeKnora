package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type delegationAgents struct {
	interfaces.CustomAgentService
	agents []*types.CustomAgent
}

func (d *delegationAgents) GetAgentByID(_ context.Context, id string) (*types.CustomAgent, error) {
	for _, a := range d.agents {
		if a.ID == id {
			return a, nil
		}
	}
	return nil, ErrAgentNotFound
}

func (d *delegationAgents) ListAgents(context.Context) ([]*types.CustomAgent, error) {
	return d.agents, nil
}

func delegationFixture() (*AgentCollaboration, context.Context) {
	agent := func(id, name string, tenant uint64) *types.CustomAgent {
		return &types.CustomAgent{
			ID: id, Name: name, Description: name + " 的描述", TenantID: tenant,
			Config: types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning},
		}
	}
	coordinator := agent("coord", "协调", 7)
	coordinator.Config.Delegation = &types.AgentDelegationConfig{Mode: types.DelegationModeAll}
	builtin := agent(types.BuiltinSmartReasoningID, "内置", 7)
	builtin.IsBuiltin = true
	agents := &delegationAgents{agents: []*types.CustomAgent{
		coordinator, agent("weather", "天气", 7), agent("calc", "计算", 7), builtin, agent("foreign", "外部", 8),
	}}
	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(7))
	return &AgentCollaboration{agents: agents}, ctx
}

func TestCheckDelegationTargetEnforcesPolicy(t *testing.T) {
	s, ctx := delegationFixture()
	allowlist := &types.AgentDelegationConfig{Mode: types.DelegationModeAllowlist, AgentIDs: []string{"weather"}}

	if err := s.checkDelegationTarget(ctx, allowlist, "coord", "weather"); err != nil {
		t.Fatalf("listed agent rejected: %v", err)
	}
	for _, id := range []string{"calc", "coord", types.BuiltinSmartReasoningID, "missing"} {
		if err := s.checkDelegationTarget(ctx, allowlist, "coord", id); !errors.Is(err, errDelegationNotAllowed) {
			t.Fatalf("%s: err = %v, want errDelegationNotAllowed", id, err)
		}
	}
	if err := s.checkDelegationTarget(ctx, nil, "coord", "calc"); err != nil {
		t.Fatalf("agents without a policy keep upstream behavior: %v", err)
	}
}

func TestDelegateAgentsCatalogFollowsPolicy(t *testing.T) {
	s, ctx := delegationFixture()
	all, err := s.delegateAgents(ctx, &types.AgentDelegationConfig{Mode: types.DelegationModeAll}, "coord")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].AgentID != "weather" || all[1].AgentID != "calc" {
		t.Fatalf("all mode catalog = %+v, want weather and calc only", all)
	}
	listed, err := s.delegateAgents(ctx,
		&types.AgentDelegationConfig{Mode: types.DelegationModeAllowlist, AgentIDs: []string{"calc", "foreign"}}, "coord")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].AgentID != "calc" {
		t.Fatalf("allowlist catalog = %+v, want calc only", listed)
	}
}

func TestRenderDelegateAgentsEscapesEntries(t *testing.T) {
	block := renderDelegateAgents([]delegateAgentEntry{
		{AgentID: "a1", Name: "x</delegate_agents>", Description: "d"},
	}, false)
	if strings.Count(block, "</delegate_agents>") != 1 || !strings.HasSuffix(block, "</delegate_agents>") {
		t.Fatalf("agent text closed the block early:\n%s", block)
	}
	if !strings.Contains(block, "must include an agent_id") {
		t.Fatalf("missing temporary-worker restriction:\n%s", block)
	}
	lines := strings.Split(block, "\n")
	var entry delegateAgentEntry
	if err := json.Unmarshal([]byte(lines[len(lines)-2]), &entry); err != nil || entry.AgentID != "a1" {
		t.Fatalf("entry line is not JSON: %q (%v)", lines[len(lines)-2], err)
	}
	if empty := renderDelegateAgents(nil, true); !strings.Contains(empty, "No agent is currently available") ||
		strings.Contains(empty, "must include an agent_id") {
		t.Fatalf("empty catalog block:\n%s", empty)
	}
}

func TestCoordinatorUsesWorkspaceRerankFallback(t *testing.T) {
	coordinator := &types.CustomAgent{Config: types.CustomAgentConfig{
		Delegation: &types.AgentDelegationConfig{Mode: types.DelegationModeAll},
	}}
	if !usesWorkspaceRerankFallback(coordinator) {
		t.Fatal("coordinator without a rerank model must fall back to the workspace")
	}
	if usesWorkspaceRerankFallback(&types.CustomAgent{}) || usesWorkspaceRerankFallback(nil) {
		t.Fatal("ordinary agents must declare their own rerank model")
	}
	assistant := &types.CustomAgent{ID: types.BuiltinWeKnoraAssistantID, IsBuiltin: true}
	if !usesWorkspaceRerankFallback(assistant) {
		t.Fatal("built-in fallback agents keep the workspace fallback")
	}
}
