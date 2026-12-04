//go:build integration

package federation_test

import (
	"context"
	"path/filepath"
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
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/federation/federationtest"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type realFixture struct {
	t       *testing.T
	db      *gorm.DB
	signer  *federationtest.Signer
	users   interfaces.UserService
	members interfaces.TenantMemberService
	svc     *federation.Service
}

func newRealFixture(t *testing.T) *realFixture {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "federation-real.db") + "?_busy_timeout=10000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&types.User{}, &types.AuthToken{}, &types.Tenant{}, &types.TenantMember{}, &federation.ExternalIdentity{},
	))

	userRepo := apprepo.NewUserRepository(db)
	tokenRepo := apprepo.NewAuthTokenRepository(db)
	tenants := service.NewTenantService(apprepo.NewTenantRepository(db), nil, nil)
	members := service.NewTenantMemberService(apprepo.NewTenantMemberRepository(db), nil, userRepo, tokenRepo)
	cfg := &config.Config{Federation: &config.FederationConfig{
		Enable:      true,
		Issuer:      federationtest.DefaultIssuer,
		Audience:    federationtest.DefaultAudience,
		EmailDomain: emailDomain,
		ClockSkew:   30 * time.Second,
	}}
	users := service.NewUserService(cfg, userRepo, tokenRepo, tenants, members, nil)

	signer := federationtest.NewSigner(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	verifier := federation.NewVerifier(cfg.Federation, signer.KeySource(), federation.NewRedisReplayGuard(rdb), time.Now)
	svc := federation.NewServiceWithVerifier(cfg, verifier, federation.NewIdentityRepository(db), users, tenants, time.Now)
	return &realFixture{t: t, db: db, signer: signer, users: users, members: members, svc: svc}
}

func (f *realFixture) assertion(uid, purpose, username string, roles ...string) string {
	return f.signer.Sign(f.t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["sub"] = "boxim:" + uid
		claims["purpose"] = purpose
		claims["preferred_username"] = username
		claims["name"] = username
		if roles == nil {
			roles = []string{}
		}
		claims["roles"] = roles
	})
}

func (f *realFixture) count(model any) int64 {
	f.t.Helper()
	var total int64
	require.NoError(f.t, f.db.Model(model).Count(&total).Error)
	return total
}

func (f *realFixture) userByID(id string) types.User {
	f.t.Helper()
	var user types.User
	require.NoError(f.t, f.db.First(&user, "id = ?", id).Error)
	return user
}

func TestExchangeProvisionsTenantlessUserIntegration(t *testing.T) {
	f := newRealFixture(t)
	resp, err := f.svc.Exchange(context.Background(), f.assertion("42", "exchange", "alice"))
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
	require.Zero(t, f.count(&types.TenantMember{}))
	var identity federation.ExternalIdentity
	require.NoError(t, f.db.First(&identity, "provider = ? AND subject = ?", "boxim", "42").Error)
	require.Equal(t, resp.User.ID, identity.UserID)
	stored := f.userByID(resp.User.ID)
	require.NotNil(t, stored.Preferences.OidcOnlyLogin)
	require.True(t, *stored.Preferences.OidcOnlyLogin)
	require.Zero(t, stored.TenantID)

	_, tenantID, err := f.users.ValidateToken(context.Background(), resp.Token)
	require.NoError(t, err)
	require.Zero(t, tenantID)
}

func TestExchangeSyncsAdminFlagsBothWaysIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	resp, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice", "platform_admin"))
	require.NoError(t, err)
	require.True(t, resp.User.IsSystemAdmin)
	require.True(t, resp.User.CanAccessAllTenants)
	stored := f.userByID(resp.User.ID)
	require.True(t, stored.IsSystemAdmin)
	require.True(t, stored.CanAccessAllTenants)

	resp, err = f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.False(t, resp.User.IsSystemAdmin)
	require.False(t, resp.User.CanAccessAllTenants)
	stored = f.userByID(resp.User.ID)
	require.False(t, stored.IsSystemAdmin)
	require.False(t, stored.CanAccessAllTenants)
}

