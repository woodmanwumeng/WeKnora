package types

import "slices"

const (
	// DelegationModeAll lets a coordinator delegate to every eligible agent
	// in its workspace.
	DelegationModeAll = "all"
	// DelegationModeAllowlist limits delegation to AgentDelegationConfig.AgentIDs.
	DelegationModeAllowlist = "allowlist"
)

// AgentDelegationConfig marks an agent as a coordinator and bounds which
// agents it may hand work to. A nil config keeps the upstream behavior.
type AgentDelegationConfig struct {
	Mode                  string   `yaml:"mode" json:"mode"`
	AgentIDs              []string `yaml:"agent_ids" json:"agent_ids"`
	AllowTemporaryWorkers bool     `yaml:"allow_temporary_workers" json:"allow_temporary_workers"`
}

// IsValidDelegationMode reports whether mode is a known delegation mode.
func IsValidDelegationMode(mode string) bool {
	return mode == DelegationModeAll || mode == DelegationModeAllowlist
}

// IsDelegationCandidate reports whether target can ever be delegated to by a
// coordinator: a workspace-defined reasoning agent that is neither built in,
// another coordinator, nor the coordinator itself.
func IsDelegationCandidate(coordinatorID string, target *CustomAgent) bool {
	return target != nil && target.ID != coordinatorID && !target.IsBuiltin && !IsBuiltinAgentID(target.ID) &&
		target.IsAgentMode() && target.Config.Delegation == nil
}

// Permits reports whether the policy allows delegating to target.
func (d *AgentDelegationConfig) Permits(coordinatorID string, target *CustomAgent) bool {
	if d == nil || !IsDelegationCandidate(coordinatorID, target) {
		return false
	}
	if d.Mode == DelegationModeAllowlist {
		return slices.Contains(d.AgentIDs, target.ID)
	}
	return d.Mode == DelegationModeAll
}
