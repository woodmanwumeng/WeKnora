package federationtest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/federation"
)

const KeyID = "test-kid"

const (
	DefaultIssuer   = "https://im.test/bot-platform"
	DefaultAudience = "weknora-federation"
)

type Signer struct {
	Key      *rsa.PrivateKey
	Issuer   string
	Audience string
	Now      func() time.Time
}

func NewSigner(t testing.TB) *Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return &Signer{Key: key, Issuer: DefaultIssuer, Audience: DefaultAudience, Now: time.Now}
}

func BaseClaims(issuer, audience string, now time.Time) jwt.MapClaims {
	return jwt.MapClaims{
		"iss":     issuer,
		"aud":     audience,
		"sub":     "boxim:42",
		"purpose": "exchange",
		"iat":     now.Unix(),
		"exp":     now.Add(300 * time.Second).Unix(),
		"jti":     uuid.NewString(),
		"roles":   []string{},
	}
}

func (s *Signer) Sign(t testing.TB, mutate func(claims jwt.MapClaims, header map[string]any)) string {
	t.Helper()
	return s.sign(t, jwt.SigningMethodRS256, s.Key, mutate)
}

func (s *Signer) SignRaw(t testing.TB, method jwt.SigningMethod, key any, mutate func(claims jwt.MapClaims, header map[string]any)) string {
	t.Helper()
	return s.sign(t, method, key, mutate)
}

func (s *Signer) sign(t testing.TB, method jwt.SigningMethod, key any, mutate func(claims jwt.MapClaims, header map[string]any)) string {
	t.Helper()
	token := jwt.NewWithClaims(method, jwt.MapClaims{})
	token.Header["kid"] = KeyID
	claims := BaseClaims(s.Issuer, s.Audience, s.Now())
	if mutate != nil {
		mutate(claims, token.Header)
	}
	token.Claims = claims
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return raw
}

func (s *Signer) KeySource() federation.KeySource {
	return staticKeySource{kid: KeyID, key: &s.Key.PublicKey}
}

type staticKeySource struct {
	kid string
	key *rsa.PublicKey
}

func (source staticKeySource) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if kid != source.kid {
		return nil, fmt.Errorf("%w: %q", federation.ErrUnknownKID, kid)
	}
	return source.key, nil
}
