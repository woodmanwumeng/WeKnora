package federation

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Tencent/WeKnora/internal/config"
)

type Purpose string

const (
	PurposeExchange  Purpose = "exchange"
	PurposeSSO       Purpose = "sso"
	PurposeProvision Purpose = "provision"
)

const (
	subjectPrefix     = "boxim:"
	rolePlatformAdmin = "platform_admin"
	signingAlgorithm  = "RS256"
	minReplayTTL      = time.Second
)

var subjectPattern = regexp.MustCompile(`^boxim:[0-9]{1,19}$`)

var maxLifetimes = map[Purpose]time.Duration{
	PurposeExchange:  300 * time.Second,
	PurposeProvision: 300 * time.Second,
	PurposeSSO:       60 * time.Second,
}

type Claims struct {
	Subject           string
	JTI               string
	Purpose           Purpose
	Roles             []string
	PreferredUsername string
	Name              string
	Avatar            string
	// Active mirrors whether the box-im account may sign in. Nil leaves the
	// WeKnora account status unchanged.
	Active    *bool
	IssuedAt  time.Time
	ExpiresAt time.Time
}

func (claims *Claims) BoxIMUID() string {
	return strings.TrimPrefix(claims.Subject, subjectPrefix)
}

func (claims *Claims) IsPlatformAdmin() bool {
	return slices.Contains(claims.Roles, rolePlatformAdmin)
}

type assertionClaims struct {
	jwt.RegisteredClaims
	Purpose           string   `json:"purpose"`
	Roles             []string `json:"roles"`
	PreferredUsername string   `json:"preferred_username"`
	Name              string   `json:"name"`
	Avatar            string   `json:"avatar"`
	Active            *bool    `json:"active"`
}

type Verifier struct {
	cfg    *config.FederationConfig
	keys   KeySource
	replay ReplayGuard
	now    func() time.Time
}

func NewVerifier(cfg *config.FederationConfig, keys KeySource, replay ReplayGuard, now func() time.Time) *Verifier {
	if now == nil {
		now = time.Now
	}
	return &Verifier{cfg: cfg, keys: keys, replay: replay, now: now}
}

func (verifier *Verifier) Verify(ctx context.Context, raw string, want Purpose) (*Claims, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{signingAlgorithm}),
		jwt.WithIssuer(verifier.cfg.Issuer),
		jwt.WithAudience(verifier.cfg.Audience),
		jwt.WithLeeway(verifier.cfg.ClockSkew),
		jwt.WithTimeFunc(verifier.now),
		jwt.WithIssuedAt(),
		jwt.WithExpirationRequired(),
	)
	parsed := &assertionClaims{}
	if _, err := parser.ParseWithClaims(raw, parsed, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("missing kid header")
		}
		return verifier.keys.Key(ctx, kid)
	}); err != nil {
		return nil, invalid(err)
	}

	claims, err := verifier.checkClaims(parsed, want)
	if err != nil {
		return nil, invalid(err)
	}

	ttl := max(claims.ExpiresAt.Sub(verifier.now())+verifier.cfg.ClockSkew, minReplayTTL)
	if err := verifier.replay.Claim(ctx, claims.JTI, ttl); err != nil {
		if errors.Is(err, ErrReplay) {
			return nil, fmt.Errorf("%w: %w", ErrInvalidAssertion, err)
		}
		return nil, invalid(err)
	}
	return claims, nil
}

func (verifier *Verifier) checkClaims(parsed *assertionClaims, want Purpose) (*Claims, error) {
	purpose := Purpose(parsed.Purpose)
	if purpose != want {
		return nil, fmt.Errorf("purpose %q does not match expected %q", parsed.Purpose, want)
	}
	maxLifetime, ok := maxLifetimes[purpose]
	if !ok {
		return nil, fmt.Errorf("unknown purpose %q", parsed.Purpose)
	}
	if parsed.IssuedAt == nil {
		return nil, errors.New("missing iat")
	}
	if parsed.ExpiresAt == nil {
		return nil, errors.New("missing exp")
	}
	issuedAt, expiresAt := parsed.IssuedAt.Time, parsed.ExpiresAt.Time
	if expiresAt.Sub(issuedAt) > maxLifetime {
		return nil, fmt.Errorf("lifetime exceeds %s for purpose %q", maxLifetime, purpose)
	}
	if !subjectPattern.MatchString(parsed.Subject) {
		return nil, errors.New("invalid sub")
	}
	if parsed.ID == "" {
		return nil, errors.New("missing jti")
	}
	return &Claims{
		Subject:           parsed.Subject,
		JTI:               parsed.ID,
		Purpose:           purpose,
		Roles:             parsed.Roles,
		PreferredUsername: parsed.PreferredUsername,
		Name:              parsed.Name,
		Avatar:            parsed.Avatar,
		Active:            parsed.Active,
		IssuedAt:          issuedAt,
		ExpiresAt:         expiresAt,
	}, nil
}

func invalid(cause error) error {
	return fmt.Errorf("%w: %w", ErrInvalidAssertion, cause)
}
