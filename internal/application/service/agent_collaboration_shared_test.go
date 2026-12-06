package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/agent/collaboration"
	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// delegationShares shares agents of other workspaces to tenant 7.
type delegationShares struct {
	interfaces.AgentShareService
	agents []*types.CustomAgent
}

func (d *delegationShares) GetSharedAgentForTenant(
	_ context.Context, tenantID uint64, _ types.TenantRole, agentID string, _ ...uint64,
) (*types.CustomAgent, error) {
	for _, a := range d.agents {
		if a.ID == agentID && tenantID == 7 {
			copied := *a
			return &copied, nil
		}
	}
	return nil, ErrAgentSharePermission
}

func (d *delegationShares) ListSharedAgents(
	_ context.Context, tenantID uint64, _ types.TenantRole,
) ([]*types.SharedAgentInfo, error) {
	if tenantID != 7 {
		return nil, nil
	}
	out := make([]*types.SharedAgentInfo, 0, len(d.agents))
	for _, a := range d.agents {
		out = append(out, &types.SharedAgentInfo{Agent: receiverAgentView(a), SourceTenantID: a.TenantID})
	}
	return out, nil
}

func sharedAgent(id string, tenant uint64) *types.CustomAgent {
	return &types.CustomAgent{
		ID: id, Name: id, Description: id + " 的描述", TenantID: tenant,
		Config: types.CustomAgentConfig{
			AgentMode: types.AgentModeSmartReasoning, SystemPrompt: "secret", KBSelectionMode: "all",
		},
	}
}

func TestDelegationReachesAgentsSharedToTheWorkspace(t *testing.T) {
	s, ctx := delegationFixture()
	sharedCoordinator := sharedAgent("public-coord", 9)
	sharedCoordinator.Config.Delegation = &types.AgentDelegationConfig{Mode: types.DelegationModeAll}
	s.shares = &delegationShares{agents: []*types.CustomAgent{sharedAgent("policy", 9), sharedCoordinator}}
	all := &types.AgentDelegationConfig{Mode: types.DelegationModeAll}

	require.NoError(t, s.checkDelegationTarget(ctx, all, "coord", "policy"))
	for _, id := range []string{"public-coord", "foreign", "missing"} {
		require.ErrorIs(t, s.checkDelegationTarget(ctx, all, "coord", id), errDelegationNotAllowed, id)
	}
	allowlist := &types.AgentDelegationConfig{Mode: types.DelegationModeAllowlist, AgentIDs: []string{"weather"}}
	require.ErrorIs(t, s.checkDelegationTarget(ctx, allowlist, "coord", "policy"), errDelegationNotAllowed)
	allowlist.AgentIDs = append(allowlist.AgentIDs, "policy")
	require.NoError(t, s.checkDelegationTarget(ctx, allowlist, "coord", "policy"))

	entries, err := s.delegateAgents(ctx, all, "coord")
	require.NoError(t, err)
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.AgentID)
	}
	require.Equal(t, []string{"weather", "calc", "policy"}, ids)
	listed, err := s.delegateAgents(ctx, allowlist, "coord")
	require.NoError(t, err)
	require.Len(t, listed, 2)
	require.Equal(t, "policy", listed[1].AgentID)
}

func TestOwnAgentWinsOverASharedAgentWithTheSameID(t *testing.T) {
	s, ctx := delegationFixture()
	s.shares = &delegationShares{agents: []*types.CustomAgent{sharedAgent("weather", 9)}}

	agent, shared, err := s.lookupDelegate(ctx, "weather")
	require.NoError(t, err)
	require.False(t, shared)
	require.Equal(t, uint64(7), agent.TenantID)
	entries, err := s.delegateAgents(ctx, &types.AgentDelegationConfig{Mode: types.DelegationModeAll}, "coord")
	require.NoError(t, err)
	require.Len(t, entries, 2)
}

func TestSharedDelegateIsPinnedReadOnly(t *testing.T) {
	s, ctx := delegationFixture()
	s.shares = &delegationShares{agents: []*types.CustomAgent{sharedAgent("policy", 9)}}

	snapshot, err := s.resolveDelegated(ctx, "policy", types.AssistantAccessConfirm, false)
	require.NoError(t, err)
	var saved delegatedConfig
	require.NoError(t, json.Unmarshal([]byte(snapshot), &saved))
	require.Equal(t, uint64(9), saved.Agent.TenantID)
	require.Equal(t, types.AssistantAccessReadOnly, saved.Access)
	require.Equal(t, "secret", saved.Agent.Config.SystemPrompt, "the child runs the owner's full configuration")

	own, err := s.resolveDelegated(ctx, "weather", types.AssistantAccessConfirm, false)
	require.NoError(t, err)
	saved = delegatedConfig{}
	require.NoError(t, json.Unmarshal([]byte(own), &saved))
	require.Equal(t, types.AssistantAccessConfirm, saved.Access)
}

