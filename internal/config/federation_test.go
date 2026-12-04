package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var federationEnvNames = []string{
	"FEDERATION_ENABLE",
	"FEDERATION_ISSUER",
	"FEDERATION_AUDIENCE",
	"FEDERATION_JWKS_URL",
	"FEDERATION_EMAIL_DOMAIN",
	"FEDERATION_CLOCK_SKEW",
	"FEDERATION_JWKS_CACHE_TTL",
}

func clearFederationEnv(t *testing.T) {
	t.Helper()
	for _, name := range federationEnvNames {
		t.Setenv(name, "")
	}
}

func TestFederationEnvOverrides(t *testing.T) {
	clearFederationEnv(t)
	t.Setenv("FEDERATION_ENABLE", "true")
	t.Setenv("FEDERATION_ISSUER", "https://im.example.com/bot-platform")
	t.Setenv("FEDERATION_AUDIENCE", "weknora-federation")
	t.Setenv("FEDERATION_JWKS_URL", "http://bot-platform:8090/bot/api/.well-known/jwks.json")
	t.Setenv("FEDERATION_EMAIL_DOMAIN", "boxim.local")
	cfg := &Config{}
	applyFederationEnvOverrides(cfg)
	require.True(t, cfg.Federation.Enable)
	require.Equal(t, "https://im.example.com/bot-platform", cfg.Federation.Issuer)
	require.Equal(t, "weknora-federation", cfg.Federation.Audience)
	require.Equal(t, "http://bot-platform:8090/bot/api/.well-known/jwks.json", cfg.Federation.JWKSURL)
	require.Equal(t, "boxim.local", cfg.Federation.EmailDomain)
	require.Equal(t, 30*time.Second, cfg.Federation.ClockSkew)
	require.Equal(t, 10*time.Minute, cfg.Federation.JWKSCacheTTL)
}

func TestFederationEnvOverridesDefaultsWhenUnset(t *testing.T) {
	clearFederationEnv(t)
	cfg := &Config{}
	applyFederationEnvOverrides(cfg)
	require.NotNil(t, cfg.Federation)
	require.False(t, cfg.Federation.Enable)
	require.Equal(t, 30*time.Second, cfg.Federation.ClockSkew)
	require.Equal(t, 10*time.Minute, cfg.Federation.JWKSCacheTTL)
}

func TestFederationEnvOverridesTakePrecedenceOverYAML(t *testing.T) {
	clearFederationEnv(t)
	t.Setenv("FEDERATION_ISSUER", "https://env.example.com")
	t.Setenv("FEDERATION_CLOCK_SKEW", "45s")
	t.Setenv("FEDERATION_JWKS_CACHE_TTL", "2m")
	cfg := &Config{Federation: &FederationConfig{
		Enable:       true,
		Issuer:       "https://yaml.example.com",
		Audience:     "yaml-audience",
		ClockSkew:    5 * time.Second,
		JWKSCacheTTL: time.Hour,
	}}
	applyFederationEnvOverrides(cfg)
	require.True(t, cfg.Federation.Enable)
	require.Equal(t, "https://env.example.com", cfg.Federation.Issuer)
	require.Equal(t, "yaml-audience", cfg.Federation.Audience)
	require.Equal(t, 45*time.Second, cfg.Federation.ClockSkew)
	require.Equal(t, 2*time.Minute, cfg.Federation.JWKSCacheTTL)
}

func TestFederationEnvOverridesKeepYAMLDurationsWhenEnvUnset(t *testing.T) {
	clearFederationEnv(t)
	cfg := &Config{Federation: &FederationConfig{ClockSkew: 5 * time.Second, JWKSCacheTTL: time.Hour}}
	applyFederationEnvOverrides(cfg)
	require.Equal(t, 5*time.Second, cfg.Federation.ClockSkew)
	require.Equal(t, time.Hour, cfg.Federation.JWKSCacheTTL)
}

func TestFederationClockSkewFallsBackToDefault(t *testing.T) {
	for _, value := range []string{"", "not-a-duration", "-5s"} {
		t.Run(value, func(t *testing.T) {
			clearFederationEnv(t)
			t.Setenv("FEDERATION_CLOCK_SKEW", value)
			t.Setenv("FEDERATION_JWKS_CACHE_TTL", value)
			cfg := &Config{}
			applyFederationEnvOverrides(cfg)
			require.Equal(t, 30*time.Second, cfg.Federation.ClockSkew)
			require.Equal(t, 10*time.Minute, cfg.Federation.JWKSCacheTTL)
		})
	}
}

func TestFederationEnableIsCaseInsensitive(t *testing.T) {
	clearFederationEnv(t)
	t.Setenv("FEDERATION_ENABLE", "TRUE")
	cfg := &Config{}
	applyFederationEnvOverrides(cfg)
	require.True(t, cfg.Federation.Enable)

	t.Setenv("FEDERATION_ENABLE", "false")
	applyFederationEnvOverrides(cfg)
	require.False(t, cfg.Federation.Enable)
}

func TestValidateFederationRequiresFieldsAndRBAC(t *testing.T) {
	off := false
	cfg := &Config{Federation: &FederationConfig{Enable: true}, Tenant: &TenantConfig{EnableRBAC: &off}}
	errs := validateFederation(cfg)
	require.ElementsMatch(t, []string{
		"federation.issuer is required when federation is enabled",
		"federation.audience is required when federation is enabled",
		"federation.jwks_url must be an http(s) URL",
		"federation.email_domain is required when federation is enabled",
		"federation requires tenant RBAC (WEKNORA_TENANT_ENABLE_RBAC=true)",
	}, errs)
}

func TestValidateFederationRejectsNonHTTPJWKSURL(t *testing.T) {
	for _, value := range []string{"ftp://bot-platform/jwks.json", "bot-platform:8090/jwks.json", "http://", "/jwks.json"} {
		t.Run(value, func(t *testing.T) {
			cfg := validFederationConfig()
			cfg.Federation.JWKSURL = value
			require.Equal(t, []string{"federation.jwks_url must be an http(s) URL"}, validateFederation(cfg))
		})
	}
}

func TestValidateFederationAcceptsValidConfig(t *testing.T) {
	require.Empty(t, validateFederation(validFederationConfig()))

	cfg := validFederationConfig()
	cfg.Tenant = nil
	require.Empty(t, validateFederation(cfg))
}

func TestValidateFederationDisabledIsNoop(t *testing.T) {
	require.Empty(t, validateFederation(&Config{Federation: &FederationConfig{}}))
	require.Empty(t, validateFederation(&Config{}))
}

func TestValidateConfigIncludesFederationErrors(t *testing.T) {
	err := ValidateConfig(&Config{Federation: &FederationConfig{Enable: true}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "federation.issuer is required when federation is enabled")
}

func validFederationConfig() *Config {
	on := true
	return &Config{
		Federation: &FederationConfig{
			Enable:      true,
			Issuer:      "https://im.example.com/bot-platform",
			Audience:    "weknora-federation",
			JWKSURL:     "http://bot-platform:8090/bot/api/.well-known/jwks.json",
			EmailDomain: "boxim.local",
		},
		Tenant: &TenantConfig{EnableRBAC: &on},
	}
}
