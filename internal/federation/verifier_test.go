package federation_test

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/federation"
	"github.com/Tencent/WeKnora/internal/federation/federationtest"
)

const (
	testIssuer   = "https://im.test/bot-platform"
	testAudience = "weknora-federation"
)

var fixedNow = time.Unix(1_800_000_000, 0)

type verifierFixture struct {
	signer   *federationtest.Signer
	verifier *federation.Verifier
}

func newFixture(t *testing.T) *verifierFixture {
	t.Helper()
	signer := federationtest.NewSigner(t)
	signer.Issuer = testIssuer
	signer.Audience = testAudience
	signer.Now = func() time.Time { return fixedNow }
	mr := miniredis.RunT(t)
	replay := federation.NewRedisReplayGuard(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	cfg := &config.FederationConfig{
		Enable:    true,
		Issuer:    testIssuer,
		Audience:  testAudience,
		ClockSkew: 30 * time.Second,
	}
	verifier := federation.NewVerifier(cfg, signer.KeySource(), replay, func() time.Time { return fixedNow })
	return &verifierFixture{signer: signer, verifier: verifier}
}

func TestVerifyAcceptsValidExchange(t *testing.T) {
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, nil)
	claims, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.NoError(t, err)
	require.Equal(t, "boxim:42", claims.Subject)
	require.Equal(t, "42", claims.BoxIMUID())
	require.Equal(t, federation.PurposeExchange, claims.Purpose)
	require.NotEmpty(t, claims.JTI)
	require.False(t, claims.IsPlatformAdmin())
	require.Equal(t, fixedNow.Unix(), claims.IssuedAt.Unix())
	require.Equal(t, fixedNow.Add(300*time.Second).Unix(), claims.ExpiresAt.Unix())
}

func TestVerifyReadsProfileClaims(t *testing.T) {
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["preferred_username"] = "alice"
		claims["name"] = "Alice"
		claims["avatar"] = "https://im.test/a.png"
	})
	claims, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.NoError(t, err)
	require.Equal(t, "alice", claims.PreferredUsername)
	require.Equal(t, "Alice", claims.Name)
	require.Equal(t, "https://im.test/a.png", claims.Avatar)
}

func TestVerifyPlatformAdminRole(t *testing.T) {
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["roles"] = []string{"platform_admin"}
	})
	claims, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.NoError(t, err)
	require.True(t, claims.IsPlatformAdmin())
}

func TestVerifyAcceptsAudienceArray(t *testing.T) {
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["aud"] = []string{"other", testAudience}
	})
	_, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.NoError(t, err)
}

