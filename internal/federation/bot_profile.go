package federation

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	maxHandleLength       = 64
	maxBotNameLength      = 64
	maxBotAvatarLength    = 500
	maxBotDescription     = 2000
	maxBotInstructions    = 4000
	maxSpaceNameLength    = 128
	maxSpaceDescription   = 1000
	botProfilesTable      = "tenant_bot_profiles"
	activeMembershipQuery = "tenant_members.deleted_at IS NULL AND tenant_members.status = ?"
)

var handlePattern = regexp.MustCompile(`^bot(\.[a-z0-9-]+)+$`)

// BotProfile is the box-im presentation of a space. One row per bot space;
// the tenant row stays upstream-owned.
type BotProfile struct {
	TenantID                uint64    `json:"tenant_id" gorm:"primaryKey;autoIncrement:false"`
	Enabled                 bool      `json:"enabled"`
	Handle                  string    `json:"handle" gorm:"type:varchar(64);uniqueIndex:uk_tenant_bot_profiles_handle"`
	DisplayName             string    `json:"display_name"`
	RoleName                string    `json:"role_name"`
	Avatar                  string    `json:"avatar"`
	CoordinatorAgentID      string    `json:"coordinator_agent_id"`
	CoordinatorInstructions string    `json:"-"`
	Sort                    int       `json:"sort"`
	CreatedAt               time.Time `json:"created_at"`
	UpdatedAt               time.Time `json:"updated_at"`
}

func (BotProfile) TableName() string { return botProfilesTable }

// ValidHandle reports whether handle has the bot.xxx form and fits the column.
func ValidHandle(handle string) bool {
	return len(handle) <= maxHandleLength && handlePattern.MatchString(handle)
}

func validateText(field, value string, required bool, limit int) error {
	if required && strings.TrimSpace(value) == "" {
		return invalidSpace(field + " is required")
	}
	if utf8.RuneCountInString(value) > limit {
		return invalidSpace(field + " is too long")
	}
	return nil
}

// BotProfileRepository stores bot profiles.
type BotProfileRepository struct {
	db *gorm.DB
}

func NewBotProfileRepository(db *gorm.DB) *BotProfileRepository {
	return &BotProfileRepository{db: db}
}

// Get returns the profile of a live tenant, or ErrSpaceNotFound.
func (r *BotProfileRepository) Get(ctx context.Context, tenantID uint64) (*BotProfile, error) {
	var p BotProfile
	err := r.db.WithContext(ctx).Table(botProfilesTable).
		Joins("JOIN tenants ON tenants.id = tenant_bot_profiles.tenant_id AND tenants.deleted_at IS NULL").
		Where("tenant_bot_profiles.tenant_id = ?", tenantID).
		Select("tenant_bot_profiles.*").Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSpaceNotFound
	}
	return &p, err
}

// HandleAvailable reports whether no live space uses handle.
func (r *BotProfileRepository) HandleAvailable(ctx context.Context, handle string, exceptTenantID uint64) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Table(botProfilesTable).
		Joins("JOIN tenants ON tenants.id = tenant_bot_profiles.tenant_id AND tenants.deleted_at IS NULL").
		Where("tenant_bot_profiles.handle = ? AND tenant_bot_profiles.tenant_id <> ?", handle, exceptTenantID).
		Count(&count).Error
	return count == 0, err
}

// Create inserts p, first releasing the handle if it still belongs to a
// tenant deleted outside the space service.
func (r *BotProfileRepository) Create(ctx context.Context, p *BotProfile) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("handle = ? AND tenant_id NOT IN (?)", p.Handle,
			tx.Table("tenants").Select("id").Where("deleted_at IS NULL")).
			Delete(&BotProfile{}).Error; err != nil {
			return err
		}
		if err := tx.Create(p).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrHandleTaken
			}
			return err
		}
		return nil
	})
}

