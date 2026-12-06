package federation

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// SpaceService creates and maintains bot spaces: a tenant, its bot profile
// and its protected coordinator agent. Authorization is the route's job.
type SpaceService struct {
	profiles *BotProfileRepository
	tenants  interfaces.TenantService
	agents   interfaces.CustomAgentRepository
	members  interfaces.TenantMemberRepository
	models   interfaces.ModelRepository
	orgs     interfaces.OrganizationService
	shares   interfaces.AgentShareService
	events   *EventPublisher
	// sharedOrgID is the organization every space joins; empty disables it.
	sharedOrgID string
	now         func() time.Time
}

// NewSpaceService returns nil when federation is disabled.
func NewSpaceService(
	cfg *config.Config,
	profiles *BotProfileRepository,
	tenants interfaces.TenantService,
	agents interfaces.CustomAgentRepository,
	members interfaces.TenantMemberRepository,
	models interfaces.ModelRepository,
	orgs interfaces.OrganizationService,
	shares interfaces.AgentShareService,
	events *EventPublisher,
) *SpaceService {
	if cfg == nil || cfg.Federation == nil || !cfg.Federation.Enable {
		return nil
	}
	return &SpaceService{
		profiles: profiles, tenants: tenants, agents: agents, members: members, models: models, orgs: orgs,
		shares: shares, events: events, sharedOrgID: strings.TrimSpace(cfg.Federation.SharedOrgID), now: time.Now,
	}
}

// CreateSpaceRequest is the body of POST /federation/admin/spaces.
type CreateSpaceRequest struct {
	Name                    string `json:"name"`
	Description             string `json:"description"`
	Handle                  string `json:"handle"`
	DisplayName             string `json:"display_name"`
	RoleName                string `json:"role_name"`
	Avatar                  string `json:"avatar"`
	Sort                    int    `json:"sort"`
	CoordinatorDescription  string `json:"coordinator_description"`
	CoordinatorInstructions string `json:"coordinator_instructions"`
}

