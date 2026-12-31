package federation

import (
	"context"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// AdminAutomationFilter filters system-wide automations for platform admins.
type AdminAutomationFilter struct {
	TenantID uint64
	Enabled  *bool
	Keyword  string
}

// AdminAutomationItem is one automation row returned to platform admins.
type AdminAutomationItem struct {
	ID                  string                  `json:"id"`
	TenantID            uint64                  `json:"tenant_id"`
	TenantName          string                  `json:"tenant_name"`
	OwnerUserID         string                  `json:"owner_user_id"`
	OwnerUsername       string                  `json:"owner_username"`
	OwnerEmail          string                  `json:"owner_email"`
	Name                string                  `json:"name"`
	Description         string                  `json:"description"`
	Trigger             types.AutomationTrigger `json:"trigger"`
	Enabled             bool                    `json:"enabled"`
	NextRunAt           *time.Time              `json:"next_run_at"`
	LastRunAt           *time.Time              `json:"last_run_at"`
	LastRunStatus       string                  `json:"last_run_status"`
	ConsecutiveFailures int                     `json:"consecutive_failures"`
	PausedReason        string                  `json:"paused_reason"`
	CreatedAt           time.Time               `json:"created_at"`
}

// ListAdminAutomations returns automations across all spaces (or one space) for platform admins.
func (s *SpaceService) ListAdminAutomations(ctx context.Context, filter AdminAutomationFilter) ([]AdminAutomationItem, error) {
	if s == nil || s.profiles == nil || s.profiles.db == nil {
		return []AdminAutomationItem{}, nil
	}
	db := s.profiles.db.WithContext(ctx)
	q := db.Model(&types.Automation{})
	if filter.TenantID > 0 {
		q = q.Where("tenant_id = ?", filter.TenantID)
	}
	if filter.Enabled != nil {
		q = q.Where("enabled = ?", *filter.Enabled)
	}
	if kw := strings.TrimSpace(filter.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name LIKE ? OR description LIKE ? OR instruction LIKE ?", like, like, like)
	}
	var rows []types.Automation
	if err := q.Order("created_at DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []AdminAutomationItem{}, nil
	}

	tenantIDs := make([]uint64, 0, len(rows))
	userIDs := make([]string, 0, len(rows))
	tSeen := make(map[uint64]struct{})
	uSeen := make(map[string]struct{})
	for _, r := range rows {
		if _, ok := tSeen[r.TenantID]; !ok {
			tSeen[r.TenantID] = struct{}{}
			tenantIDs = append(tenantIDs, r.TenantID)
		}
		if r.OwnerUserID != "" {
			if _, ok := uSeen[r.OwnerUserID]; !ok {
				uSeen[r.OwnerUserID] = struct{}{}
				userIDs = append(userIDs, r.OwnerUserID)
			}
		}
	}

	tenantNames := make(map[uint64]string, len(tenantIDs))
	var tenants []types.Tenant
	if err := db.Select("id, name").Where("id IN ?", tenantIDs).Find(&tenants).Error; err == nil {
		for _, t := range tenants {
			tenantNames[t.ID] = t.Name
		}
	}
	var profiles []BotProfile
	if err := db.Select("tenant_id, display_name").Where("tenant_id IN ?", tenantIDs).Find(&profiles).Error; err == nil {
		for _, p := range profiles {
			if strings.TrimSpace(p.DisplayName) != "" {
				tenantNames[p.TenantID] = p.DisplayName
			}
		}
	}

	userByID := make(map[string]types.User, len(userIDs))
	if len(userIDs) > 0 {
		var users []types.User
		if err := db.Select("id, username, email").Where("id IN ?", userIDs).Find(&users).Error; err == nil {
			for _, u := range users {
				userByID[u.ID] = u
			}
		}
	}

	out := make([]AdminAutomationItem, 0, len(rows))
	for _, r := range rows {
		u := userByID[r.OwnerUserID]
		out = append(out, AdminAutomationItem{
			ID:                  r.ID,
			TenantID:            r.TenantID,
			TenantName:          tenantNames[r.TenantID],
			OwnerUserID:         r.OwnerUserID,
			OwnerUsername:       u.Username,
			OwnerEmail:          u.Email,
			Name:                r.Name,
			Description:         r.Description,
			Trigger:             r.Trigger,
			Enabled:             r.Enabled,
			NextRunAt:           r.NextRunAt,
			LastRunAt:           r.LastRunAt,
			LastRunStatus:       r.LastRunStatus,
			ConsecutiveFailures: r.ConsecutiveFailures,
			PausedReason:        r.PausedReason,
			CreatedAt:           r.CreatedAt,
		})
	}
	return out, nil
}

// PauseAdminAutomation forcibly pauses any automation by ID for platform admins.
func (s *SpaceService) PauseAdminAutomation(ctx context.Context, id string) error {
	if s == nil || s.profiles == nil || s.profiles.db == nil {
		return ErrSpaceNotFound
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrInvalidSpace
	}
	res := s.profiles.db.WithContext(ctx).Model(&types.Automation{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"enabled":       false,
			"next_run_at":   nil,
			"paused_reason": "平台管理员已强制暂停",
			"updated_at":    s.now().UTC(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrSpaceNotFound
	}
	return nil
}
