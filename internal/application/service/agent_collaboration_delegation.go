package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/collaboration"
	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

var (
	errTemporaryWorkersDisabled = errors.New(
		"temporary workers are disabled for this coordinator; supply an agent_id listed in <delegate_agents>")
	errDelegationNotAllowed = errors.New(
		"this agent is not available for delegation; choose an agent_id listed in <delegate_agents>")
)

// checkDelegationTarget enforces a coordinator's policy before the upstream
// same-workspace checks in resolveDelegated run.
func (s *AgentCollaboration) checkDelegationTarget(
	ctx context.Context, policy *types.AgentDelegationConfig, coordinatorID, targetID string,
) error {
	if policy == nil {
		return nil
	}
	target, _, err := s.lookupDelegate(ctx, targetID)
	if err != nil || target == nil {
		return errDelegationNotAllowed
	}
	if !policy.Permits(coordinatorID, target) {
		return errDelegationNotAllowed
	}
	return nil
}

// lookupDelegate finds a delegation target: an agent of the current
// workspace first, then one shared to it through an organization. shared
// reports the latter; such an agent belongs to another workspace. Built-in
// IDs exist in every workspace and are never resolved through a share.
func (s *AgentCollaboration) lookupDelegate(ctx context.Context, id string) (*types.CustomAgent, bool, error) {
	tenantID, _ := types.TenantIDFromContext(ctx)
	own, ownErr := s.agents.GetAgentByID(ctx, id)
	if ownErr == nil && own != nil && own.TenantID == tenantID {
		return own, false, nil
	}
	if s.shares == nil || tenantID == 0 {
		if ownErr == nil {
			ownErr = ErrAgentNotFound
		}
		return nil, false, ownErr
	}
	caller := types.CallerFromContext(ctx)
	agent, err := s.shares.GetSharedAgentForTenant(ctx, tenantID, caller.Role, id)
	if err != nil {
		return nil, false, err
	}
	if agent == nil || agent.TenantID == 0 || agent.TenantID == tenantID {
		return nil, false, ErrAgentNotFound
	}
	return agent, true, nil
}

// sharedDelegateContext prepares a child run of a shared agent like a direct
// run through its share: retrieval, models and tools resolve in the owner's
// workspace while authorization stays with the delegating user, and only the
// agent's own knowledge bases become readable. Other agents run in ctx.
func (s *AgentCollaboration) sharedDelegateContext(
	ctx context.Context, scope collaboration.Scope, agent *types.CustomAgent,
) (context.Context, bool, error) {
	if agent == nil || agent.TenantID == 0 || agent.TenantID == scope.TenantID {
		return ctx, false, nil
	}
	if s.tenants == nil {
		return nil, false, errors.New("shared agent workspace is unavailable")
	}
	owner, err := s.tenants.GetTenantByID(ctx, agent.TenantID)
	if err != nil {
		return nil, false, err
	}
	if owner == nil {
		return nil, false, errors.New("shared agent workspace is unavailable")
	}
	ctx = access.WithSharedAgent(ctx, agent)
	ctx = context.WithValue(ctx, types.TenantInfoContextKey, owner)
	// The child conversation, and so its sandbox, belongs to the delegating
	// workspace, as for a direct shared run.
	ctx = types.WithSandboxTenantID(ctx, scope.TenantID)
	return ctx, true, nil
}

type delegateAgentEntry struct {
	AgentID     string `json:"agent_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// usesWorkspaceRerankFallback reports whether an agent without its own rerank
// model takes the workspace's, or searches without reranking when there is
// none. Space coordinators qualify: a new space has no rerank model, and its
// Bot must still answer before an administrator configures one.
func usesWorkspaceRerankFallback(agent *types.CustomAgent) bool {
	return types.UsesWorkspaceModelFallback(agent) || (agent != nil && agent.Config.Delegation != nil)
}

// delegateAgents lists the agents the coordinator may delegate to right now.
func (s *AgentCollaboration) delegateAgents(
	ctx context.Context, policy *types.AgentDelegationConfig, coordinatorID string,
) ([]delegateAgentEntry, error) {
	all, err := s.agents.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	out := make([]delegateAgentEntry, 0, len(all))
	seen := make(map[string]bool, len(all))
	for _, a := range all {
		if a == nil || a.TenantID != tenantID || !policy.Permits(coordinatorID, a) {
			continue
		}
		seen[a.ID] = true
		out = append(out, delegateAgentEntry{AgentID: a.ID, Name: a.Name, Description: a.Description})
	}
	for _, a := range s.sharedDelegates(ctx, tenantID) {
		if seen[a.ID] || !policy.Permits(coordinatorID, a) {
			continue
		}
		seen[a.ID] = true
		out = append(out, delegateAgentEntry{AgentID: a.ID, Name: a.Name, Description: a.Description})
	}
	return out, nil
}

// sharedDelegates lists the agents shared to tenantID from other workspaces.
// A failure only drops them from the catalog: the coordinator still has its
// own workspace's agents.
func (s *AgentCollaboration) sharedDelegates(ctx context.Context, tenantID uint64) []*types.CustomAgent {
	if s.shares == nil || tenantID == 0 {
		return nil
	}
	infos, err := s.shares.ListSharedAgents(ctx, tenantID, types.CallerFromContext(ctx).Role)
	if err != nil {
		logger.Warnf(ctx, "List shared agents for delegation in tenant %d: %v", tenantID, err)
		return nil
	}
	out := make([]*types.CustomAgent, 0, len(infos))
	for _, info := range infos {
		if info != nil && info.Agent != nil && info.Agent.TenantID != tenantID {
			out = append(out, info.Agent)
		}
	}
	return out
}

// renderDelegateAgents builds the <delegate_agents> block. Entries are JSON
// encoded so agent names and descriptions cannot close the block.
func renderDelegateAgents(entries []delegateAgentEntry, allowTemporaryWorkers bool) string {
	var b strings.Builder
	b.WriteString("<delegate_agents>\n")
	b.WriteString("These are the specialist agents of this workspace, or shared to it, that you may delegate to with " +
		"spawn_agent. Each line is one agent; pick agent_id by matching its description to the subtask.\n")
	if !allowTemporaryWorkers {
		b.WriteString("Temporary workers are disabled: every spawn_agent call must include an agent_id " +
			"from this list. Do not delegate to any other agent.\n")
	}
	if len(entries) == 0 {
		b.WriteString("No agent is currently available. Answer from your own knowledge bases, or tell " +
			"the user plainly that no suitable agent exists. Never invent delegated results.\n")
	}
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			continue
		}
		b.Write(line)
		b.WriteString("\n")
	}
	b.WriteString("</delegate_agents>")
	return b.String()
}