// Update writes every mutable column of p.
func (r *BotProfileRepository) Update(ctx context.Context, p *BotProfile) error {
	p.UpdatedAt = time.Now()
	err := r.db.WithContext(ctx).Model(&BotProfile{}).Where("tenant_id = ?", p.TenantID).
		Select("enabled", "handle", "display_name", "role_name", "avatar",
			"coordinator_instructions", "sort", "updated_at").
		Updates(p).Error
	if isUniqueViolation(err) {
		return ErrHandleTaken
	}
	return err
}

// Delete removes the profile of tenantID; missing rows are not an error.
func (r *BotProfileRepository) Delete(ctx context.Context, tenantID uint64) error {
	return r.db.WithContext(ctx).Where("tenant_id = ?", tenantID).Delete(&BotProfile{}).Error
}

// SpaceSummary is one row of the platform admin space list.
type SpaceSummary struct {
	BotProfile
	Name        string `json:"name"`
	Description string `json:"description"`
	MemberCount int64  `json:"member_count"`
}

// List returns every live bot space ordered by sort then display name.
func (r *BotProfileRepository) List(ctx context.Context) ([]SpaceSummary, error) {
	var rows []SpaceSummary
	members := r.db.Table("tenant_members").Select("count(*)").
		Where("tenant_members.tenant_id = tenant_bot_profiles.tenant_id").
		Where(activeMembershipQuery, types.TenantMemberStatusActive)
	err := r.db.WithContext(ctx).Table(botProfilesTable).
		Joins("JOIN tenants ON tenants.id = tenant_bot_profiles.tenant_id AND tenants.deleted_at IS NULL").
		Select("tenant_bot_profiles.*, tenants.name AS name, tenants.description AS description, (?) AS member_count",
			members).
		Order("tenant_bot_profiles.sort, tenant_bot_profiles.display_name, tenant_bot_profiles.tenant_id").
		Scan(&rows).Error
	return rows, err
}

// MyBot is one entry of GET /auth/me/bots.
type MyBot struct {
	TenantID               uint64           `json:"tenant_id"`
	Handle                 string           `json:"handle"`
	DisplayName            string           `json:"display_name"`
	RoleName               string           `json:"role_name"`
	Avatar                 string           `json:"avatar"`
	Sort                   int              `json:"sort"`
	Role                   types.TenantRole `json:"role"`
	CoordinatorAgentID     string           `json:"coordinator_agent_id"`
	CoordinatorName        string           `json:"coordinator_name"`
	CoordinatorDescription string           `json:"coordinator_description"`
}

// ListForUser returns the enabled bots of every live space userID is an
// active member of.
func (r *BotProfileRepository) ListForUser(ctx context.Context, userID string) ([]MyBot, error) {
	rows := []MyBot{}
	err := r.db.WithContext(ctx).Table(botProfilesTable).
		Joins("JOIN tenants ON tenants.id = tenant_bot_profiles.tenant_id AND tenants.deleted_at IS NULL").
		Joins("JOIN tenant_members ON tenant_members.tenant_id = tenant_bot_profiles.tenant_id AND "+
			"tenant_members.user_id = ? AND "+activeMembershipQuery, userID, types.TenantMemberStatusActive).
		Joins("LEFT JOIN custom_agents ON custom_agents.id = tenant_bot_profiles.coordinator_agent_id AND "+
			"custom_agents.tenant_id = tenant_bot_profiles.tenant_id AND custom_agents.deleted_at IS NULL").
		Where("tenant_bot_profiles.enabled = ?", true).
		Select("tenant_bot_profiles.tenant_id, tenant_bot_profiles.handle, tenant_bot_profiles.display_name, " +
			"tenant_bot_profiles.role_name, tenant_bot_profiles.avatar, tenant_bot_profiles.sort, " +
			"tenant_members.role AS role, tenant_bot_profiles.coordinator_agent_id, " +
			"COALESCE(custom_agents.name, '') AS coordinator_name, " +
			"COALESCE(custom_agents.description, '') AS coordinator_description").
		Order("tenant_bot_profiles.sort, tenant_bot_profiles.display_name, tenant_bot_profiles.tenant_id").
		Scan(&rows).Error
	return rows, err
}
