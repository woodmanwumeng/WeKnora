package federation_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type spaceFixture struct {
	db      *gorm.DB
	rdb     *redis.Client
	agents  interfaces.CustomAgentRepository
	members interfaces.TenantMemberService
	spaces  *federation.SpaceService
}

func newSpaceFixture(t *testing.T) *spaceFixture {
	t.Helper()
	return newSpaceFixtureWithSharedOrg(t, "")
}

func newSpaceFixtureWithSharedOrg(t *testing.T, sharedOrgID string) *spaceFixture {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "spaces.db") + "?_busy_timeout=10000"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&types.Tenant{}, &types.TenantMember{}, &types.CustomAgent{}, &federation.BotProfile{}, &types.Model{},
		&types.Organization{}, &types.OrganizationTenantMember{}, &types.KnowledgeBaseShare{}, &types.AgentShare{},
		&types.TenantDisabledSharedAgent{}, &types.User{},
	))

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cfg := &config.Config{Federation: &config.FederationConfig{Enable: true, SharedOrgID: sharedOrgID}}
	events := federation.NewEventPublisher(cfg, rdb)

	memberRepo := apprepo.NewTenantMemberRepository(db)
	profiles := federation.NewBotProfileRepository(db)
	tenants := federation.DecorateTenantService(
		service.NewTenantService(apprepo.NewTenantRepository(db), nil, nil), memberRepo, profiles, events)
	members := federation.DecorateTenantMemberService(
		service.NewTenantMemberService(memberRepo, nil, nil, nil), events)
	agents := apprepo.NewCustomAgentRepository(db)
	orgRepo := apprepo.NewOrganizationRepository(db)
	orgs := service.NewOrganizationService(orgRepo, apprepo.NewUserRepository(db),
		apprepo.NewKBShareRepository(db), apprepo.NewAgentShareRepository(db))
	shares := service.NewAgentShareService(apprepo.NewAgentShareRepository(db),
		apprepo.NewTenantDisabledSharedAgentRepository(db), orgRepo, agents, apprepo.NewUserRepository(db),
		apprepo.NewWebSearchProviderRepository(db), apprepo.NewKnowledgeBaseRepository(db))
	return &spaceFixture{
		db:      db,
		rdb:     rdb,
		agents:  agents,
		members: members,
		spaces: federation.NewSpaceService(cfg, profiles, tenants, agents, memberRepo,
			apprepo.NewModelRepository(db), orgs, shares, events),
	}
}

func (f *spaceFixture) create(t *testing.T, handle, name string) *federation.SpaceView {
	t.Helper()
	view, err := f.spaces.CreateSpace(context.Background(), "admin-1", federation.CreateSpaceRequest{
		Handle:                 handle,
		DisplayName:            name,
		RoleName:               name,
		CoordinatorDescription: "回答" + name + "相关问题",
	})
	require.NoError(t, err)
	return view
}

func (f *spaceFixture) events(t *testing.T) []federation.TenantEvent {
	t.Helper()
	entries, err := f.rdb.XRange(context.Background(), federation.TenantEventStream, "-", "+").Result()
	require.NoError(t, err)
	out := make([]federation.TenantEvent, 0, len(entries))
	for _, e := range entries {
		var evt federation.TenantEvent
		require.NoError(t, json.Unmarshal([]byte(e.Values["payload"].(string)), &evt))
		out = append(out, evt)
	}
	return out
}

func (f *spaceFixture) addAgent(t *testing.T, tenantID uint64, id string, mode string) {
	t.Helper()
	require.NoError(t, f.agents.CreateAgent(context.Background(), &types.CustomAgent{
		ID: id, Name: id, TenantID: tenantID, Config: types.CustomAgentConfig{AgentMode: mode},
	}))
}

