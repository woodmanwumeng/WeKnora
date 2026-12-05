package federation_test

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/federation/federationtest"
	"github.com/Tencent/WeKnora/internal/types"
)

const emailDomain = "boxim.local"

type serviceFixture struct {
	t      *testing.T
	db     *gorm.DB
	signer *federationtest.Signer
	users  *repoBackedUserService
	svc    *federation.Service
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "federation.db") + "?_busy_timeout=10000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&types.User{}, &types.AuthToken{}, &types.Tenant{}, &types.TenantMember{}, &federation.ExternalIdentity{},
	))

	userRepo := apprepo.NewUserRepository(db)
	memberRepo := apprepo.NewTenantMemberRepository(db)
	tenantRepo := apprepo.NewTenantRepository(db)
	tenants := &repoBackedTenantService{tenants: tenantRepo}
	cfg := &config.Config{Federation: &config.FederationConfig{
		Enable:      true,
		Issuer:      federationtest.DefaultIssuer,
		Audience:    federationtest.DefaultAudience,
		EmailDomain: emailDomain,
		ClockSkew:   30 * time.Second,
	}}
	users := &repoBackedUserService{
		users: userRepo, tokens: apprepo.NewAuthTokenRepository(db), members: memberRepo, tenants: tenantRepo,
	}

	signer := federationtest.NewSigner(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	verifier := federation.NewVerifier(cfg.Federation, signer.KeySource(), federation.NewRedisReplayGuard(rdb), time.Now)
	svc := federation.NewServiceWithVerifier(cfg, verifier, federation.NewIdentityRepository(db), users, tenants, time.Now)
	return &serviceFixture{t: t, db: db, signer: signer, users: users, svc: svc}
}

func (f *serviceFixture) assertion(mutate func(claims jwt.MapClaims)) string {
	return f.signer.Sign(f.t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["preferred_username"] = "alice"
		claims["name"] = "Alice"
		if mutate != nil {
			mutate(claims)
		}
	})
}

func (f *serviceFixture) assertionFor(uid, purpose, username string, roles ...string) string {
	return f.assertion(func(claims jwt.MapClaims) {
		claims["sub"] = "boxim:" + uid
		claims["purpose"] = purpose
		if purpose == "sso" {
			claims["exp"] = time.Now().Add(60 * time.Second).Unix()
		}
		claims["preferred_username"] = username
		if roles == nil {
			roles = []string{}
		}
		claims["roles"] = roles
	})
}

func (f *serviceFixture) count(model any) int64 {
	f.t.Helper()
	var total int64
	require.NoError(f.t, f.db.Model(model).Count(&total).Error)
	return total
}

func (f *serviceFixture) userByID(id string) types.User {
	f.t.Helper()
	var user types.User
	require.NoError(f.t, f.db.First(&user, "id = ?", id).Error)
	return user
}

func TestExchangeProvisionsTenantlessUser(t *testing.T) {
	f := newServiceFixture(t)
	resp, err := f.svc.Exchange(context.Background(), f.assertion(nil))
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.NotEmpty(t, resp.Token)
	require.NotEmpty(t, resp.RefreshToken)
	require.Equal(t, "boxim-42@boxim.local", resp.User.Email)
	require.Equal(t, "alice", resp.User.Username)
	require.Nil(t, resp.ActiveTenant)
	require.NotNil(t, resp.Memberships)
	require.Empty(t, resp.Memberships)
	require.NotNil(t, resp.User.Preferences.OidcOnlyLogin)
	require.True(t, *resp.User.Preferences.OidcOnlyLogin)

	require.Zero(t, f.count(&types.Tenant{}))
	var identity federation.ExternalIdentity
	require.NoError(t, f.db.First(&identity, "provider = ? AND subject = ?", "boxim", "42").Error)
	require.Equal(t, resp.User.ID, identity.UserID)

	stored := f.userByID(resp.User.ID)
	require.NotNil(t, stored.Preferences.OidcOnlyLogin)
	require.True(t, *stored.Preferences.OidcOnlyLogin)
	require.Zero(t, stored.TenantID)
}