// CoordinatorSummary identifies a space's coordinator agent.
type CoordinatorSummary struct {
	AgentID     string `json:"agent_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SpaceView is a created space.
type SpaceView struct {
	BotProfile
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Coordinator CoordinatorSummary `json:"coordinator"`
}

func (r *CreateSpaceRequest) normalize() {
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	r.Handle = strings.TrimSpace(r.Handle)
	r.DisplayName = strings.TrimSpace(r.DisplayName)
	r.RoleName = strings.TrimSpace(r.RoleName)
	r.Avatar = strings.TrimSpace(r.Avatar)
	r.CoordinatorDescription = strings.TrimSpace(r.CoordinatorDescription)
	r.CoordinatorInstructions = strings.TrimSpace(r.CoordinatorInstructions)
	if r.Name == "" {
		r.Name = r.DisplayName
	}
}

func (r *CreateSpaceRequest) validate() error {
	if !ValidHandle(r.Handle) {
		return invalidSpace("handle must match ^bot(\\.[a-z0-9-]+)+$ and be at most 64 characters")
	}
	for _, check := range []error{
		validateText("display_name", r.DisplayName, true, maxBotNameLength),
		validateText("role_name", r.RoleName, true, maxBotNameLength),
		validateText("avatar", r.Avatar, false, maxBotAvatarLength),
		validateText("name", r.Name, true, maxSpaceNameLength),
		validateText("description", r.Description, false, maxSpaceDescription),
		validateText("coordinator_description", r.CoordinatorDescription, false, maxBotDescription),
		validateText("coordinator_instructions", r.CoordinatorInstructions, false, maxBotInstructions),
	} {
		if check != nil {
			return check
		}
	}
	return nil
}

// CreateSpace creates the tenant, its coordinator and its bot profile. The
// creator does not become a member. Earlier steps are rolled back when a
// later one fails.
func (s *SpaceService) CreateSpace(ctx context.Context, creatorID string, req CreateSpaceRequest) (*SpaceView, error) {
	req.normalize()
	if err := req.validate(); err != nil {
		return nil, err
	}
	available, err := s.profiles.HandleAvailable(ctx, req.Handle, 0)
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, ErrHandleTaken
	}
	tenant, err := s.tenants.CreateTenant(ctx, &types.Tenant{Name: req.Name, Description: req.Description})
	if err != nil {
		return nil, err
	}
	agent := newCoordinatorAgent(tenant.ID, creatorID, req)
	agent.Config.ModelID = s.defaultChatModelID(ctx, tenant.ID)
	if err := s.agents.CreateAgent(ctx, agent); err != nil {
		s.rollbackTenant(ctx, tenant.ID)
		return nil, err
	}
	now := s.now()
	profile := &BotProfile{
		TenantID:                tenant.ID,
		Enabled:                 true,
		Handle:                  req.Handle,
		DisplayName:             req.DisplayName,
		RoleName:                req.RoleName,
		Avatar:                  req.Avatar,
		CoordinatorAgentID:      agent.ID,
		CoordinatorInstructions: req.CoordinatorInstructions,
		Sort:                    req.Sort,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := s.profiles.Create(ctx, profile); err != nil {
		if delErr := s.agents.DeleteAgent(ctx, agent.ID, tenant.ID); delErr != nil {
			logger.Warnf(ctx, "Rollback coordinator %s of tenant %d failed: %v", agent.ID, tenant.ID, delErr)
		}
		s.rollbackTenant(ctx, tenant.ID)
		return nil, err
	}
	if err := s.joinSharedOrg(ctx, tenant.ID, creatorID); err != nil {
		logger.Warnf(ctx, "Space %d did not join shared organization %s: %v", tenant.ID, s.sharedOrgID, err)
	}
	return &SpaceView{
		BotProfile:  *profile,
		Name:        tenant.Name,
		Description: tenant.Description,
		Coordinator: CoordinatorSummary{AgentID: agent.ID, Name: agent.Name, Description: agent.Description},
	}, nil
}

func newCoordinatorAgent(tenantID uint64, creatorID string, req CreateSpaceRequest) *types.CustomAgent {
	now := time.Now()
	agent := &types.CustomAgent{
		ID:          uuid.New().String(),
		Name:        req.DisplayName,
		Description: req.CoordinatorDescription,
		TenantID:    tenantID,
		CreatedBy:   creatorID,
		CreatedAt:   now,
		UpdatedAt:   now,
		Config: types.CustomAgentConfig{
			AgentMode:        types.AgentModeSmartReasoning,
			AgentType:        types.AgentTypeCustom,
			SystemPrompt:     coordinatorPrompt(req.CoordinatorInstructions),
			KBSelectionMode:  "all",
			MultiTurnEnabled: true,
			Delegation: &types.AgentDelegationConfig{
				Mode:     types.DelegationModeAll,
				AgentIDs: []string{},
			},
			Protected: true,
		},
	}
	agent.EnsureCreationDefaults()
	return agent
}

// defaultChatModelID picks a built-in chat model for a new coordinator, the
// default one first. A new space has no models of its own; without a model
// the coordinator cannot answer until an admin chooses one.
func (s *SpaceService) defaultChatModelID(ctx context.Context, tenantID uint64) string {
	if s.models == nil {
		return ""
	}
	models, err := s.models.List(ctx, tenantID, types.ModelTypeKnowledgeQA, "")
	if err != nil {
		logger.Warnf(ctx, "List chat models for tenant %d failed: %v", tenantID, err)
		return ""
	}
	chosen := ""
	for _, m := range models {
		if !m.IsBuiltin {
			continue
		}
		if m.IsDefault {
			return m.ID
		}
		if chosen == "" {
			chosen = m.ID
		}
	}
	return chosen
}

// chatModels lists the chat models a coordinator in tenantID may use.
func (s *SpaceService) chatModels(ctx context.Context, tenantID uint64) ([]ModelOption, error) {
	out := []ModelOption{}
	if s.models == nil {
		return out, nil
	}
	models, err := s.models.List(ctx, tenantID, types.ModelTypeKnowledgeQA, "")
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out = append(out, ModelOption{ID: m.ID, Name: m.Name, Builtin: m.IsBuiltin})
	}
	return out, nil
}

func (s *SpaceService) rollbackTenant(ctx context.Context, tenantID uint64) {
	if err := s.tenants.DeleteTenant(ctx, tenantID); err != nil {
		logger.Warnf(ctx, "Rollback tenant %d failed: %v", tenantID, err)
	}
}

// ListSpaces returns every live bot space.
func (s *SpaceService) ListSpaces(ctx context.Context) ([]SpaceSummary, error) {
	return s.profiles.List(ctx)
}

// DeleteSpace deletes a bot space. The tenant service decorator releases the
// profile and notifies former members.
func (s *SpaceService) DeleteSpace(ctx context.Context, tenantID uint64) error {
	if _, err := s.profiles.Get(ctx, tenantID); err != nil {
		return err
	}
	if err := s.leaveSharedOrg(ctx, tenantID); err != nil {
		logger.Warnf(ctx, "Space %d did not leave shared organization %s: %v", tenantID, s.sharedOrgID, err)
	}
	return s.tenants.DeleteTenant(ctx, tenantID)
}

// HandleAvailable validates handle and reports whether a new space may use it.
func (s *SpaceService) HandleAvailable(ctx context.Context, handle string) (bool, error) {
	handle = strings.TrimSpace(handle)
	if !ValidHandle(handle) {
		return false, invalidSpace("handle must match ^bot(\\.[a-z0-9-]+)+$ and be at most 64 characters")
	}
	return s.profiles.HandleAvailable(ctx, handle, 0)
}

// MyBots lists the bots of the spaces userID belongs to.
func (s *SpaceService) MyBots(ctx context.Context, userID string) ([]MyBot, error) {
	return s.profiles.ListForUser(ctx, userID)
}

// GetBotProfile returns the profile of a bot space.
func (s *SpaceService) GetBotProfile(ctx context.Context, tenantID uint64) (*BotProfile, error) {
	return s.profiles.Get(ctx, tenantID)
}

// UpdateBotProfileRequest is the body of PUT /tenants/:id/bot-profile; nil
// fields stay unchanged.
type UpdateBotProfileRequest struct {
	Handle      *string `json:"handle"`
	DisplayName *string `json:"display_name"`
	RoleName    *string `json:"role_name"`
	Avatar      *string `json:"avatar"`
	Enabled     *bool   `json:"enabled"`
	Sort        *int    `json:"sort"`
}

// UpdateBotProfile applies req. Space administrators may change only the
// display name, role name and avatar.
func (s *SpaceService) UpdateBotProfile(
	ctx context.Context, tenantID uint64, req UpdateBotProfileRequest, systemAdmin bool,
) (*BotProfile, error) {
	p, err := s.profiles.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if !systemAdmin && (changed(req.Handle, p.Handle) || changed(req.Enabled, p.Enabled) || changed(req.Sort, p.Sort)) {
		return nil, ErrFieldForbidden
	}
	oldName := p.DisplayName
	if req.Handle != nil && strings.TrimSpace(*req.Handle) != p.Handle {
		handle := strings.TrimSpace(*req.Handle)
		if !ValidHandle(handle) {
			return nil, invalidSpace("handle must match ^bot(\\.[a-z0-9-]+)+$ and be at most 64 characters")
		}
		available, err := s.profiles.HandleAvailable(ctx, handle, tenantID)
		if err != nil {
			return nil, err
		}
		if !available {
			return nil, ErrHandleTaken
		}
		p.Handle = handle
	}
	assignTrimmed(&p.DisplayName, req.DisplayName)
	assignTrimmed(&p.RoleName, req.RoleName)
	assignTrimmed(&p.Avatar, req.Avatar)
	if req.Enabled != nil {
		p.Enabled = *req.Enabled
	}
	if req.Sort != nil {
		p.Sort = *req.Sort
	}
	for _, check := range []error{
		validateText("display_name", p.DisplayName, true, maxBotNameLength),
		validateText("role_name", p.RoleName, true, maxBotNameLength),
		validateText("avatar", p.Avatar, false, maxBotAvatarLength),
	} {
		if check != nil {
			return nil, check
		}
	}
	if err := s.profiles.Update(ctx, p); err != nil {
		return nil, err
	}
	if p.DisplayName != oldName {
		s.renameCoordinator(ctx, p, oldName)
	}
	s.publishProfileChanged(ctx, tenantID)
	return p, nil
}

// renameCoordinator keeps the coordinator's name in step with the bot name
// unless an administrator renamed the agent separately.
func (s *SpaceService) renameCoordinator(ctx context.Context, p *BotProfile, oldName string) {
	agent, err := s.agents.GetAgentByID(ctx, p.CoordinatorAgentID, p.TenantID)
	if err != nil || agent.Name != oldName {
		return
	}
	agent.Name = p.DisplayName
	agent.UpdatedAt = s.now()
	if err := s.agents.UpdateAgent(ctx, agent); err != nil {
		logger.Warnf(ctx, "Rename coordinator %s failed: %v", agent.ID, err)
	}
}

func (s *SpaceService) publishProfileChanged(ctx context.Context, tenantID uint64) {
	if s.events == nil {
		return
	}
	s.events.Publish(ctx, TenantEvent{
		Type: EventBotProfileChanged, TenantID: tenantID, UserIDs: activeMemberIDs(ctx, s.members, tenantID),
	})
}

// DelegateCandidate is an agent a coordinator could be allowed to use.
type DelegateCandidate struct {
	AgentID     string `json:"agent_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Shared marks an agent of another space shared to this one through an
	// organization; SourceName names that organization.
	Shared     bool   `json:"shared,omitempty"`
	SourceName string `json:"source_name,omitempty"`
}