func TestCreateSpaceBuildsProtectedCoordinator(t *testing.T) {
	f := newSpaceFixture(t)
	view := f.create(t, "bot.common.weather", "天气助手")

	require.NotZero(t, view.TenantID)
	require.Equal(t, "天气助手", view.Name)
	require.True(t, view.Enabled)
	agent, err := f.agents.GetAgentByID(context.Background(), view.CoordinatorAgentID, view.TenantID)
	require.NoError(t, err)
	require.Equal(t, "天气助手", agent.Name)
	require.Equal(t, "回答天气助手相关问题", agent.Description)
	require.True(t, agent.IsAgentMode())
	require.True(t, agent.Config.Protected)
	require.Equal(t, types.DelegationModeAll, agent.Config.Delegation.Mode)
	require.False(t, agent.Config.Delegation.AllowTemporaryWorkers)
	require.Equal(t, "all", agent.Config.KBSelectionMode)
	require.Contains(t, agent.Config.SystemPrompt, "<delegate_agents>")
	require.Equal(t, "admin-1", agent.CreatedBy)

	var memberCount int64
	require.NoError(t, f.db.Model(&types.TenantMember{}).Where("tenant_id = ?", view.TenantID).Count(&memberCount).Error)
	require.Zero(t, memberCount, "creator must not become a member")
}

func TestCreateSpaceRejectsBadOrTakenHandle(t *testing.T) {
	f := newSpaceFixture(t)
	f.create(t, "bot.hr", "人资专责")

	_, err := f.spaces.CreateSpace(context.Background(), "admin-1", federation.CreateSpaceRequest{
		Handle: "bot.hr", DisplayName: "另一个", RoleName: "另一个",
	})
	require.ErrorIs(t, err, federation.ErrHandleTaken)

	for _, handle := range []string{"hr", "bot", "bot.HR", "bot..x", "bot.x_y"} {
		_, err := f.spaces.CreateSpace(context.Background(), "admin-1", federation.CreateSpaceRequest{
			Handle: handle, DisplayName: "x", RoleName: "x",
		})
		require.ErrorIs(t, err, federation.ErrInvalidSpace, handle)
	}
	var tenants int64
	require.NoError(t, f.db.Model(&types.Tenant{}).Count(&tenants).Error)
	require.EqualValues(t, 1, tenants, "rejected requests must not leave tenants behind")
}

func TestMyBotsListsEnabledSpacesOfActiveMemberships(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	weather := f.create(t, "bot.weather", "天气助手")
	hr := f.create(t, "bot.hr", "人资专责")
	f.create(t, "bot.other", "其他")
	_, err := f.members.AddMember(ctx, "user-1", weather.TenantID, types.TenantRoleContributor, nil)
	require.NoError(t, err)
	_, err = f.members.AddMember(ctx, "user-1", hr.TenantID, types.TenantRoleAdmin, nil)
	require.NoError(t, err)
	disabled := false
	_, err = f.spaces.UpdateBotProfile(ctx, hr.TenantID, federation.UpdateBotProfileRequest{Enabled: &disabled}, true)
	require.NoError(t, err)

	bots, err := f.spaces.MyBots(ctx, "user-1")
	require.NoError(t, err)
	require.Len(t, bots, 1)
	require.Equal(t, "bot.weather", bots[0].Handle)
	require.Equal(t, types.TenantRoleContributor, bots[0].Role)
	require.Equal(t, "回答天气助手相关问题", bots[0].CoordinatorDescription)

	require.NoError(t, f.members.RemoveMember(ctx, "user-1", weather.TenantID))
	bots, err = f.spaces.MyBots(ctx, "user-1")
	require.NoError(t, err)
	require.Empty(t, bots)
}

func TestMemberChangesPublishEvents(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	space := f.create(t, "bot.weather", "天气助手")
	_, err := f.members.AddMember(ctx, "user-1", space.TenantID, types.TenantRoleContributor, nil)
	require.NoError(t, err)
	require.NoError(t, f.members.UpdateRole(ctx, "user-1", space.TenantID, types.TenantRoleAdmin))
	require.NoError(t, f.members.RemoveMember(ctx, "user-1", space.TenantID))
	_, err = f.members.AddMember(ctx, "user-1", space.TenantID, "bogus", nil)
	require.Error(t, err)

	events := f.events(t)
	require.Len(t, events, 3, "failed changes publish nothing")
	require.Equal(t, federation.EventMemberAdded, events[0].Type)
	require.Equal(t, "contributor", events[0].Role)
	require.Equal(t, "user-1", events[0].UserID)
	require.Equal(t, space.TenantID, events[0].TenantID)
	require.Equal(t, federation.EventMemberRoleChanged, events[1].Type)
	require.Equal(t, "admin", events[1].Role)
	require.Equal(t, federation.EventMemberRemoved, events[2].Type)
	require.False(t, events[2].At.IsZero())
}