func TestExchangeBootstrapAdminEmailFollowsRolesIntegration(t *testing.T) {
	t.Setenv(service.BootstrapSystemAdminEmailEnv, "boxim-42@boxim.local")
	f := newRealFixture(t)
	resp, err := f.svc.Exchange(context.Background(), f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.False(t, resp.User.IsSystemAdmin)
	require.False(t, f.userByID(resp.User.ID).IsSystemAdmin)
}

func TestExchangeConcurrentFirstLoginIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	const workers = 2
	responses := make([]*types.LoginResponse, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := range workers {
		raw := f.assertion("42", "exchange", "alice")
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

func TestExchangeTokenScopedToMembershipIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	first, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.NoError(t, f.db.Create(&types.Tenant{ID: 7, Name: "Team Seven", Status: "active"}).Error)
	_, err = f.members.AddMember(ctx, first.User.ID, 7, types.TenantRoleContributor, nil)
	require.NoError(t, err)

	resp, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.NotNil(t, resp.ActiveTenant)
	require.EqualValues(t, 7, resp.ActiveTenant.ID)
	require.Len(t, resp.Memberships, 1)
	require.EqualValues(t, 7, resp.Memberships[0].TenantID)
	require.Equal(t, "Team Seven", resp.Memberships[0].TenantName)
	_, tenantID, err := f.users.ValidateToken(ctx, resp.Token)
	require.NoError(t, err)
	require.EqualValues(t, 7, tenantID)
}

func TestExchangeRejectsDisabledUserIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	resp, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.User{}).Where("id = ?", resp.User.ID).UpdateColumn("is_active", false).Error)
	tokensBefore := f.count(&types.AuthToken{})

	_, err = f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.ErrorIs(t, err, federation.ErrUserDisabled)
	require.Equal(t, tokensBefore, f.count(&types.AuthToken{}))
}

func TestExchangeRejectsPlaceholderEmailRegisteredLocallyIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	squatter, err := f.users.Register(ctx, &types.RegisterRequest{
		Username: "squatter", Email: "boxim-42@boxim.local", Password: "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	require.NoError(t, err)

	resp, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice", "platform_admin"))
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

func TestExchangeExcludesSuspendedMembershipIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	first, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.NoError(t, f.db.Create(&types.Tenant{ID: 7, Name: "Team Seven", Status: "active"}).Error)
	require.NoError(t, f.db.Create(&types.Tenant{ID: 8, Name: "Team Eight", Status: "active"}).Error)
	_, err = f.members.AddMember(ctx, first.User.ID, 7, types.TenantRoleContributor, nil)
	require.NoError(t, err)
	_, err = f.members.AddMember(ctx, first.User.ID, 8, types.TenantRoleViewer, nil)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&types.TenantMember{}).
		Where("user_id = ? AND tenant_id = ?", first.User.ID, 8).
		UpdateColumn("status", types.TenantMemberStatusSuspended).Error)

	resp, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.Len(t, resp.Memberships, 1)
	require.EqualValues(t, 7, resp.Memberships[0].TenantID)
}

func TestExchangeAdoptsOrphanPlaceholderUserIntegration(t *testing.T) {
	f := newRealFixture(t)
	ctx := context.Background()
	orphan, err := f.users.Register(ctx, &types.RegisterRequest{
		Username: "orphan", Email: "boxim-42@boxim.local", Password: "password123",
		TenantProvisioning: types.TenantProvisioningTenantless,
	})
	require.NoError(t, err)
	enabled := true
	orphan.Preferences.OidcOnlyLogin = &enabled
	require.NoError(t, f.users.UpdateUser(ctx, orphan))

	resp, err := f.svc.Exchange(ctx, f.assertion("42", "exchange", "alice"))
	require.NoError(t, err)
	require.Equal(t, orphan.ID, resp.User.ID)
	require.EqualValues(t, 1, f.count(&types.User{}))
	require.EqualValues(t, 1, f.count(&federation.ExternalIdentity{}))
}

func TestProvisionReturnsUserIDWithoutTokensIntegration(t *testing.T) {
	f := newRealFixture(t)
	result, err := f.svc.Provision(context.Background(), f.assertion("42", "provision", "alice"))
	require.NoError(t, err)
	require.True(t, result.Created)
	require.Equal(t, "boxim-42@boxim.local", result.Email)
	require.Equal(t, result.UserID, f.userByID(result.UserID).ID)
	require.Zero(t, f.count(&types.AuthToken{}))
	require.Zero(t, f.count(&types.Tenant{}))
}