func TestVerifyRejects(t *testing.T) {
	now := fixedNow.Unix()
	cases := map[string]func(fixture *verifierFixture, t *testing.T) string{
		"alg HS256": func(fixture *verifierFixture, t *testing.T) string {
			der, err := x509.MarshalPKIXPublicKey(&fixture.signer.Key.PublicKey)
			require.NoError(t, err)
			pub := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
			return fixture.signer.SignRaw(t, jwt.SigningMethodHS256, pub, nil)
		},
		"alg none": func(fixture *verifierFixture, t *testing.T) string {
			return fixture.signer.SignRaw(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, nil)
		},
		"missing kid": mutateCase(func(_ jwt.MapClaims, header map[string]any) { delete(header, "kid") }),
		"unknown kid": mutateCase(func(_ jwt.MapClaims, header map[string]any) { header["kid"] = "other-kid" }),
		"wrong iss":   mutateCase(func(claims jwt.MapClaims, _ map[string]any) { claims["iss"] = "https://evil" }),
		"wrong aud":   mutateCase(func(claims jwt.MapClaims, _ map[string]any) { claims["aud"] = "other" }),
		"purpose mismatch": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["purpose"] = "sso"
		}),
		"unknown purpose": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["purpose"] = "admin"
		}),
		"expired": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["iat"] = now - 400
			claims["exp"] = now - 31
		}),
		"missing exp": mutateCase(func(claims jwt.MapClaims, _ map[string]any) { delete(claims, "exp") }),
		"missing iat": mutateCase(func(claims jwt.MapClaims, _ map[string]any) { delete(claims, "iat") }),
		"lifetime too long": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["exp"] = now + 301
		}),
		"iat in future": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["iat"] = now + 31
			claims["exp"] = now + 90
		}),
		"missing jti": mutateCase(func(claims jwt.MapClaims, _ map[string]any) { delete(claims, "jti") }),
		"empty jti":   mutateCase(func(claims jwt.MapClaims, _ map[string]any) { claims["jti"] = "" }),
		"sub not boxim": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["sub"] = "oidc:42"
		}),
		"sub non numeric": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["sub"] = "boxim:4a"
		}),
		"sub too long": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["sub"] = "boxim:12345678901234567890"
		}),
		"sub empty uid": mutateCase(func(claims jwt.MapClaims, _ map[string]any) {
			claims["sub"] = "boxim:"
		}),
		"tampered signature": func(fixture *verifierFixture, t *testing.T) string {
			raw := fixture.signer.Sign(t, nil)
			parts := strings.Split(raw, ".")
			require.Len(t, parts, 3)
			payload := []byte(parts[1])
			if payload[5] == 'A' {
				payload[5] = 'B'
			} else {
				payload[5] = 'A'
			}
			parts[1] = string(payload)
			return strings.Join(parts, ".")
		},
		"garbage": func(*verifierFixture, *testing.T) string { return "not-a-jwt" },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := newFixture(t)
			_, err := fixture.verifier.Verify(context.Background(), build(fixture, t), federation.PurposeExchange)
			require.ErrorIs(t, err, federation.ErrInvalidAssertion)
		})
	}
}

func mutateCase(mutate func(claims jwt.MapClaims, header map[string]any)) func(*verifierFixture, *testing.T) string {
	return func(fixture *verifierFixture, t *testing.T) string {
		return fixture.signer.Sign(t, mutate)
	}
}

func TestVerifyRejectedTokenDoesNotConsumeJTI(t *testing.T) {
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["jti"] = "fixed-jti"
		claims["purpose"] = "sso"
		claims["exp"] = fixedNow.Unix() + 60
	})
	_, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.ErrorIs(t, err, federation.ErrInvalidAssertion)
	claims, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeSSO)
	require.NoError(t, err)
	require.Equal(t, "fixed-jti", claims.JTI)
}

func TestVerifySSOLifetimeIs60s(t *testing.T) {
	now := fixedNow.Unix()
	fixture := newFixture(t)
	tooLong := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["purpose"] = "sso"
		claims["exp"] = now + 61
	})
	_, err := fixture.verifier.Verify(context.Background(), tooLong, federation.PurposeSSO)
	require.ErrorIs(t, err, federation.ErrInvalidAssertion)

	allowed := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["purpose"] = "sso"
		claims["exp"] = now + 60
	})
	claims, err := fixture.verifier.Verify(context.Background(), allowed, federation.PurposeSSO)
	require.NoError(t, err)
	require.Equal(t, federation.PurposeSSO, claims.Purpose)
}

func TestVerifyProvisionLifetimeIs300s(t *testing.T) {
	now := fixedNow.Unix()
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["purpose"] = "provision"
		claims["exp"] = now + 300
	})
	_, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeProvision)
	require.NoError(t, err)
}

func TestVerifyClockSkewTolerated(t *testing.T) {
	now := fixedNow.Unix()
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, func(claims jwt.MapClaims, _ map[string]any) {
		claims["iat"] = now - 300
		claims["exp"] = now - 29
	})
	_, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.NoError(t, err)
}

func TestVerifyRejectsReplay(t *testing.T) {
	fixture := newFixture(t)
	raw := fixture.signer.Sign(t, nil)
	_, err := fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.NoError(t, err)
	_, err = fixture.verifier.Verify(context.Background(), raw, federation.PurposeExchange)
	require.ErrorIs(t, err, federation.ErrReplay)
	require.ErrorIs(t, err, federation.ErrInvalidAssertion)
}