func TestDeleteSpaceNotifiesFormerMembersAndFreesHandle(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	space := f.create(t, "bot.weather", "天气助手")
	_, err := f.members.AddMember(ctx, "user-1", space.TenantID, types.TenantRoleContributor, nil)
	require.NoError(t, err)

	require.NoError(t, f.spaces.DeleteSpace(ctx, space.TenantID))
	require.ErrorIs(t, f.spaces.DeleteSpace(ctx, space.TenantID), federation.ErrSpaceNotFound)

	events := f.events(t)
	last := events[len(events)-1]
	require.Equal(t, federation.EventTenantDeleted, last.Type)
	require.Equal(t, []string{"user-1"}, last.UserIDs)
	available, err := f.spaces.HandleAvailable(ctx, "bot.weather")
	require.NoError(t, err)
	require.True(t, available)
	f.create(t, "bot.weather", "新天气助手")
}

func TestHandleOfTenantDeletedElsewhereIsReclaimed(t *testing.T) {
	f := newSpaceFixture(t)
	space := f.create(t, "bot.weather", "天气助手")
	require.NoError(t, f.db.Where("id = ?", space.TenantID).Delete(&types.Tenant{}).Error)

	f.create(t, "bot.weather", "新天气助手")
}

func TestSpaceAdminMayEditOnlyNamesAndAvatar(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	space := f.create(t, "bot.weather", "天气助手")
	_, err := f.members.AddMember(ctx, "user-1", space.TenantID, types.TenantRoleContributor, nil)
	require.NoError(t, err)

	handle := "bot.renamed"
	_, err = f.spaces.UpdateBotProfile(ctx, space.TenantID, federation.UpdateBotProfileRequest{Handle: &handle}, false)
	require.ErrorIs(t, err, federation.ErrFieldForbidden)
	same := "bot.weather"
	name, role := "晴雨助手", "气象专责"
	profile, err := f.spaces.UpdateBotProfile(ctx, space.TenantID, federation.UpdateBotProfileRequest{
		Handle: &same, DisplayName: &name, RoleName: &role,
	}, false)
	require.NoError(t, err)
	require.Equal(t, "晴雨助手", profile.DisplayName)
	require.Equal(t, "气象专责", profile.RoleName)

	agent, err := f.agents.GetAgentByID(ctx, space.CoordinatorAgentID, space.TenantID)
	require.NoError(t, err)
	require.Equal(t, "晴雨助手", agent.Name, "coordinator name follows the bot name")
	events := f.events(t)
	last := events[len(events)-1]
	require.Equal(t, federation.EventBotProfileChanged, last.Type)
	require.Equal(t, []string{"user-1"}, last.UserIDs)

	profile, err = f.spaces.UpdateBotProfile(ctx, space.TenantID, federation.UpdateBotProfileRequest{Handle: &handle}, true)
	require.NoError(t, err)
	require.Equal(t, "bot.renamed", profile.Handle)
}

func TestUpdateCoordinatorValidatesAllowlist(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	space := f.create(t, "bot.weather", "天气助手")
	other := f.create(t, "bot.other", "其他")
	f.addAgent(t, space.TenantID, "weather", types.AgentModeSmartReasoning)
	f.addAgent(t, space.TenantID, "quick", types.AgentModeQuickAnswer)
	f.addAgent(t, other.TenantID, "foreign", types.AgentModeSmartReasoning)

	view, err := f.spaces.GetCoordinator(ctx, space.TenantID)
	require.NoError(t, err)
	require.Len(t, view.Candidates, 1)
	require.Equal(t, "weather", view.Candidates[0].AgentID)

	allowlist := types.DelegationModeAllowlist
	for _, bad := range [][]string{{"quick"}, {"foreign"}, {space.CoordinatorAgentID}} {
		_, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{
			Mode: &allowlist, AgentIDs: bad,
		}, false)
		require.ErrorIs(t, err, federation.ErrInvalidSpace, bad)
	}
	instructions := "只回答国内城市"
	view, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{
		Mode: &allowlist, AgentIDs: []string{"weather", "weather"}, Instructions: &instructions,
	}, false)
	require.NoError(t, err)
	require.Equal(t, []string{"weather"}, view.Delegation.AgentIDs)
	require.Equal(t, "只回答国内城市", view.Instructions)

	agent, err := f.agents.GetAgentByID(ctx, space.CoordinatorAgentID, space.TenantID)
	require.NoError(t, err)
	require.Equal(t, types.DelegationModeAllowlist, agent.Config.Delegation.Mode)
	require.Contains(t, agent.Config.SystemPrompt, "只回答国内城市")
	require.True(t, agent.Config.Protected)
}

