package federation_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/types"
)

const sharedOrgID = "00000000-0000-0000-0000-0000000000aa"

func seedSharedOrg(t *testing.T, f *spaceFixture, ownerTenantID uint64) {
	t.Helper()
	require.NoError(t, f.db.Create(&types.Organization{
		ID: sharedOrgID, Name: "全局共享", OwnerID: "admin-1", OwnerTenantID: ownerTenantID,
		InviteCode: "shared-invite", MemberLimit: 0,
	}).Error)
	require.NoError(t, f.db.Create(&types.OrganizationTenantMember{
		ID: "owner-member", OrganizationID: sharedOrgID, TenantID: ownerTenantID, Role: types.OrgRoleAdmin,
	}).Error)
}

func sharedOrgRole(t *testing.T, f *spaceFixture, tenantID uint64) types.OrgMemberRole {
	t.Helper()
	var rows []types.OrganizationTenantMember
	require.NoError(t, f.db.Where("organization_id = ? AND tenant_id = ?", sharedOrgID, tenantID).Find(&rows).Error)
	if len(rows) == 0 {
		return ""
	}
	return rows[0].Role
}

func TestSpacesJoinSharedOrgAsViewerAndLeaveOnDelete(t *testing.T) {
	f := newSpaceFixtureWithSharedOrg(t, sharedOrgID)
	seedSharedOrg(t, f, 9999)
	space := f.create(t, "bot.weather", "天气助手")

	require.Equal(t, types.OrgRoleViewer, sharedOrgRole(t, f, space.TenantID))

	require.NoError(t, f.spaces.DeleteSpace(context.Background(), space.TenantID))
	require.Empty(t, sharedOrgRole(t, f, space.TenantID))
	require.Equal(t, types.OrgRoleAdmin, sharedOrgRole(t, f, 9999))
}

func TestSyncSharedOrgEnrolsMissingSpacesOnce(t *testing.T) {
	f := newSpaceFixtureWithSharedOrg(t, sharedOrgID)
	ctx := context.Background()
	early := f.create(t, "bot.early", "早期助手")
	seedSharedOrg(t, f, early.TenantID)
	late := f.create(t, "bot.late", "后来助手")
	require.NoError(t, f.db.Where("organization_id = ? AND tenant_id = ?", sharedOrgID, late.TenantID).
		Delete(&types.OrganizationTenantMember{}).Error)

	joined, err := f.spaces.SyncSharedOrg(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, joined)
	require.Equal(t, types.OrgRoleViewer, sharedOrgRole(t, f, late.TenantID))
	require.Equal(t, types.OrgRoleAdmin, sharedOrgRole(t, f, early.TenantID))

	joined, err = f.spaces.SyncSharedOrg(ctx)
	require.NoError(t, err)
	require.Zero(t, joined)
}

func TestMissingSharedOrgDoesNotBlockSpaces(t *testing.T) {
	f := newSpaceFixtureWithSharedOrg(t, sharedOrgID)
	space := f.create(t, "bot.weather", "天气助手")

	require.Empty(t, sharedOrgRole(t, f, space.TenantID))
	_, err := f.spaces.SyncSharedOrg(context.Background())
	require.Error(t, err)
	require.NoError(t, f.spaces.DeleteSpace(context.Background(), space.TenantID))
}

func TestSyncSharedOrgIsNoOpWhenUnset(t *testing.T) {
	f := newSpaceFixture(t)
	f.create(t, "bot.weather", "天气助手")

	joined, err := f.spaces.SyncSharedOrg(context.Background())
	require.NoError(t, err)
	require.Zero(t, joined)
}

func TestCoordinatorCandidatesIncludeAgentsSharedToTheSpace(t *testing.T) {
	f := newSpaceFixtureWithSharedOrg(t, sharedOrgID)
	ctx := context.Background()
	public := f.create(t, "bot.public", "公共")
	seedSharedOrg(t, f, public.TenantID)
	space := f.create(t, "bot.weather", "天气助手")
	f.addAgent(t, space.TenantID, "weather", types.AgentModeSmartReasoning)
	f.addAgent(t, public.TenantID, "policy", types.AgentModeSmartReasoning)
	f.addAgent(t, public.TenantID, "unshared", types.AgentModeSmartReasoning)
	for _, id := range []string{"policy", public.CoordinatorAgentID} {
		require.NoError(t, f.db.Create(&types.AgentShare{
			ID: "share-" + id, AgentID: id, OrganizationID: sharedOrgID, SharedByUserID: "admin-1",
			SourceTenantID: public.TenantID, Permission: types.OrgRoleViewer,
		}).Error)
	}

	view, err := f.spaces.GetCoordinator(ctx, space.TenantID)
	require.NoError(t, err)
	require.Len(t, view.Candidates, 2)
	require.Equal(t, "weather", view.Candidates[0].AgentID)
	require.False(t, view.Candidates[0].Shared)
	require.Equal(t, "policy", view.Candidates[1].AgentID)
	require.True(t, view.Candidates[1].Shared)
	require.Equal(t, "全局共享", view.Candidates[1].SourceName)

	allowlist := types.DelegationModeAllowlist
	view, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{
		Mode: &allowlist, AgentIDs: []string{"policy"},
	}, false)
	require.NoError(t, err)
	require.Equal(t, []string{"policy"}, view.Delegation.AgentIDs)
	_, err = f.spaces.UpdateCoordinator(ctx, space.TenantID, federation.UpdateCoordinatorRequest{
		Mode: &allowlist, AgentIDs: []string{"unshared"},
	}, false)
	require.ErrorIs(t, err, federation.ErrInvalidSpace)
}
