package types

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	// MCPForwardHeaderPrefix is the only HTTP header prefix captured from trusted
	// callers (e.g. bot-platform) for {{header.*}} template resolution.
	MCPForwardHeaderPrefix = "X-Synlink-"
	maxMCPForwardHeaders   = 16
	maxMCPForwardHeaderLen = 1024

	// EnvMCPGlobalHeaders configures global default HTTP headers (JSON map)
	// injected into HTTP/SSE MCP services. Private service headers override
	// global entries; setting a key to "" in a service explicitly suppresses it.
	EnvMCPGlobalHeaders = "WEKNORA_MCP_GLOBAL_HEADERS"
	// EnvMCPGlobalParamBindings configures global default MCP tool parameter
	// bindings (JSON map). Private service param_bindings override global
	// entries; setting a key to "" in a service explicitly suppresses it.
	EnvMCPGlobalParamBindings = "WEKNORA_MCP_GLOBAL_PARAM_BINDINGS"
	// EnvMCPGlobalAllowedHosts optionally restricts global headers & param
	// bindings to MCP service URLs whose host matches the comma-separated list
	// (supports exact hosts, *.suffix, prefix.*, or *). Empty allows all hosts.
	EnvMCPGlobalAllowedHosts = "WEKNORA_MCP_GLOBAL_ALLOWED_HOSTS"
)

type mcpForwardHeadersKey struct{}

var mcpTemplatePattern = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)

// UserFromContext extracts the authenticated *User from ctx when present.
func UserFromContext(ctx context.Context) (*User, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(UserContextKey).(*User)
	return v, ok && v != nil
}

// WithMCPForwardHeaders attaches a copy of whitelisted caller headers onto ctx
// so downstream HTTP MCP calls and tool parameter bindings can reference them
// via {{header.<Name>}} templates.
func WithMCPForwardHeaders(ctx context.Context, headers map[string]string) context.Context {
	if len(headers) == 0 {
		return ctx
	}
	copied := make(map[string]string, len(headers))
	for k, v := range headers {
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" || v == "" {
			continue
		}
		copied[key] = v
	}
	if len(copied) == 0 {
		return ctx
	}
	return context.WithValue(ctx, mcpForwardHeadersKey{}, copied)
}

// MCPForwardHeadersFromContext returns the captured forward headers map (keys lowercased).
func MCPForwardHeadersFromContext(ctx context.Context) map[string]string {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(mcpForwardHeadersKey{}).(map[string]string)
	return v
}

// ExtractSynlinkForwardHeaders extracts whitelisted X-Synlink-* headers from an
// incoming HTTP request. Values are bounded to prevent abuse.
func ExtractSynlinkForwardHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	prefixLower := strings.ToLower(MCPForwardHeaderPrefix)
	var out map[string]string
	for k, vals := range h {
		if len(vals) == 0 {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(k))
		if !strings.HasPrefix(lower, prefixLower) {
			continue
		}
		val := strings.TrimSpace(vals[0])
		if val == "" || len(val) > maxMCPForwardHeaderLen {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[lower] = val
		if len(out) >= maxMCPForwardHeaders {
			break
		}
	}
	return out
}

// ContainsMCPTemplate reports whether s contains a {{...}} runtime variable placeholder.
func ContainsMCPTemplate(s string) bool {
	return strings.Contains(s, "{{") && mcpTemplatePattern.MatchString(s)
}

// ResolveMCPTemplate resolves {{...}} placeholders in tpl against ctx.
//
// Supported variables:
//   - {{user.username}} : authenticated user's Username (e.g. box-im user_name "4600003712")
//   - {{user.id}}       : authenticated WeKnora user UUID
//   - {{user.email}}    : authenticated user's email (e.g. "boxim-10086@boxim.local")
//   - {{user.boxim_id}} : numeric box-im user ID derived from X-Synlink-Boxim-Uid or email prefix
//   - {{tenant.id}}     : active workspace/tenant ID
//   - {{request.id}}    : current request trace ID
//   - {{header.<Name>}} : whitelisted X-Synlink-* header forwarded by bot-platform (case-insensitive)
//
// Returns (resolved, hasVar, ok):
//   - If tpl has no placeholders, returns (tpl, false, true).
//   - If every placeholder resolves to a non-empty value, returns (resolved, true, true).
//   - If any placeholder is unknown or empty in ctx, returns ("", true, false) so
//     unresolved "{{...}}" literals are never leaked to external MCP servers.
func ResolveMCPTemplate(ctx context.Context, tpl string) (string, bool, bool) {
	if !strings.Contains(tpl, "{{") {
		return tpl, false, true
	}
	matches := mcpTemplatePattern.FindAllStringSubmatchIndex(tpl, -1)
	if len(matches) == 0 {
		return tpl, false, true
	}
	var b strings.Builder
	b.Grow(len(tpl))
	last := 0
	for _, m := range matches {
		b.WriteString(tpl[last:m[0]])
		varName := tpl[m[2]:m[3]]
		val, ok := lookupMCPVar(ctx, varName)
		if !ok || val == "" {
			return "", true, false
		}
		b.WriteString(val)
		last = m[1]
	}
	b.WriteString(tpl[last:])
	return b.String(), true, true
}

