package federation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	maxProvisionAttempts   = 3
	provisionRetryInterval = 50 * time.Millisecond
	maxUsernameLength      = 50
	minUsernameLength      = 2
	maxUsernameSuffix      = 20
	maxAvatarLength        = 500
	generatedPasswordBytes = 16
	jwksFetchTimeout       = 5 * time.Second
)

type ProvisionResult struct {
	UserID  string `json:"user_id"`
	Email   string `json:"email"`
	Created bool   `json:"created"`
	Active  bool   `json:"active"`
}

type Service struct {
	cfg        *config.FederationConfig
	verifier   *Verifier
	identities IdentityRepository
	users      interfaces.UserService
	tenants    interfaces.TenantService
	now        func() time.Time
}

func NewService(
	cfg *config.Config,
	rdb *redis.Client,
	db *gorm.DB,
	users interfaces.UserService,
	tenants interfaces.TenantService,
) (*Service, error) {
	if cfg == nil || cfg.Federation == nil || !cfg.Federation.Enable {
		return nil, nil
	}
	if rdb == nil {
		return nil, ErrRedisRequired
	}
	keys := NewJWKSCache(
		cfg.Federation.JWKSURL,
		cfg.Federation.JWKSCacheTTL,
		&http.Client{Timeout: jwksFetchTimeout},
		time.Now,
	)
	verifier := NewVerifier(cfg.Federation, keys, NewRedisReplayGuard(rdb), time.Now)
	return newService(cfg, verifier, NewIdentityRepository(db), users, tenants, time.Now), nil
}

func newService(
	cfg *config.Config,
	verifier *Verifier,
	identities IdentityRepository,
	users interfaces.UserService,
	tenants interfaces.TenantService,
	now func() time.Time,
) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		cfg:        cfg.Federation,
		verifier:   verifier,
		identities: identities,
		users:      users,
		tenants:    tenants,
		now:        now,
	}
}

func (s *Service) Exchange(ctx context.Context, assertion string) (*types.LoginResponse, error) {
	user, _, err := s.authenticate(ctx, assertion, PurposeExchange)
	if err != nil {
		return nil, err
	}
	token, refresh, tenant, memberships, err := s.issue(ctx, user)
	if err != nil {
		return nil, err
	}
	return &types.LoginResponse{
		Success:      true,
		User:         user,
		ActiveTenant: tenant,
		Memberships:  memberships,
		Token:        token,
		RefreshToken: refresh,
	}, nil
}

func (s *Service) SSO(ctx context.Context, ticket string) (*types.OIDCCallbackResponse, error) {
	user, created, err := s.authenticate(ctx, ticket, PurposeSSO)
	if err != nil {
		return nil, err
	}
	token, refresh, tenant, memberships, err := s.issue(ctx, user)
	if err != nil {
		return nil, err
	}
	return &types.OIDCCallbackResponse{
		Success:      true,
		User:         user,
		Tenant:       tenant,
		Memberships:  memberships,
		Token:        token,
		RefreshToken: refresh,
		IsNewUser:    created,
	}, nil
}

func (s *Service) Provision(ctx context.Context, assertion string) (*ProvisionResult, error) {
	claims, err := s.verifier.Verify(ctx, assertion, PurposeProvision)
	if err != nil {
		return nil, err
	}
	user, created, err := s.ensureUser(ctx, claims)
	if err != nil {
		return nil, err
	}
	if err := s.syncActive(ctx, user, claims); err != nil {
		return nil, err
	}
	if err := s.syncAdminFlags(ctx, user, claims); err != nil {
		return nil, err
	}
	return &ProvisionResult{UserID: user.ID, Email: user.Email, Created: created, Active: user.IsActive}, nil
}

func (s *Service) authenticate(ctx context.Context, raw string, purpose Purpose) (*types.User, bool, error) {
	claims, err := s.verifier.Verify(ctx, raw, purpose)
	if err != nil {
		return nil, false, err
	}
	user, created, err := s.ensureUser(ctx, claims)
	if err != nil {
		return nil, false, err
	}
	if err := s.syncActive(ctx, user, claims); err != nil {
		return nil, false, err
	}
	if !user.IsActive {
		return nil, false, ErrUserDisabled
	}
	if err := s.syncAdminFlags(ctx, user, claims); err != nil {
		return nil, false, err
	}
	if err := s.identities.TouchLogin(ctx, ProviderBoxIM, claims.BoxIMUID(), s.now()); err != nil {
		return nil, false, err
	}
	return user, created, nil
}

func (s *Service) ensureUser(ctx context.Context, claims *Claims) (*types.User, bool, error) {
	var lastErr error
	for attempt := range maxProvisionAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, false, ctx.Err()
			case <-time.After(provisionRetryInterval):
			}
		}
		user, created, retry, err := s.ensureUserOnce(ctx, claims)
		if err == nil {
			return user, created, nil
		}
		if !retry {
			return nil, false, err
		}
		lastErr = err
	}
	return nil, false, fmt.Errorf("federation: provision user %s: %w", claims.Subject, lastErr)
}

