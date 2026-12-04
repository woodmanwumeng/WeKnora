package federation

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const ProviderBoxIM = "boxim"

const postgresUniqueViolation = "23505"

type ExternalIdentity struct {
	Provider    string    `gorm:"column:provider;primaryKey;size:32"`
	Subject     string    `gorm:"column:subject;primaryKey;size:128"`
	UserID      string    `gorm:"column:user_id;size:36;not null;index:idx_user_external_identities_user"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	LastLoginAt time.Time `gorm:"column:last_login_at;not null"`
}

func (ExternalIdentity) TableName() string {
	return "user_external_identities"
}

type IdentityRepository interface {
	Find(ctx context.Context, provider, subject string) (*ExternalIdentity, error)
	Create(ctx context.Context, identity *ExternalIdentity) error
	TouchLogin(ctx context.Context, provider, subject string, at time.Time) error
	SetAdminFlags(ctx context.Context, userID string, admin bool) error
}

type identityRepository struct {
	db *gorm.DB
}

func NewIdentityRepository(db *gorm.DB) IdentityRepository {
	return &identityRepository{db: db}
}

func (repo *identityRepository) Find(ctx context.Context, provider, subject string) (*ExternalIdentity, error) {
	var identity ExternalIdentity
	err := repo.db.WithContext(ctx).
		Where("provider = ? AND subject = ?", provider, subject).
		First(&identity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &identity, nil
}

func (repo *identityRepository) Create(ctx context.Context, identity *ExternalIdentity) error {
	now := time.Now()
	if identity.CreatedAt.IsZero() {
		identity.CreatedAt = now
	}
	if identity.LastLoginAt.IsZero() {
		identity.LastLoginAt = now
	}
	err := repo.db.WithContext(ctx).Create(identity).Error
	if isUniqueViolation(err) {
		return ErrIdentityExists
	}
	return err
}

func (repo *identityRepository) TouchLogin(ctx context.Context, provider, subject string, at time.Time) error {
	return repo.db.WithContext(ctx).
		Model(&ExternalIdentity{}).
		Where("provider = ? AND subject = ?", provider, subject).
		UpdateColumn("last_login_at", at).Error
}

func (repo *identityRepository) SetAdminFlags(ctx context.Context, userID string, admin bool) error {
	result := repo.db.WithContext(ctx).
		Table("users").
		Where("id = ? AND EXISTS (SELECT 1 FROM user_external_identities WHERE user_id = ? AND provider = ?)",
			userID, userID, ProviderBoxIM).
		UpdateColumns(map[string]any{
			"is_system_admin":        admin,
			"can_access_all_tenants": admin,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFederatedUser
	}
	return nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == postgresUniqueViolation
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
