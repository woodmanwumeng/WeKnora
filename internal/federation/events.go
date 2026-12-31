package federation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	// TenantEventStream is the Redis stream bot-platform consumes.
	TenantEventStream    = "wk:tenant:event"
	tenantEventStreamLen = 100000

	EventMemberAdded            = "member_added"
	EventMemberRoleChanged      = "member_role_changed"
	EventMemberRemoved          = "member_removed"
	EventBotProfileChanged      = "bot_profile_changed"
	EventTenantDeleted          = "tenant_deleted"
	EventAutomationNotification = "automation_notification"
	tenantEventPayloadField     = "payload"
)

// TenantEvent is one entry of TenantEventStream. UserID names the member a
// membership event is about; UserIDs lists the members to notify of
// space-wide events, captured before a deletion removes them.
type TenantEvent struct {
	Type     string    `json:"type"`
	TenantID uint64    `json:"tenant_id"`
	UserID   string    `json:"user_id,omitempty"`
	UserIDs  []string  `json:"user_ids,omitempty"`
	Role     string    `json:"role,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Title    string    `json:"title,omitempty"`
	Body     string    `json:"body,omitempty"`
	Link     string    `json:"link,omitempty"`
	SourceID string    `json:"source_id,omitempty"`
	At       time.Time `json:"at"`
}

// EventPublisher appends tenant events to TenantEventStream. A nil publisher
// is valid and publishes nothing.
type EventPublisher struct {
	rdb *redis.Client
	now func() time.Time
}

// NewEventPublisher returns nil when federation or Redis is unavailable.
func NewEventPublisher(cfg *config.Config, rdb *redis.Client) *EventPublisher {
	if cfg == nil || cfg.Federation == nil || !cfg.Federation.Enable || rdb == nil {
		return nil
	}
	return &EventPublisher{rdb: rdb, now: time.Now}
}

// Publish is best effort: the business change already committed, and the
// bot list is also refreshed whenever a client reloads it.
func (p *EventPublisher) Publish(ctx context.Context, evt TenantEvent) {
	if p == nil {
		return
	}
	if evt.At.IsZero() {
		evt.At = p.now().UTC()
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return
	}
	err = p.rdb.XAdd(context.WithoutCancel(ctx), &redis.XAddArgs{
		Stream: TenantEventStream,
		MaxLen: tenantEventStreamLen,
		Approx: true,
		Values: map[string]any{"type": evt.Type, tenantEventPayloadField: string(payload)},
	}).Err()
	if err != nil {
		logger.Warnf(ctx, "Publish tenant event %s for tenant %d failed: %v", evt.Type, evt.TenantID, err)
	}
}

// activeMemberIDs lists the user IDs of tenantID's active members.
func activeMemberIDs(ctx context.Context, repo interfaces.TenantMemberRepository, tenantID uint64) []string {
	members, err := repo.ListByTenant(ctx, tenantID)
	if err != nil {
		logger.Warnf(ctx, "List members of tenant %d for event failed: %v", tenantID, err)
		return nil
	}
	ids := make([]string, 0, len(members))
	for _, m := range members {
		if m != nil && m.Status == types.TenantMemberStatusActive {
			ids = append(ids, m.UserID)
		}
	}
	return ids
}

type memberServiceWithEvents struct {
	interfaces.TenantMemberService
	events *EventPublisher
}

// DecorateTenantMemberService publishes membership changes made through any
// caller of the member service (direct adds, invitations, role edits).
func DecorateTenantMemberService(
	inner interfaces.TenantMemberService, events *EventPublisher,
) interfaces.TenantMemberService {
	if events == nil {
		return inner
	}
	return &memberServiceWithEvents{TenantMemberService: inner, events: events}
}

func (s *memberServiceWithEvents) AddMember(
	ctx context.Context, userID string, tenantID uint64, role types.TenantRole, invitedBy *string,
) (*types.TenantMember, error) {
	member, err := s.TenantMemberService.AddMember(ctx, userID, tenantID, role, invitedBy)
	if err == nil {
		s.events.Publish(ctx, TenantEvent{Type: EventMemberAdded, TenantID: tenantID, UserID: userID, Role: string(role)})
	}
	return member, err
}

func (s *memberServiceWithEvents) UpdateRole(
	ctx context.Context, userID string, tenantID uint64, role types.TenantRole,
) error {
	err := s.TenantMemberService.UpdateRole(ctx, userID, tenantID, role)
	if err == nil {
		s.events.Publish(ctx, TenantEvent{
			Type: EventMemberRoleChanged, TenantID: tenantID, UserID: userID, Role: string(role),
		})
	}
	return err
}

func (s *memberServiceWithEvents) RemoveMember(ctx context.Context, userID string, tenantID uint64) error {
	err := s.TenantMemberService.RemoveMember(ctx, userID, tenantID)
	if err == nil {
		s.events.Publish(ctx, TenantEvent{Type: EventMemberRemoved, TenantID: tenantID, UserID: userID})
	}
	return err
}

type tenantServiceWithEvents struct {
	interfaces.TenantService
	members  interfaces.TenantMemberRepository
	profiles *BotProfileRepository
	events   *EventPublisher
}

// DecorateTenantService releases a deleted space's bot profile and notifies
// its former members, whichever route deleted the tenant.
func DecorateTenantService(
	inner interfaces.TenantService,
	members interfaces.TenantMemberRepository,
	profiles *BotProfileRepository,
	events *EventPublisher,
) interfaces.TenantService {
	if events == nil || profiles == nil {
		return inner
	}
	return &tenantServiceWithEvents{TenantService: inner, members: members, profiles: profiles, events: events}
}

func (s *tenantServiceWithEvents) DeleteTenant(ctx context.Context, id uint64) error {
	userIDs := activeMemberIDs(ctx, s.members, id)
	if err := s.TenantService.DeleteTenant(ctx, id); err != nil {
		return err
	}
	if err := s.profiles.Delete(ctx, id); err != nil {
		logger.Warnf(ctx, "Delete bot profile of tenant %d failed: %v", id, err)
	}
	s.events.Publish(ctx, TenantEvent{Type: EventTenantDeleted, TenantID: id, UserIDs: userIDs})
	return nil
}