func (s *Service) ensureUserOnce(ctx context.Context, claims *Claims) (user *types.User, created, retry bool, err error) {
	uid := claims.BoxIMUID()
	identity, err := s.identities.Find(ctx, ProviderBoxIM, uid)
	if err != nil {
		return nil, false, false, err
	}
	if identity != nil {
		user, err = s.users.GetUserByID(ctx, identity.UserID)
		return user, false, false, err
	}

	email := s.placeholderEmail(uid)
	user, err = s.users.GetUserByEmail(ctx, email)
	if err != nil && !errors.Is(err, apprepo.ErrUserNotFound) {
		return nil, false, false, err
	}
	if user != nil {
		if !isOIDCOnly(user) {
			logger.Warnf(ctx, "federation: placeholder email is held by non-federated user %s", user.ID)
			return nil, false, true, fmt.Errorf("%w: user %s", ErrPlaceholderConflict, user.ID)
		}
	} else {
		user, err = s.register(ctx, claims, email)
		if err != nil {
			return nil, false, true, err
		}
	}

	err = s.identities.Create(ctx, &ExternalIdentity{Provider: ProviderBoxIM, Subject: uid, UserID: user.ID})
	if errors.Is(err, ErrIdentityExists) {
		return nil, false, true, err
	}
	if err != nil {
		return nil, false, false, err
	}
	return user, true, false, nil
}

func (s *Service) register(ctx context.Context, claims *Claims, email string) (*types.User, error) {
	username, err := s.pickUsername(ctx, claims)
	if err != nil {
		return nil, err
	}
	password, err := randomPassword()
	if err != nil {
		return nil, err
	}
	user, err := s.users.Register(ctx, &types.RegisterRequest{
		Username:           username,
		Email:              email,
		Password:           password,
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	if err != nil {
		return nil, err
	}
	if claims.Avatar != "" && len(claims.Avatar) <= maxAvatarLength {
		user.Avatar = claims.Avatar
	}
	if err := s.markOIDCOnly(ctx, user); err != nil {
		if deleteErr := s.users.DeleteUser(ctx, user.ID); deleteErr != nil {
			logger.Warnf(ctx, "federation: cannot roll back half-provisioned user %s: %v", user.ID, deleteErr)
		}
		return nil, err
	}
	return user, nil
}

func isOIDCOnly(user *types.User) bool {
	return user.Preferences.OidcOnlyLogin != nil && *user.Preferences.OidcOnlyLogin
}

func (s *Service) markOIDCOnly(ctx context.Context, user *types.User) error {
	if isOIDCOnly(user) {
		return nil
	}
	enabled := true
	user.Preferences.OidcOnlyLogin = &enabled
	return s.users.UpdateUser(ctx, user)
}

func (s *Service) pickUsername(ctx context.Context, claims *Claims) (string, error) {
	fallback := "boxim-" + claims.BoxIMUID()
	base := sanitizeUsername(claims.PreferredUsername)
	if len(base) < minUsernameLength {
		base = fallback
	}
	for suffix := 1; suffix <= maxUsernameSuffix; suffix++ {
		candidate := base
		if suffix > 1 {
			tail := fmt.Sprintf("-%d", suffix)
			candidate = strings.Trim(truncate(base, maxUsernameLength-len(tail)), "-._") + tail
		}
		taken, err := s.usernameTaken(ctx, candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return fallback, nil
}

func (s *Service) usernameTaken(ctx context.Context, username string) (bool, error) {
	existing, err := s.users.GetUserByUsername(ctx, username)
	if err != nil && !errors.Is(err, apprepo.ErrUserNotFound) {
		return false, err
	}
	return existing != nil, nil
}

// syncActive applies the box-im account status carried by the assertion.
// box-im is the source of truth: banning there disables the WeKnora account
// and revokes its sessions, and the next assertion after unbanning restores it.
func (s *Service) syncActive(ctx context.Context, user *types.User, claims *Claims) error {
	if claims.Active == nil || user.IsActive == *claims.Active {
		return nil
	}
	updated, err := s.users.SetUserActive(ctx, user.ID, "", *claims.Active)
	if err != nil {
		return fmt.Errorf("federation: set user %s active=%t: %w", user.ID, *claims.Active, err)
	}
	user.IsActive = updated.IsActive
	return nil
}

func (s *Service) syncAdminFlags(ctx context.Context, user *types.User, claims *Claims) error {
	admin := claims.IsPlatformAdmin()
	if user.IsSystemAdmin == admin && user.CanAccessAllTenants == admin {
		return nil
	}
	if err := s.identities.SetAdminFlags(ctx, user.ID, admin); err != nil {
		return err
	}
	user.IsSystemAdmin = admin
	user.CanAccessAllTenants = admin
	return nil
}

func (s *Service) issue(ctx context.Context, user *types.User) (
	token, refresh string, tenant *types.Tenant, memberships []types.Membership, err error,
) {
	token, refresh, err = s.users.GenerateTokens(ctx, user)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("federation: generate tokens: %w", err)
	}
	_, tenantID, err := s.users.ValidateToken(ctx, token)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("federation: validate issued token: %w", err)
	}
	if tenantID > 0 {
		tenant, err = s.tenants.GetTenantByID(ctx, tenantID)
		if err != nil {
			return "", "", nil, nil, fmt.Errorf("federation: load tenant %d: %w", tenantID, err)
		}
	}
	memberships = s.users.BuildLoginMemberships(ctx, user, tenant)
	if memberships == nil {
		memberships = []types.Membership{}
	}
	return token, refresh, tenant, memberships, nil
}

func (s *Service) placeholderEmail(uid string) string {
	return fmt.Sprintf("boxim-%s@%s", uid, strings.TrimSpace(s.cfg.EmailDomain))
}

func sanitizeUsername(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	var builder strings.Builder
	lastDash := false
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '_' || char == '.' {
			builder.WriteRune(char)
			lastDash = false
			continue
		}
		if !lastDash {
			builder.WriteByte('-')
			lastDash = true
		}
	}
	result := strings.Trim(builder.String(), "-._")
	return strings.Trim(truncate(result, maxUsernameLength), "-._")
}

func truncate(value string, limit int) string {
	if len(value) > limit {
		return value[:limit]
	}
	return value
}

func randomPassword() (string, error) {
	buf := make([]byte, generatedPasswordBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("federation: generate password: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