func TestExchangeReusesExistingIdentity(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	first, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	second, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.Equal(t, first.User.ID, second.User.ID)
	require.EqualValues(t, 1, f.count(&types.User{}))
	require.EqualValues(t, 1, f.count(&federation.ExternalIdentity{}))
}

func TestExchangeRejectsReplayedAssertion(t *testing.T) {
	f := newServiceFixture(t)
	raw := f.assertion(nil)
	_, err := f.svc.Exchange(context.Background(), raw)
	require.NoError(t, err)
	_, err = f.svc.Exchange(context.Background(), raw)
	require.ErrorIs(t, err, federation.ErrInvalidAssertion)
}

func TestExchangeUsernameCollisionAddsSuffix(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	_, err := f.users.Register(ctx, &types.RegisterRequest{
		Username: "alice", Email: "alice@local.test", Password: "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	require.NoError(t, err)

	resp, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.Equal(t, "alice-2", resp.User.Username)
	require.Equal(t, "boxim-42@boxim.local", resp.User.Email)
}

func TestExchangeSanitizesUsername(t *testing.T) {
	validUsername := regexp.MustCompile(`^[a-z0-9_.-]{2,50}$`)
	cases := []struct {
		name     string
		uid      string
		username string
		want     string
	}{
		{name: "non ascii only", uid: "51", username: "张 三!", want: "boxim-51"},
		{name: "mixed", uid: "52", username: "Bob  Smith!!", want: "bob-smith"},
		{name: "empty", uid: "53", username: "", want: "boxim-53"},
		{name: "too short", uid: "54", username: "a", want: "boxim-54"},
		{name: "too long", uid: "55", username: strings.Repeat("x", 80), want: strings.Repeat("x", 50)},
	}
	f := newServiceFixture(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := f.svc.Exchange(context.Background(), f.assertionFor(tc.uid, "exchange", tc.username))
			require.NoError(t, err)
			require.Regexp(t, validUsername, resp.User.Username)
			require.Equal(t, tc.want, resp.User.Username)
			require.Equal(t, "boxim-"+tc.uid+"@boxim.local", resp.User.Email)
		})
	}
}

func TestExchangeSyncsAdminFlagsBothWays(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	resp, err := f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice", "platform_admin"))
	require.NoError(t, err)
	require.True(t, resp.User.IsSystemAdmin)
	require.True(t, resp.User.CanAccessAllTenants)
	stored := f.userByID(resp.User.ID)
	require.True(t, stored.IsSystemAdmin)
	require.True(t, stored.CanAccessAllTenants)

	resp, err = f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice"))
	require.NoError(t, err)
	require.False(t, resp.User.IsSystemAdmin)
	require.False(t, resp.User.CanAccessAllTenants)
	stored = f.userByID(resp.User.ID)
	require.False(t, stored.IsSystemAdmin)
	require.False(t, stored.CanAccessAllTenants)
}

func TestExchangeDoesNotTouchLocalAdmins(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	local, err := f.users.Register(ctx, &types.RegisterRequest{
		Username: "root", Email: "root@local.test", Password: "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", local.ID).
		UpdateColumns(map[string]any{"is_system_admin": true, "can_access_all_tenants": true}).Error)

	_, err = f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice"))
	require.NoError(t, err)
	_, err = f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice", "platform_admin"))
	require.NoError(t, err)
	_, err = f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice"))
	require.NoError(t, err)

	stored := f.userByID(local.ID)
	require.True(t, stored.IsSystemAdmin)
	require.True(t, stored.CanAccessAllTenants)
}

