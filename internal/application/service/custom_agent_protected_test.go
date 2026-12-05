package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type protectedAgentRepo struct {
	interfaces.CustomAgentRepository
	stored  *types.CustomAgent
	created *types.CustomAgent
	deleted bool
}

func (r *protectedAgentRepo) GetAgentByID(context.Context, string, uint64) (*types.CustomAgent, error) {
	clone := *r.stored
	return &clone, nil
}

func (r *protectedAgentRepo) CreateAgent(_ context.Context, agent *types.CustomAgent) error {
	r.created = agent
	return nil
}

func (r *protectedAgentRepo) UpdateAgent(_ context.Context, agent *types.CustomAgent) error {
	r.stored = agent
	return nil
}

func (r *protectedAgentRepo) DeleteAgent(context.Context, string, uint64) error {
	r.deleted = true
	return nil
}

func protectedCoordinator() *types.CustomAgent {
	return &types.CustomAgent{
		ID: "coord", Name: "天气助手", TenantID: 1,
		Config: types.CustomAgentConfig{
			AgentMode:  types.AgentModeSmartReasoning,
			Delegation: &types.AgentDelegationConfig{Mode: types.DelegationModeAllowlist, AgentIDs: []string{"a"}},
			Protected:  true,
		},
	}
}

func agentCtx() context.Context {
	return context.WithValue(context.Background(), types.TenantIDContextKey, uint64(1))
}

func TestGenericUpdateKeepsCoordinatorSettings(t *testing.T) {
	repo := &protectedAgentRepo{stored: protectedCoordinator()}
	svc := &customAgentService{repo: repo}

	updated, err := svc.UpdateAgent(agentCtx(), &types.CustomAgent{
		ID: "coord", Name: "新名字", Config: types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Config.Protected || updated.Config.Delegation == nil ||
		updated.Config.Delegation.Mode != types.DelegationModeAllowlist {
		t.Fatalf("coordinator settings were dropped: %+v", updated.Config.Delegation)
	}
	if updated.Name != "新名字" {
		t.Fatalf("name = %q", updated.Name)
	}
}

func TestProtectedCoordinatorStaysSmartReasoning(t *testing.T) {
	repo := &protectedAgentRepo{stored: protectedCoordinator()}
	svc := &customAgentService{repo: repo}

	_, err := svc.UpdateAgent(agentCtx(), &types.CustomAgent{
		ID: "coord", Name: "x", Config: types.CustomAgentConfig{AgentMode: types.AgentModeQuickAnswer},
	}, nil)
	if !errors.Is(err, ErrAgentProtected) {
		t.Fatalf("err = %v, want ErrAgentProtected", err)
	}
}

func TestProtectedCoordinatorCannotBeDeleted(t *testing.T) {
	repo := &protectedAgentRepo{stored: protectedCoordinator()}
	svc := &customAgentService{repo: repo}

	if err := svc.DeleteAgent(agentCtx(), "coord"); !errors.Is(err, ErrAgentProtected) {
		t.Fatalf("err = %v, want ErrAgentProtected", err)
	}
	if repo.deleted {
		t.Fatal("protected coordinator was deleted")
	}
	repo.stored.Config.Protected = false
	if err := svc.DeleteAgent(agentCtx(), "coord"); err != nil || !repo.deleted {
		t.Fatalf("unprotected agent delete: err=%v deleted=%v", err, repo.deleted)
	}
}

func TestCreateAndCopyDropCoordinatorSettings(t *testing.T) {
	repo := &protectedAgentRepo{stored: protectedCoordinator()}
	svc := &customAgentService{repo: repo}

	created, err := svc.CreateAgent(agentCtx(), protectedCoordinator())
	if err != nil {
		t.Fatal(err)
	}
	if created.Config.Protected || created.Config.Delegation != nil {
		t.Fatal("generic create accepted coordinator settings")
	}
	copied, err := svc.CopyAgent(agentCtx(), "coord")
	if err != nil {
		t.Fatal(err)
	}
	if copied.Config.Protected || copied.Config.Delegation != nil {
		t.Fatal("copy kept coordinator settings")
	}
}
