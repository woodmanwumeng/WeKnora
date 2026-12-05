package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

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
	target, err := s.agents.GetAgentByID(ctx, targetID)
	if err != nil {
		return errDelegationNotAllowed
	}
	if !policy.Permits(coordinatorID, target) {
		return errDelegationNotAllowed
	}
	return nil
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
	for _, a := range all {
		if a == nil || a.TenantID != tenantID || !policy.Permits(coordinatorID, a) {
			continue
		}
		out = append(out, delegateAgentEntry{AgentID: a.ID, Name: a.Name, Description: a.Description})
	}
	return out, nil
}

// renderDelegateAgents builds the <delegate_agents> block. Entries are JSON
// encoded so agent names and descriptions cannot close the block.
func renderDelegateAgents(entries []delegateAgentEntry, allowTemporaryWorkers bool) string {
	var b strings.Builder
	b.WriteString("<delegate_agents>\n")
	b.WriteString("These are the specialist agents of this workspace you may delegate to with " +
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
