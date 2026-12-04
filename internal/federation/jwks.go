package federation

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"
)

const (
	minRefetchInterval = 30 * time.Second
	fetchTimeout       = 5 * time.Second
	maxJWKSBodyBytes   = 64 * 1024
)

type KeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

type JWKSCache struct {
	url    string
	ttl    time.Duration
	client *http.Client
	now    func() time.Time

	refreshMu sync.Mutex

	mu          sync.RWMutex
	keys        map[string]*rsa.PublicKey
	fetchedAt   time.Time
	lastAttempt time.Time
}

func NewJWKSCache(url string, ttl time.Duration, client *http.Client, now func() time.Time) *JWKSCache {
	if client == nil {
		client = &http.Client{Timeout: fetchTimeout}
	}
	if now == nil {
		now = time.Now
	}
	return &JWKSCache{url: url, ttl: ttl, client: client, now: now}
}

func (cache *JWKSCache) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	key, needRefresh := cache.lookup(kid)
	if key != nil && !needRefresh {
		return key, nil
	}
	var refreshErr error
	if needRefresh || key == nil {
		refreshErr = cache.refresh(ctx)
	}
	cache.mu.RLock()
	key = cache.keys[kid]
	hasKeys := len(cache.keys) > 0
	cache.mu.RUnlock()
	if key != nil {
		return key, nil
	}
	if refreshErr != nil && !hasKeys {
		return nil, refreshErr
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownKID, kid)
}

func (cache *JWKSCache) lookup(kid string) (*rsa.PublicKey, bool) {
	now := cache.now()
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	key := cache.keys[kid]
	expired := cache.fetchedAt.IsZero() || now.Sub(cache.fetchedAt) >= cache.ttl
	if key != nil && !expired {
		return key, false
	}
	canAttempt := cache.lastAttempt.IsZero() || now.Sub(cache.lastAttempt) >= minRefetchInterval
	return key, canAttempt
}

func (cache *JWKSCache) refresh(ctx context.Context) error {
	cache.refreshMu.Lock()
	defer cache.refreshMu.Unlock()

	now := cache.now()
	cache.mu.Lock()
	if !cache.lastAttempt.IsZero() && now.Sub(cache.lastAttempt) < minRefetchInterval {
		cache.mu.Unlock()
		return nil
	}
	cache.lastAttempt = now
	cache.mu.Unlock()

	keys, err := cache.fetch(ctx)
	if err != nil {
		return err
	}
	cache.mu.Lock()
	cache.keys = keys
	cache.fetchedAt = now
	cache.mu.Unlock()
	return nil
}

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (cache *JWKSCache) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, cache.url, nil)
	if err != nil {
		return nil, fmt.Errorf("federation: build jwks request: %w", err)
	}
	response, err := cache.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("federation: fetch jwks: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("federation: fetch jwks: status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxJWKSBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("federation: read jwks: %w", err)
	}
	if len(body) > maxJWKSBodyBytes {
		return nil, fmt.Errorf("federation: jwks body exceeds %d bytes", maxJWKSBodyBytes)
	}
	var set jwkSet
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("federation: decode jwks: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, entry := range set.Keys {
		if key := entry.publicKey(); key != nil {
			keys[entry.Kid] = key
		}
	}
	return keys, nil
}

func (entry jwk) publicKey() *rsa.PublicKey {
	if entry.Kid == "" || entry.Kty != "RSA" {
		return nil
	}
	if entry.Use != "" && entry.Use != "sig" {
		return nil
	}
	if entry.Alg != "" && entry.Alg != "RS256" {
		return nil
	}
	modulus, err := base64.RawURLEncoding.DecodeString(entry.N)
	if err != nil || len(modulus) == 0 {
		return nil
	}
	exponent, err := base64.RawURLEncoding.DecodeString(entry.E)
	if err != nil || len(exponent) == 0 || len(exponent) > 4 {
		return nil
	}
	exponentValue := new(big.Int).SetBytes(exponent)
	if exponentValue.Sign() <= 0 {
		return nil
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: int(exponentValue.Int64())}
}
