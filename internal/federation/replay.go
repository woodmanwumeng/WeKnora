package federation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const replayKeyPrefix = "wk:fed:jti:"

type ReplayGuard interface {
	Claim(ctx context.Context, jti string, ttl time.Duration) error
}

type redisReplayGuard struct {
	rdb *redis.Client
}

func NewRedisReplayGuard(rdb *redis.Client) ReplayGuard {
	return &redisReplayGuard{rdb: rdb}
}

func (guard *redisReplayGuard) Claim(ctx context.Context, jti string, ttl time.Duration) error {
	if guard.rdb == nil {
		return ErrRedisRequired
	}
	if jti == "" {
		return fmt.Errorf("%w: empty jti", ErrInvalidAssertion)
	}
	if ttl <= 0 {
		return errors.New("federation: replay ttl must be positive")
	}
	claimed, err := guard.rdb.SetNX(ctx, replayKeyPrefix+jti, "1", ttl).Result()
	if err != nil {
		return fmt.Errorf("federation: claim jti: %w", err)
	}
	if !claimed {
		return ErrReplay
	}
	return nil
}