// ModelOption is a chat model a coordinator may use.
type ModelOption struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Builtin bool   `json:"builtin"`
}

// CoordinatorView is the coordinator configuration of a space.
type CoordinatorView struct {
	AgentID      string                      `json:"agent_id"`
	Name         string                      `json:"name"`
	Description  string                      `json:"description"`
	Instructions string                      `json:"instructions"`
	ModelID      string                      `json:"model_id"`
	Delegation   types.AgentDelegationConfig `json:"delegation"`
	Protected    bool                        `json:"protected"`
	Candidates   []DelegateCandidate         `json:"candidates"`
	Models       []ModelOption               `json:"models"`
}

// UpdateCoordinatorRequest is the body of PUT /tenants/:id/coordinator; nil
// fields stay unchanged.
type UpdateCoordinatorRequest struct {
	Description           *string  `json:"description"`
	Instructions          *string  `json:"instructions"`
	ModelID               *string  `json:"model_id"`
	Mode                  *string  `json:"mode"`
	AgentIDs              []string `json:"agent_ids"`
	AllowTemporaryWorkers *bool    `json:"allow_temporary_workers"`
	Protected             *bool    `json:"protected"`
}

func (s *SpaceService) coordinator(ctx context.Context, tenantID uint64) (*BotProfile, *types.CustomAgent, error) {
	p, err := s.profiles.Get(ctx, tenantID)
	if err != nil {
		return nil, nil, err
	}
	agent, err := s.agents.GetAgentByID(ctx, p.CoordinatorAgentID, tenantID)
	if errors.Is(err, repository.ErrCustomAgentNotFound) {
		return nil, nil, ErrSpaceNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if agent.Config.Delegation == nil {
		agent.Config.Delegation = &types.AgentDelegationConfig{Mode: types.DelegationModeAll, AgentIDs: []string{}}
	}
	return p, agent, nil
}

func (s *SpaceService) candidates(ctx context.Context, tenantID uint64, coordinatorID string) ([]DelegateCandidate, error) {
	agents, err := s.agents.ListAgentsByTenantID(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := []DelegateCandidate{}
	seen := map[string]bool{}
	for _, a := range agents {
		if types.IsDelegationCandidate(coordinatorID, a) {
			seen[a.ID] = true
			out = append(out, DelegateCandidate{AgentID: a.ID, Name: a.Name, Description: a.Description})
		}
	}
	if s.shares == nil {
		return out, nil
	}
	shared, err := s.shares.ListSharedAgents(ctx, tenantID, types.TenantRoleFromContext(ctx))
	if err != nil {
		logger.Warnf(ctx, "List shared agents of tenant %d failed: %v", tenantID, err)
		return out, nil
	}
	for _, info := range shared {
		if info == nil || info.Agent == nil || info.Agent.TenantID == tenantID || seen[info.Agent.ID] ||
			!types.IsDelegationCandidate(coordinatorID, info.Agent) {
			continue
		}
		seen[info.Agent.ID] = true
		out = append(out, DelegateCandidate{
			AgentID: info.Agent.ID, Name: info.Agent.Name, Description: info.Agent.Description,
			Shared: true, SourceName: info.OrgName,
		})
	}
	return out, nil
}

// GetCoordinator returns the coordinator configuration and its candidates.
func (s *SpaceService) GetCoordinator(ctx context.Context, tenantID uint64) (*CoordinatorView, error) {
	p, agent, err := s.coordinator(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	candidates, err := s.candidates(ctx, tenantID, agent.ID)
	if err != nil {
		return nil, err
	}
	models, err := s.chatModels(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return coordinatorView(p, agent, candidates, models), nil
}

func coordinatorView(
	p *BotProfile, agent *types.CustomAgent, candidates []DelegateCandidate, models []ModelOption,
) *CoordinatorView {
	delegation := *agent.Config.Delegation
	if delegation.AgentIDs == nil {
		delegation.AgentIDs = []string{}
	}
	return &CoordinatorView{
		AgentID:      agent.ID,
		Name:         agent.Name,
		Description:  agent.Description,
		Instructions: p.CoordinatorInstructions,
		ModelID:      agent.Config.ModelID,
		Delegation:   delegation,
		Protected:    agent.Config.Protected,
		Candidates:   candidates,
		Models:       models,
	}
}

// UpdateCoordinator applies req. Only system administrators may allow
// temporary workers or change protection.
func (s *SpaceService) UpdateCoordinator(
	ctx context.Context, tenantID uint64, req UpdateCoordinatorRequest, systemAdmin bool,
) (*CoordinatorView, error) {
	p, agent, err := s.coordinator(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	delegation := *agent.Config.Delegation
	if !systemAdmin &&
		(changed(req.AllowTemporaryWorkers, delegation.AllowTemporaryWorkers) || changed(req.Protected, agent.Config.Protected)) {
		return nil, ErrFieldForbidden
	}
	candidates, err := s.candidates(ctx, tenantID, agent.ID)
	if err != nil {
		return nil, err
	}
	if req.Mode != nil {
		if !types.IsValidDelegationMode(*req.Mode) {
			return nil, invalidSpace("mode must be all or allowlist")
		}
		delegation.Mode = *req.Mode
	}
	if req.AgentIDs != nil {
		ids, err := allowlistIDs(req.AgentIDs, candidates)
		if err != nil {
			return nil, err
		}
		delegation.AgentIDs = ids
	}
	if req.AllowTemporaryWorkers != nil {
		delegation.AllowTemporaryWorkers = *req.AllowTemporaryWorkers
	}
	models, err := s.chatModels(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if req.ModelID != nil {
		modelID := strings.TrimSpace(*req.ModelID)
		if modelID != "" && !hasModel(models, modelID) {
			return nil, invalidSpace("model " + modelID + " is not a chat model of this space")
		}
		agent.Config.ModelID = modelID
	}
	descriptionChanged := req.Description != nil && strings.TrimSpace(*req.Description) != agent.Description
	assignTrimmed(&agent.Description, req.Description)
	if err := validateText("description", agent.Description, false, maxBotDescription); err != nil {
		return nil, err
	}
	instructionsChanged := req.Instructions != nil && strings.TrimSpace(*req.Instructions) != p.CoordinatorInstructions
	if instructionsChanged {
		p.CoordinatorInstructions = strings.TrimSpace(*req.Instructions)
		if err := validateText("instructions", p.CoordinatorInstructions, false, maxBotInstructions); err != nil {
			return nil, err
		}
		agent.Config.SystemPrompt = coordinatorPrompt(p.CoordinatorInstructions)
	}
	if req.Protected != nil {
		agent.Config.Protected = *req.Protected
	}
	agent.Config.Delegation = &delegation
	agent.UpdatedAt = s.now()
	if err := s.agents.UpdateAgent(ctx, agent); err != nil {
		return nil, err
	}
	if instructionsChanged {
		if err := s.profiles.Update(ctx, p); err != nil {
			return nil, err
		}
	}
	if descriptionChanged {
		s.publishProfileChanged(ctx, tenantID)
	}
	return coordinatorView(p, agent, candidates, models), nil
}

func hasModel(models []ModelOption, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}

func allowlistIDs(requested []string, candidates []DelegateCandidate) ([]string, error) {
	allowed := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		allowed[c.AgentID] = true
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(requested))
	for _, id := range requested {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if !allowed[id] {
			return nil, invalidSpace("agent " + id + " cannot be delegated to")
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

func changed[T comparable](requested *T, current T) bool {
	return requested != nil && *requested != current
}

func assignTrimmed(dst *string, value *string) {
	if value != nil {
		*dst = strings.TrimSpace(*value)
	}
}
