package types

import "testing"

func reasoningAgent(id string) *CustomAgent {
	return &CustomAgent{ID: id, Config: CustomAgentConfig{AgentMode: AgentModeSmartReasoning}}
}

func TestDelegationPermits(t *testing.T) {
	coordinator := reasoningAgent("coord")
	coordinator.Config.Delegation = &AgentDelegationConfig{Mode: DelegationModeAll}
	quick := &CustomAgent{ID: "quick", Config: CustomAgentConfig{AgentMode: AgentModeQuickAnswer}}
	builtin := reasoningAgent(BuiltinSmartReasoningID)
	builtin.IsBuiltin = true
	other := reasoningAgent("other-coord")
	other.Config.Delegation = &AgentDelegationConfig{Mode: DelegationModeAll}

	all := &AgentDelegationConfig{Mode: DelegationModeAll}
	allowlist := &AgentDelegationConfig{Mode: DelegationModeAllowlist, AgentIDs: []string{"weather"}}
	cases := []struct {
		name   string
		policy *AgentDelegationConfig
		target *CustomAgent
		want   bool
	}{
		{"all allows reasoning agent", all, reasoningAgent("calc"), true},
		{"allowlist allows listed agent", allowlist, reasoningAgent("weather"), true},
		{"allowlist rejects unlisted agent", allowlist, reasoningAgent("calc"), false},
		{"rejects self", all, coordinator, false},
		{"rejects quick-answer agent", all, quick, false},
		{"rejects built-in agent", all, builtin, false},
		{"rejects another coordinator", all, other, false},
		{"rejects unknown mode", &AgentDelegationConfig{Mode: "bogus"}, reasoningAgent("calc"), false},
		{"nil policy permits nothing", nil, reasoningAgent("calc"), false},
		{"nil target", all, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.policy.Permits(coordinator.ID, tc.target); got != tc.want {
				t.Fatalf("Permits = %v, want %v", got, tc.want)
			}
		})
	}
}