func TestExchangeRejectsDisabledUser(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	resp, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", resp.User.ID).UpdateColumn("is_active", false).Error)
	tokensBefore := f.count(&types.AuthToken{})

	_, err = f.svc.Exchange(ctx, f.assertion(nil))
	require.ErrorIs(t, err, federation.ErrUserDisabled)
	require.Equal(t, tokensBefore, f.count(&types.AuthToken{}))
}

func TestExchangeConcurrentFirstLogin(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	const workers = 2
	responses := make([]*types.LoginResponse, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := range workers {
		raw := f.assertion(nil)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			responses[index], errs[index] = f.svc.Exchange(ctx, raw)
		}()
	}
	close(start)
	wg.Wait()

	for index := range workers {
		require.NoError(t, errs[index])
		require.NotEmpty(t, responses[index].Token)
	}
	require.Equal(t, responses[0].User.ID, responses[1].User.ID)
	require.EqualValues(t, 1, f.count(&types.User{}))
	require.EqualValues(t, 1, f.count(&federation.ExternalIdentity{}))
}

func TestExchangeAdoptsOrphanPlaceholderUser(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	orphan, err := f.users.Register(ctx, &types.RegisterRequest{
		Username: "orphan", Email: "boxim-42@boxim.local", Password: "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	require.NoError(t, err)
	enabled := true
	orphan.Preferences.OidcOnlyLogin = &enabled
	require.NoError(t, f.users.UpdateUser(ctx, orphan))

	resp, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.Equal(t, orphan.ID, resp.User.ID)
	require.EqualValues(t, 1, f.count(&types.User{}))
	require.EqualValues(t, 1, f.count(&federation.ExternalIdentity{}))
}

func TestExchangeRejectsPlaceholderEmailRegisteredLocally(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	squatter, err := f.users.Register(ctx, &types.RegisterRequest{
		Username: "squatter", Email: "boxim-42@boxim.local", Password: "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	require.NoError(t, err)

	resp, err := f.svc.Exchange(ctx, f.assertion(func(claims jwt.MapClaims) {
		claims["roles"] = []string{"platform_admin"}
	}))
	require.ErrorIs(t, err, federation.ErrPlaceholderConflict)
	require.Nil(t, resp)
	require.Zero(t, f.count(&federation.ExternalIdentity{}))
	require.Zero(t, f.count(&types.AuthToken{}))
	stored := f.userByID(squatter.ID)
	require.Nil(t, stored.Preferences.OidcOnlyLogin)
	require.False(t, stored.IsSystemAdmin)
	require.False(t, stored.CanAccessAllTenants)
	require.Equal(t, squatter.PasswordHash, stored.PasswordHash)
}

func TestExchangeTokenScopedToMembership(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	first, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.NoError(t, f.db.Create(&types.Tenant{ID: 7, Name: "Team Seven", Status: "active"}).Error)
	require.NoError(t, apprepo.NewTenantMemberRepository(f.db).Create(ctx, &types.TenantMember{
		UserID: first.User.ID, TenantID: 7, Role: types.TenantRoleContributor,
	}))

	resp, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.NotNil(t, resp.ActiveTenant)
	require.EqualValues(t, 7, resp.ActiveTenant.ID)
	require.Len(t, resp.Memberships, 1)
	require.EqualValues(t, 7, resp.Memberships[0].TenantID)
	_, tenantID, err := f.users.ValidateToken(ctx, resp.Token)
	require.NoError(t, err)
	require.EqualValues(t, 7, tenantID)
}

func TestProvisionReturnsUserIDWithoutTokens(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	result, err := f.svc.Provision(ctx, f.assertionFor("42", "provision", "alice"))
	require.NoError(t, err)
	require.True(t, result.Created)
	require.Equal(t, "boxim-42@boxim.local", result.Email)
	require.NotEmpty(t, result.UserID)
	require.Equal(t, result.UserID, f.userByID(result.UserID).ID)
	require.Zero(t, f.count(&types.AuthToken{}))

	again, err := f.svc.Provision(ctx, f.assertionFor("42", "provision", "alice"))
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Equal(t, result.UserID, again.UserID)
}

func TestProvisionSyncsAdminFlags(t *testing.T) {
	f := newServiceFixture(t)
	result, err := f.svc.Provision(context.Background(), f.assertionFor("42", "provision", "alice", "platform_admin"))
	require.NoError(t, err)
	stored := f.userByID(result.UserID)
	require.True(t, stored.IsSystemAdmin)
	require.True(t, stored.CanAccessAllTenants)
}

func TestSSOReturnsOIDCCallbackResponse(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	resp, err := f.svc.SSO(ctx, f.assertionFor("42", "sso", "alice"))
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.True(t, resp.IsNewUser)
	require.NotEmpty(t, resp.Token)
	require.NotEmpty(t, resp.RefreshToken)
	require.NotNil(t, resp.Memberships)
	require.Nil(t, resp.Tenant)

	again, err := f.svc.SSO(ctx, f.assertionFor("42", "sso", "alice"))
	require.NoError(t, err)
	require.False(t, again.IsNewUser)
	require.Equal(t, resp.User.ID, again.User.ID)
}

func TestSSORequiresSSOPurpose(t *testing.T) {
	f := newServiceFixture(t)
	_, err := f.svc.SSO(context.Background(), f.assertion(nil))
	require.ErrorIs(t, err, federation.ErrInvalidAssertion)
	require.Zero(t, f.count(&types.User{}))
}

func TestExchangeRequiresExchangePurpose(t *testing.T) {
	f := newServiceFixture(t)
	_, err := f.svc.Exchange(context.Background(), f.assertionFor("42", "sso", "alice"))
	require.ErrorIs(t, err, federation.ErrInvalidAssertion)
	require.Zero(t, f.count(&types.User{}))
}

func TestNewServiceRequiresRedis(t *testing.T) {
	cfg := &config.Config{Federation: &config.FederationConfig{Enable: true, JWKSURL: "http://localhost/jwks"}}
	svc, err := federation.NewService(cfg, nil, nil, nil, nil)
	require.ErrorIs(t, err, federation.ErrRedisRequired)
	require.Nil(t, svc)
}

func TestNewServiceDisabledReturnsNil(t *testing.T) {
	cfg := &config.Config{Federation: &config.FederationConfig{Enable: false}}
	svc, err := federation.NewService(cfg, nil, nil, nil, nil)
	require.NoError(t, err)
	require.Nil(t, svc)
}

func TestProvisionInactiveDisablesUserAndRevokesSessions(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	resp, err := f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice"))
	require.NoError(t, err)

	result, err := f.svc.Provision(ctx, f.assertion(func(claims jwt.MapClaims) {
		claims["sub"] = "boxim:42"
		claims["purpose"] = "provision"
		claims["active"] = false
	}))
	require.NoError(t, err)
	require.False(t, result.Active)
	require.False(t, f.userByID(resp.User.ID).IsActive)
	var live int64
	require.NoError(t, f.db.Model(&types.AuthToken{}).Where("user_id = ? AND is_revoked = ?", resp.User.ID, false).
		Count(&live).Error)
	require.Zero(t, live)

	_, err = f.svc.Exchange(ctx, f.assertionFor("42", "exchange", "alice"))
	require.ErrorIs(t, err, federation.ErrUserDisabled)
}

func TestExchangeWithActiveClaimRestoresDisabledUser(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()
	resp, err := f.svc.Exchange(ctx, f.assertion(nil))
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", resp.User.ID).UpdateColumn("is_active", false).Error)

	again, err := f.svc.Exchange(ctx, f.assertion(func(claims jwt.MapClaims) { claims["active"] = true }))
	require.NoError(t, err)
	require.Equal(t, resp.User.ID, again.User.ID)
	require.True(t, f.userByID(resp.User.ID).IsActive)
}
