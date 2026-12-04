package federation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newIdentityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&types.User{}, &ExternalIdentity{}))
	return db
}

func seedUser(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	require.NoError(t, db.Create(&types.User{
		ID:       id,
		Username: "name-" + id,
		Email:    id + "@example.com",
		IsActive: true,
	}).Error)
}

func TestIdentityRepoCreateAndFind(t *testing.T) {
	db := newIdentityTestDB(t)
	seedUser(t, db, "user-1")
	repo := NewIdentityRepository(db)
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, &ExternalIdentity{Provider: ProviderBoxIM, Subject: "42", UserID: "user-1"}))

	found, err := repo.Find(ctx, ProviderBoxIM, "42")
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, "user-1", found.UserID)
	require.False(t, found.CreatedAt.IsZero())
	require.False(t, found.LastLoginAt.IsZero())
}

func TestIdentityRepoFindMissingReturnsNil(t *testing.T) {
	repo := NewIdentityRepository(newIdentityTestDB(t))
	found, err := repo.Find(context.Background(), ProviderBoxIM, "404")
	require.NoError(t, err)
	require.Nil(t, found)
}

func TestIdentityRepoCreateDuplicate(t *testing.T) {
	db := newIdentityTestDB(t)
	seedUser(t, db, "user-1")
	seedUser(t, db, "user-2")
	repo := NewIdentityRepository(db)
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, &ExternalIdentity{Provider: ProviderBoxIM, Subject: "42", UserID: "user-1"}))

	err := repo.Create(ctx, &ExternalIdentity{Provider: ProviderBoxIM, Subject: "42", UserID: "user-2"})
	require.True(t, errors.Is(err, ErrIdentityExists), "got %v", err)

	found, err := repo.Find(ctx, ProviderBoxIM, "42")
	require.NoError(t, err)
	require.Equal(t, "user-1", found.UserID)
}

func TestIdentityRepoTouchLogin(t *testing.T) {
	db := newIdentityTestDB(t)
	seedUser(t, db, "user-1")
	repo := NewIdentityRepository(db)
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, &ExternalIdentity{Provider: ProviderBoxIM, Subject: "42", UserID: "user-1"}))

	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, repo.TouchLogin(ctx, ProviderBoxIM, "42", at))

	found, err := repo.Find(ctx, ProviderBoxIM, "42")
	require.NoError(t, err)
	require.True(t, found.LastLoginAt.Equal(at), "got %v", found.LastLoginAt)
}

func loadUser(t *testing.T, db *gorm.DB, id string) types.User {
	t.Helper()
	var user types.User
	require.NoError(t, db.First(&user, "id = ?", id).Error)
	return user
}

func TestSetAdminFlagsUpdatesBothColumns(t *testing.T) {
	db := newIdentityTestDB(t)
	seedUser(t, db, "user-1")
	repo := NewIdentityRepository(db)
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, &ExternalIdentity{Provider: ProviderBoxIM, Subject: "42", UserID: "user-1"}))
	before := loadUser(t, db, "user-1")

	require.NoError(t, repo.SetAdminFlags(ctx, "user-1", true))
	after := loadUser(t, db, "user-1")
	require.True(t, after.IsSystemAdmin)
	require.True(t, after.CanAccessAllTenants)
	require.Equal(t, before.Username, after.Username)
	require.Equal(t, before.Email, after.Email)
	require.Equal(t, before.IsActive, after.IsActive)

	require.NoError(t, repo.SetAdminFlags(ctx, "user-1", false))
	after = loadUser(t, db, "user-1")
	require.False(t, after.IsSystemAdmin)
	require.False(t, after.CanAccessAllTenants)
	require.Equal(t, before.Username, after.Username)
}

func TestSetAdminFlagsRejectsLocalUser(t *testing.T) {
	db := newIdentityTestDB(t)
	seedUser(t, db, "local-1")
	seedUser(t, db, "other-1")
	repo := NewIdentityRepository(db)
	ctx := context.Background()
	require.NoError(t, repo.Create(ctx, &ExternalIdentity{Provider: "other", Subject: "7", UserID: "other-1"}))

	for _, userID := range []string{"local-1", "other-1", "missing"} {
		err := repo.SetAdminFlags(ctx, userID, true)
		require.True(t, errors.Is(err, ErrNotFederatedUser), "%s: got %v", userID, err)
	}
	for _, userID := range []string{"local-1", "other-1"} {
		user := loadUser(t, db, userID)
		require.False(t, user.IsSystemAdmin)
		require.False(t, user.CanAccessAllTenants)
	}
}
