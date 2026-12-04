package federation

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestReplayGuardRejectsSecondClaim(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	g := NewRedisReplayGuard(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	require.NoError(t, g.Claim(ctx, "j1", time.Minute))
	require.ErrorIs(t, g.Claim(ctx, "j1", time.Minute), ErrReplay)
	require.True(t, mr.Exists("wk:fed:jti:j1"))
	mr.FastForward(61 * time.Second)
	require.NoError(t, g.Claim(ctx, "j1", time.Minute))
}

func TestReplayGuardAllowsDistinctJTIs(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	g := NewRedisReplayGuard(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	require.NoError(t, g.Claim(ctx, "j1", time.Minute))
	require.NoError(t, g.Claim(ctx, "j2", time.Minute))
}

func TestReplayGuardWithoutRedisFails(t *testing.T) {
	g := NewRedisReplayGuard(nil)
	require.ErrorIs(t, g.Claim(context.Background(), "j1", time.Minute), ErrRedisRequired)
}

func TestReplayGuardRejectsEmptyJTIAndBadTTL(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	g := NewRedisReplayGuard(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	require.ErrorIs(t, g.Claim(ctx, "", time.Minute), ErrInvalidAssertion)
	require.Error(t, g.Claim(ctx, "j1", 0))
}

func TestReplayGuardPropagatesRedisFailure(t *testing.T) {
	mr := miniredis.RunT(t)
	g := NewRedisReplayGuard(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	mr.Close()
	err := g.Claim(context.Background(), "j1", time.Minute)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrReplay)
}
