package federation

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type jwksFixture struct {
	server   *httptest.Server
	requests atomic.Int32
	mu       sync.Mutex
	body     []map[string]any
	status   int
}

func newJWKSFixture(t *testing.T, keys ...map[string]any) *jwksFixture {
	t.Helper()
	fixture := &jwksFixture{body: keys, status: http.StatusOK}
	fixture.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		fixture.requests.Add(1)
		fixture.mu.Lock()
		status, body := fixture.status, fixture.body
		fixture.mu.Unlock()
		if status != http.StatusOK {
			writer.WriteHeader(status)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(writer).Encode(map[string]any{"keys": body}))
	}))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (fixture *jwksFixture) setKeys(keys ...map[string]any) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.body = keys
}

func (fixture *jwksFixture) setStatus(status int) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.status = status
}

func (fixture *jwksFixture) count() int {
	return int(fixture.requests.Load())
}

type testClock struct {
	mu      sync.Mutex
	current time.Time
}

func newTestClock() *testClock {
	return &testClock{current: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
}

func (clock *testClock) now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.current
}

func (clock *testClock) advance(duration time.Duration) {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.current = clock.current.Add(duration)
}

func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

func rsaJWK(kid string, key *rsa.PrivateKey, extra map[string]any) map[string]any {
	entry := map[string]any{
		"kty": "RSA",
		"kid": kid,
		"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}
	for name, value := range extra {
		entry[name] = value
	}
	return entry
}

func newTestCache(fixture *jwksFixture, clock *testClock) *JWKSCache {
	return NewJWKSCache(fixture.server.URL, 10*time.Minute, fixture.server.Client(), clock.now)
}

func TestJWKSCacheReturnsKeyAndCaches(t *testing.T) {
	key := newRSAKey(t)
	fixture := newJWKSFixture(t, rsaJWK("k1", key, map[string]any{"use": "sig", "alg": "RS256"}))
	cache := newTestCache(fixture, newTestClock())

	first, err := cache.Key(context.Background(), "k1")
	require.NoError(t, err)
	require.Equal(t, key.PublicKey.N, first.N)
	require.Equal(t, key.PublicKey.E, first.E)
	second, err := cache.Key(context.Background(), "k1")
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, 1, fixture.count())
}

func TestJWKSCacheRefetchesOnUnknownKid(t *testing.T) {
	first, second := newRSAKey(t), newRSAKey(t)
	fixture := newJWKSFixture(t, rsaJWK("k1", first, nil))
	clock := newTestClock()
	cache := newTestCache(fixture, clock)
	_, err := cache.Key(context.Background(), "k1")
	require.NoError(t, err)

	fixture.setKeys(rsaJWK("k1", first, nil), rsaJWK("k2", second, nil))
	clock.advance(31 * time.Second)
	key, err := cache.Key(context.Background(), "k2")
	require.NoError(t, err)
	require.Equal(t, second.PublicKey.N, key.N)
	require.Equal(t, 2, fixture.count())
}

func TestJWKSCacheUnknownKidRefetchIsRateLimited(t *testing.T) {
	fixture := newJWKSFixture(t, rsaJWK("k1", newRSAKey(t), nil))
	clock := newTestClock()
	cache := newTestCache(fixture, clock)
	_, err := cache.Key(context.Background(), "k1")
	require.NoError(t, err)
	require.Equal(t, 1, fixture.count())

	clock.advance(31 * time.Second)
	for attempt := 0; attempt < 10; attempt++ {
		_, err := cache.Key(context.Background(), "bogus")
		require.ErrorIs(t, err, ErrUnknownKID)
	}
	require.Equal(t, 2, fixture.count())

	clock.advance(31 * time.Second)
	_, err = cache.Key(context.Background(), "bogus")
	require.ErrorIs(t, err, ErrUnknownKID)
	require.Equal(t, 3, fixture.count())
}

func TestJWKSCacheExpiresAfterTTL(t *testing.T) {
	fixture := newJWKSFixture(t, rsaJWK("k1", newRSAKey(t), nil))
	clock := newTestClock()
	cache := newTestCache(fixture, clock)
	_, err := cache.Key(context.Background(), "k1")
	require.NoError(t, err)

	clock.advance(9 * time.Minute)
	_, err = cache.Key(context.Background(), "k1")
	require.NoError(t, err)
	require.Equal(t, 1, fixture.count())

	clock.advance(time.Minute + time.Second)
	_, err = cache.Key(context.Background(), "k1")
	require.NoError(t, err)
	require.Equal(t, 2, fixture.count())
}

func TestJWKSCacheIgnoresNonRSAAndEncKeys(t *testing.T) {
	key := newRSAKey(t)
	fixture := newJWKSFixture(t,
		map[string]any{"kty": "EC", "kid": "ec", "crv": "P-256", "x": "AA", "y": "AA"},
		rsaJWK("enc", key, map[string]any{"use": "enc"}),
		rsaJWK("es", key, map[string]any{"alg": "ES256"}),
		rsaJWK("sig", key, map[string]any{"use": "sig"}),
	)
	cache := newTestCache(fixture, newTestClock())

	_, err := cache.Key(context.Background(), "sig")
	require.NoError(t, err)
	for _, kid := range []string{"ec", "enc", "es"} {
		_, err := cache.Key(context.Background(), kid)
		require.ErrorIs(t, err, ErrUnknownKID, kid)
	}
}

func TestJWKSCacheServesStaleKeyWhenFetchFails(t *testing.T) {
	fixture := newJWKSFixture(t, rsaJWK("k1", newRSAKey(t), nil))
	clock := newTestClock()
	cache := newTestCache(fixture, clock)
	_, err := cache.Key(context.Background(), "k1")
	require.NoError(t, err)

	fixture.setStatus(http.StatusInternalServerError)
	clock.advance(10*time.Minute + time.Second)
	for attempt := 0; attempt < 5; attempt++ {
		_, err = cache.Key(context.Background(), "k1")
		require.NoError(t, err)
	}
	require.Equal(t, 2, fixture.count())

	clock.advance(31 * time.Second)
	fixture.setStatus(http.StatusOK)
	_, err = cache.Key(context.Background(), "k1")
	require.NoError(t, err)
	require.Equal(t, 3, fixture.count())
}

func TestJWKSCacheReturnsFetchErrorWhenNothingCached(t *testing.T) {
	fixture := newJWKSFixture(t)
	fixture.setStatus(http.StatusInternalServerError)
	cache := newTestCache(fixture, newTestClock())

	_, err := cache.Key(context.Background(), "k1")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrUnknownKID)
}

func TestJWKSCacheRejectsOversizedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"keys":[],"pad":"`))
		_, _ = writer.Write(make([]byte, 70*1024))
	}))
	t.Cleanup(server.Close)
	cache := NewJWKSCache(server.URL, time.Minute, server.Client(), newTestClock().now)

	_, err := cache.Key(context.Background(), "k1")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrUnknownKID)
}

func TestJWKSCacheCoalescesConcurrentRefresh(t *testing.T) {
	fixture := newJWKSFixture(t, rsaJWK("k1", newRSAKey(t), nil))
	cache := newTestCache(fixture, newTestClock())

	var group sync.WaitGroup
	for worker := 0; worker < 20; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := cache.Key(context.Background(), "k1")
			require.NoError(t, err)
		}()
	}
	group.Wait()
	require.Equal(t, 1, fixture.count())
}
