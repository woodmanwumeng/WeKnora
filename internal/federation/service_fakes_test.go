package federation_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const fakeJWTSecret = "federation-test-secret"

var (
	errFakeEmailExists    = errors.New("user with this email already exists")
	errFakeUsernameExists = errors.New("user with this username already exists")
)

type repoBackedUserService struct {
	interfaces.UserService
	users   interfaces.UserRepository
	tokens  interfaces.AuthTokenRepository
	members interfaces.TenantMemberRepository
	tenants interfaces.TenantRepository
}

func (s *repoBackedUserService) Register(ctx context.Context, req *types.RegisterRequest) (*types.User, error) {
	if existing, _ := s.users.GetUserByEmail(ctx, req.Email); existing != nil {
		return nil, errFakeEmailExists
	}
	if existing, _ := s.users.GetUserByUsername(ctx, req.Username); existing != nil {
		return nil, errFakeUsernameExists
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	if req.TenantProvisioning != types.TenantProvisioningTenantless {
		return nil, fmt.Errorf("unexpected tenant provisioning mode %q", req.TenantProvisioning)
	}
	user := &types.User{
		ID:           uuid.NewString(),
		Username:     req.Username,
		Email:        req.Email,
		PasswordHash: string(hash),
		IsActive:     true,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
	if err := s.users.CreateUser(ctx, user); err != nil {
		return nil, errors.New("failed to create user")
	}
	return user, nil
}

func (s *repoBackedUserService) GetUserByID(ctx context.Context, id string) (*types.User, error) {
	return s.users.GetUserByID(ctx, id)
}

func (s *repoBackedUserService) GetUserByEmail(ctx context.Context, email string) (*types.User, error) {
	return s.users.GetUserByEmail(ctx, email)
}

func (s *repoBackedUserService) GetUserByUsername(ctx context.Context, username string) (*types.User, error) {
	return s.users.GetUserByUsername(ctx, username)
}

func (s *repoBackedUserService) SetUserActive(
	ctx context.Context, userID, actorID string, active bool,
) (*types.User, error) {
	return s.users.SetUserActive(ctx, userID, actorID, active)
}

func (s *repoBackedUserService) UpdateUser(ctx context.Context, user *types.User) error {
	user.UpdatedAt = time.Now()
	return s.users.UpdateUser(ctx, user)
}

func (s *repoBackedUserService) GenerateTokens(ctx context.Context, user *types.User) (string, string, error) {
	tenantID := user.TenantID
	if tenantID == 0 {
		members, err := s.members.ListByUser(ctx, user.ID)
		if err != nil {
			return "", "", err
		}
		for _, member := range members {
			if member.Status == types.TenantMemberStatusActive {
				tenantID = member.TenantID
				break
			}
		}
	}
	access, err := s.sign(ctx, jwt.MapClaims{
		"user_id": user.ID, "tenant_id": tenantID, "type": "access", "exp": time.Now().Add(24 * time.Hour).Unix(),
	}, user.ID, "access_token")
	if err != nil {
		return "", "", err
	}
	refresh, err := s.sign(ctx, jwt.MapClaims{
		"user_id": user.ID, "type": "refresh", "exp": time.Now().Add(7 * 24 * time.Hour).Unix(),
	}, user.ID, "refresh_token")
	if err != nil {
		return "", "", err
	}
	return access, refresh, nil
}

func (s *repoBackedUserService) sign(ctx context.Context, claims jwt.MapClaims, userID, tokenType string) (string, error) {
	claims["jti"] = uuid.NewString()
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(fakeJWTSecret))
	if err != nil {
		return "", err
	}
	err = s.tokens.CreateToken(ctx, &types.AuthToken{
		ID: uuid.NewString(), UserID: userID, Token: signed, TokenType: tokenType,
		ExpiresAt: time.Now().Add(24 * time.Hour), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	})
	return signed, err
}

func (s *repoBackedUserService) ValidateToken(ctx context.Context, token string) (*types.User, uint64, error) {
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return []byte(fakeJWTSecret), nil
	}, jwt.WithValidMethods([]string{"HS256"})); err != nil {
		return nil, 0, err
	}
	userID, _ := claims["user_id"].(string)
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	tenantID, _ := claims["tenant_id"].(float64)
	return user, uint64(tenantID), nil
}

func (s *repoBackedUserService) BuildLoginMemberships(
	ctx context.Context, user *types.User, activeTenant *types.Tenant,
) []types.Membership {
	memberships := []types.Membership{}
	rows, err := s.members.ListByUser(ctx, user.ID)
	if err != nil {
		return memberships
	}
	for _, row := range rows {
		if row.Status != types.TenantMemberStatusActive {
			continue
		}
		tenant := activeTenant
		if tenant == nil || tenant.ID != row.TenantID {
			if tenant, err = s.tenants.GetTenantByID(ctx, row.TenantID); err != nil {
				continue
			}
		}
		memberships = append(memberships, types.Membership{TenantID: row.TenantID, TenantName: tenant.Name, Role: row.Role})
	}
	return memberships
}

type repoBackedTenantService struct {
	interfaces.TenantService
	tenants interfaces.TenantRepository
}

func (s *repoBackedTenantService) GetTenantByID(ctx context.Context, id uint64) (*types.Tenant, error) {
	return s.tenants.GetTenantByID(ctx, id)
}
