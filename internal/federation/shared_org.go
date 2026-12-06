package federation

import (
	"context"
	"errors"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// joinSharedOrg enrols a space in the shared organization as a viewer, so it
// reads what is shared there but cannot share into it. Being a member already
// is success.
func (s *SpaceService) joinSharedOrg(ctx context.Context, tenantID uint64, representativeUserID string) error {
	if s.sharedOrgID == "" || s.orgs == nil {
		return nil
	}
	err := s.orgs.AddTenantMember(ctx, s.sharedOrgID, tenantID, representativeUserID, types.OrgRoleViewer)
	if errors.Is(err, apprepo.ErrOrgMemberAlreadyExists) {
		return nil
	}
	return err
}

// leaveSharedOrg removes a space from the shared organization and withdraws
// what it shared there. A space that is not a member is left alone; the
// organization's owner space cannot leave.
func (s *SpaceService) leaveSharedOrg(ctx context.Context, tenantID uint64) error {
	if s.sharedOrgID == "" || s.orgs == nil {
		return nil
	}
	err := s.orgs.RemoveTenantMember(ctx, s.sharedOrgID, tenantID, "", tenantID)
	if errors.Is(err, apprepo.ErrOrgMemberNotFound) {
		return nil
	}
	return err
}

// SyncSharedOrg enrols every existing space that is not yet a member of the
// shared organization and returns how many joined. It runs at startup, so
// setting FEDERATION_SHARED_ORG_ID covers spaces created before it and
// retries joins that failed at creation.
func (s *SpaceService) SyncSharedOrg(ctx context.Context) (int, error) {
	if s == nil || s.sharedOrgID == "" || s.orgs == nil {
		return 0, nil
	}
	if _, err := s.orgs.GetOrganization(ctx, s.sharedOrgID); err != nil {
		return 0, err
	}
	spaces, err := s.profiles.List(ctx)
	if err != nil {
		return 0, err
	}
	joined := 0
	for _, space := range spaces {
		_, err := s.orgs.GetTenantMember(ctx, s.sharedOrgID, space.TenantID)
		if err == nil {
			continue
		}
		if !errors.Is(err, service.ErrTenantNotInOrg) {
			return joined, err
		}
		if err := s.joinSharedOrg(ctx, space.TenantID, ""); err != nil {
			logger.Warnf(ctx, "Space %d did not join shared organization %s: %v", space.TenantID, s.sharedOrgID, err)
			continue
		}
		joined++
	}
	return joined, nil
}