type sharedTenants struct{ interfaces.TenantService }

func (sharedTenants) GetTenantByID(_ context.Context, id uint64) (*types.Tenant, error) {
	return &types.Tenant{ID: id}, nil
}

func TestSharedChildRunsInTheOwnerWorkspaceAsTheDelegatingUser(t *testing.T) {
	s, agents, messages, ctx := collaborationService(t)
	policy := sharedAgent("a", 9)
	agents.agent = policy
	s.shares = &delegationShares{agents: []*types.CustomAgent{policy}}
	s.tenants = sharedTenants{}
	scope := collaboration.Scope{TenantID: 7, UserID: "u", SessionID: "s", ID: "m"}
	require.NoError(t, s.Runtime.Store.Ensure(ctx, scope))
	s.Bind(&collaborationSessions{run: func(ctx context.Context, req *types.QARequest, bus *event.EventBus) error {
		executing, _ := types.TenantIDFromContext(ctx)
		info, _ := ctx.Value(types.TenantInfoContextKey).(*types.Tenant)
		sandbox, _ := types.SandboxTenantIDFromContext(ctx)
		caller := types.CallerFromContext(ctx)
		switch {
		case !req.SharedAgentReadOnly:
			return errors.New("shared child must run read-only")
		case executing != 9 || info == nil || info.ID != 9:
			return errors.New("shared child must execute in the owner workspace")
		case caller.TenantID != 7 || caller.UserID != "u":
			return errors.New("authorization must stay with the delegating user")
		case sandbox != 7 || req.Session.TenantID != 7:
			return errors.New("child conversation must stay in the delegating workspace")
		case !access.HasKBGrant(ctx, "kb-9", 9, types.OrgRoleViewer) || access.HasKBGrant(ctx, "kb-8", 8, types.OrgRoleViewer):
			return errors.New("only the shared agent's own knowledge bases may become readable")
		case req.AssistantAccess != types.AssistantAccessReadOnly:
			return errors.New("shared child must not write")
		}
		return bus.Emit(ctx, event.Event{
			Type: event.EventAgentComplete,
			Data: event.AgentCompleteData{FinalAnswer: "shared answer", MessageID: req.AssistantMessageID},
		})
	}})
	snapshot, err := s.resolve(ctx, "a", types.AssistantAccessConfirm)
	require.NoError(t, err)
	_, err = s.Runtime.Spawn(ctx, scope, "spawn", "one", "a", snapshot, "q")
	require.NoError(t, err)
	s.Runtime.Poll = 5 * time.Millisecond
	s.Runtime.Start(context.Background())
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, s.Runtime.Stop(stop))
	})
	require.Eventually(t, func() bool {
		messages.mu.Lock()
		defer messages.mu.Unlock()
		return len(messages.saved) == 1
	}, 3*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool {
		g, err := s.Runtime.Store.Read(ctx, scope)
		return err == nil && len(g.Members) == 1 && g.Members[0].Runs[0].State != "running"
	}, 3*time.Second, 5*time.Millisecond)
	g, err := s.Runtime.Store.Read(ctx, scope)
	require.NoError(t, err)
	run := g.Members[0].Runs[0]
	require.Equal(t, "succeeded", run.State, run.Result.Error)
	messages.mu.Lock()
	defer messages.mu.Unlock()
	require.Equal(t, "shared answer", messages.saved[0].Content)
}

func TestSharedChildIsRejectedOnceTheShareIsWithdrawn(t *testing.T) {
	s, agents, _, ctx := collaborationService(t)
	agents.agent = sharedAgent("a", 9)
	shares := &delegationShares{agents: []*types.CustomAgent{agents.agent}}
	s.shares = shares
	_, err := s.resolve(ctx, "a", types.AssistantAccessReadOnly)
	require.NoError(t, err)
	shares.agents = nil
	_, err = s.resolve(ctx, "a", types.AssistantAccessReadOnly)
	require.Error(t, err)
}