func TestOnlySystemAdminChangesTemporaryWorkersAndProtection(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	space := f.create(t, "bot.weather", "天气助手")
	yes, no := true, false

	_, err := f.spaces.UpdateCoordinator(ctx, space.TenantID,
		federation.UpdateCoordinatorRequest{AllowTemporaryWorkers: &yes}, false)
	require.ErrorIs(t, err, federation.ErrFieldForbidden)
	_, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{Protected: &no}, false)
	require.ErrorIs(t, err, federation.ErrFieldForbidden)
	_, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{Protected: &yes}, false)
	require.NoError(t, err, "restating the current value is allowed")

	view, err := f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{
		AllowTemporaryWorkers: &yes, Protected: &no,
	}, true)
	require.NoError(t, err)
	require.True(t, view.Delegation.AllowTemporaryWorkers)
	require.False(t, view.Protected)
}

func TestEventPublisherDisabledWithoutFederationOrRedis(t *testing.T) {
	require.Nil(t, federation.NewEventPublisher(&config.Config{Federation: &config.FederationConfig{}}, nil))
	var publisher *federation.EventPublisher
	publisher.Publish(context.Background(), federation.TenantEvent{Type: federation.EventMemberAdded, At: time.Now()})
}

func TestCoordinatorDefaultsToBuiltinChatModelAndValidatesChoice(t *testing.T) {
	f := newSpaceFixture(t)
	ctx := context.Background()
	for _, m := range []*types.Model{
		{ID: "builtin-plain", Name: "内置", Type: types.ModelTypeKnowledgeQA, IsBuiltin: true},
		{ID: "builtin-default", Name: "内置默认", Type: types.ModelTypeKnowledgeQA, IsBuiltin: true, IsDefault: true},
		{ID: "builtin-embed", Name: "向量", Type: types.ModelTypeEmbedding, IsBuiltin: true, IsDefault: true},
	} {
		require.NoError(t, f.db.Create(m).Error)
	}
	space := f.create(t, "bot.weather", "天气助手")
	view, err := f.spaces.GetCoordinator(ctx, space.TenantID)
	require.NoError(t, err)
	require.Equal(t, "builtin-default", view.ModelID)
	require.Len(t, view.Models, 2)

	other := f.create(t, "bot.other", "其他")
	require.NoError(t, f.db.Create(&types.Model{
		ID: "foreign", Name: "别的空间", Type: types.ModelTypeKnowledgeQA, TenantID: other.TenantID,
	}).Error)
	require.NoError(t, f.db.Create(&types.Model{
		ID: "own", Name: "本空间", Type: types.ModelTypeKnowledgeQA, TenantID: space.TenantID,
	}).Error)
	for _, bad := range []string{"foreign", "builtin-embed", "missing"} {
		id := bad
		_, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{ModelID: &id}, false)
		require.ErrorIs(t, err, federation.ErrInvalidSpace, bad)
	}
	own := " own "
	view, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{ModelID: &own}, false)
	require.NoError(t, err)
	require.Equal(t, "own", view.ModelID)
	agent, err := f.agents.GetAgentByID(ctx, space.CoordinatorAgentID, space.TenantID)
	require.NoError(t, err)
	require.Equal(t, "own", agent.Config.ModelID)
}

func TestCoordinatorWithoutBuiltinModelHasNoModel(t *testing.T) {
	f := newSpaceFixture(t)
	space := f.create(t, "bot.weather", "天气助手")
	view, err := f.spaces.GetCoordinator(context.Background(), space.TenantID)
	require.NoError(t, err)
	require.Empty(t, view.ModelID)
	require.Empty(t, view.Models)
}
