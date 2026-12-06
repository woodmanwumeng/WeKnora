package config

import (
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	defaultFederationClockSkew    = 30 * time.Second
	defaultFederationJWKSCacheTTL = 10 * time.Minute
)

type FederationConfig struct {
	Enable       bool          `yaml:"enable"         json:"enable"`
	Issuer       string        `yaml:"issuer"         json:"issuer"`
	Audience     string        `yaml:"audience"       json:"audience"`
	JWKSURL      string        `yaml:"jwks_url"       json:"jwks_url"`
	EmailDomain  string        `yaml:"email_domain"   json:"email_domain"`
	ClockSkew    time.Duration `yaml:"clock_skew"     json:"clock_skew"`
	JWKSCacheTTL time.Duration `yaml:"jwks_cache_ttl" json:"jwks_cache_ttl"`
	// SharedOrgID names the organization every bot space joins as a viewer,
	// so knowledge bases shared into it are available to all spaces. Empty
	// disables the automatic membership.
	SharedOrgID string `yaml:"shared_org_id" json:"shared_org_id"`
}

func applyFederationEnvOverrides(cfg *Config) {
	if cfg.Federation == nil {
		cfg.Federation = &FederationConfig{}
	}
	federation := cfg.Federation

	if value := strings.TrimSpace(os.Getenv("FEDERATION_ENABLE")); value != "" {
		federation.Enable = strings.EqualFold(value, "true")
	}
	if value := strings.TrimSpace(os.Getenv("FEDERATION_ISSUER")); value != "" {
		federation.Issuer = value
	}
	if value := strings.TrimSpace(os.Getenv("FEDERATION_AUDIENCE")); value != "" {
		federation.Audience = value
	}
	if value := strings.TrimSpace(os.Getenv("FEDERATION_JWKS_URL")); value != "" {
		federation.JWKSURL = value
	}
	if value := strings.TrimSpace(os.Getenv("FEDERATION_EMAIL_DOMAIN")); value != "" {
		federation.EmailDomain = value
	}
	if value := strings.TrimSpace(os.Getenv("FEDERATION_SHARED_ORG_ID")); value != "" {
		federation.SharedOrgID = value
	}
	if value, ok := parseFederationDuration("FEDERATION_CLOCK_SKEW"); ok {
		federation.ClockSkew = value
	}
	if value, ok := parseFederationDuration("FEDERATION_JWKS_CACHE_TTL"); ok {
		federation.JWKSCacheTTL = value
	}

	if federation.ClockSkew <= 0 {
		federation.ClockSkew = defaultFederationClockSkew
	}
	if federation.JWKSCacheTTL <= 0 {
		federation.JWKSCacheTTL = defaultFederationJWKSCacheTTL
	}
}

func parseFederationDuration(envName string) (time.Duration, bool) {
	value := strings.TrimSpace(os.Getenv(envName))
	if value == "" {
		return 0, false
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return 0, false
	}
	return parsed, true
}

func validateFederation(cfg *Config) []string {
	if cfg.Federation == nil || !cfg.Federation.Enable {
		return nil
	}

	var errs []string
	if strings.TrimSpace(cfg.Federation.Issuer) == "" {
		errs = append(errs, "federation.issuer is required when federation is enabled")
	}
	if strings.TrimSpace(cfg.Federation.Audience) == "" {
		errs = append(errs, "federation.audience is required when federation is enabled")
	}
	if !isHTTPURL(cfg.Federation.JWKSURL) {
		errs = append(errs, "federation.jwks_url must be an http(s) URL")
	}
	if strings.TrimSpace(cfg.Federation.EmailDomain) == "" {
		errs = append(errs, "federation.email_domain is required when federation is enabled")
	}
	if !cfg.Tenant.IsRBACEnforced() {
		errs = append(errs, "federation requires tenant RBAC (WEKNORA_TENANT_ENABLE_RBAC=true)")
	}
	return errs
}

func isHTTPURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}