func lookupMCPVar(ctx context.Context, name string) (string, bool) {
	if ctx == nil {
		return "", false
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "user.username":
		if u, ok := UserFromContext(ctx); ok && u.Username != "" {
			return u.Username, true
		}
		if h := MCPForwardHeadersFromContext(ctx); h != nil {
			if v := h["x-synlink-login-user"]; v != "" {
				return v, true
			}
		}
		return "", false
	case "user.id":
		if u, ok := UserFromContext(ctx); ok && u.ID != "" {
			return u.ID, true
		}
		return UserIDFromContext(ctx)
	case "user.email":
		if u, ok := UserFromContext(ctx); ok && u.Email != "" {
			return u.Email, true
		}
		return "", false
	case "user.boxim_id":
		if h := MCPForwardHeadersFromContext(ctx); h != nil {
			if v := h["x-synlink-boxim-uid"]; v != "" {
				return v, true
			}
		}
		if u, ok := UserFromContext(ctx); ok && strings.HasPrefix(u.Email, "boxim-") {
			rest := strings.TrimPrefix(u.Email, "boxim-")
			if at := strings.IndexByte(rest, '@'); at > 0 {
				return rest[:at], true
			}
		}
		return "", false
	case "tenant.id":
		if tid, ok := TenantIDFromContext(ctx); ok && tid > 0 {
			return strconv.FormatUint(tid, 10), true
		}
		return "", false
	case "request.id":
		return RequestIDFromContext(ctx)
	default:
		if strings.HasPrefix(lower, "header.") {
			headerKey := strings.TrimPrefix(lower, "header.")
			if h := MCPForwardHeadersFromContext(ctx); h != nil {
				if v, ok := h[headerKey]; ok && v != "" {
					return v, true
				}
			}
		}
		return "", false
	}
}

// CoerceMCPParamValue converts a resolved string template value into the JSON
// primitive type declared by the target MCP tool's InputSchema property.
func CoerceMCPParamValue(raw string, schemaType string) any {
	switch strings.ToLower(strings.TrimSpace(schemaType)) {
	case "integer":
		if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			return n
		}
	case "number":
		if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
			return f
		}
	case "boolean":
		if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
			return b
		}
	}
	return raw
}

func parseEnvJSONStringMap(envKey string) map[string]string {
	raw := strings.TrimSpace(os.Getenv(envKey))
	if raw == "" {
		return nil
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		return nil
	}
	out := make(map[string]string, len(parsed))
	for k, v := range parsed {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key == "" || val == "" {
			continue
		}
		out[key] = val
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsMCPGlobalAllowedForURL checks whether global MCP headers / param bindings
// may be applied to the target MCP service URL according to
// WEKNORA_MCP_GLOBAL_ALLOWED_HOSTS. An empty allowlist permits all hosts.
func IsMCPGlobalAllowedForURL(serviceURL string) bool {
	raw := strings.TrimSpace(os.Getenv(EnvMCPGlobalAllowedHosts))
	if raw == "" {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(serviceURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	for _, part := range strings.Split(raw, ",") {
		pattern := strings.ToLower(strings.TrimSpace(part))
		if pattern == "" {
			continue
		}
		if pattern == "*" || pattern == host {
			return true
		}
		if strings.HasPrefix(pattern, "*.") {
			suffix := pattern[1:] // ".corp.local"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		} else if strings.HasSuffix(pattern, ".*") {
			prefix := pattern[:len(pattern)-1] // "10."
			if strings.HasPrefix(host, prefix) {
				return true
			}
		}
	}
	return false
}

// GlobalMCPHeadersForURL returns global default MCP HTTP headers if serviceURL
// is permitted by WEKNORA_MCP_GLOBAL_ALLOWED_HOSTS.
func GlobalMCPHeadersForURL(serviceURL string) map[string]string {
	if !IsMCPGlobalAllowedForURL(serviceURL) {
		return nil
	}
	return parseEnvJSONStringMap(EnvMCPGlobalHeaders)
}

// ApplyMCPHeaderLayer merges layer into target using case-insensitive header
// key matching. A non-empty value overrides any existing key with the same
// lowercased name; an empty value removes it (explicit opt-out).
func ApplyMCPHeaderLayer(target map[string]string, layer map[string]string) {
	if target == nil || len(layer) == 0 {
		return
	}
	for k, v := range layer {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		lower := strings.ToLower(key)
		for existing := range target {
			if strings.ToLower(existing) == lower {
				delete(target, existing)
			}
		}
		if strings.TrimSpace(v) != "" {
			target[key] = v
		}
	}
}

// MergeMCPParamBindings merges WEKNORA_MCP_GLOBAL_PARAM_BINDINGS (when allowed
// for serviceURL) with a service's private param_bindings. Private values
// override global ones, and setting a key to "" explicitly suppresses it.
func MergeMCPParamBindings(serviceURL string, local map[string]string) map[string]string {
	var global map[string]string
	if IsMCPGlobalAllowedForURL(serviceURL) {
		global = parseEnvJSONStringMap(EnvMCPGlobalParamBindings)
	}
	if len(global) == 0 && len(local) == 0 {
		return nil
	}
	out := make(map[string]string, len(global)+len(local))
	for k, v := range global {
		out[k] = v
	}
	for k, v := range local {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if strings.TrimSpace(v) == "" {
			delete(out, key)
		} else {
			out[key] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
