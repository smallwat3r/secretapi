package domain

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrNotFound is returned when a secret does not exist or has expired.
var ErrNotFound = errors.New("secret not found")

// ErrTooManyAttempts is returned when every read attempt for a secret is
// already taken by requests still being checked.
var ErrTooManyAttempts = errors.New("too many read attempts in progress")

type SecretRepository interface {
	StoreSecret(ctx context.Context, id string, secret []byte, ttl time.Duration) error
	// ReserveAttempt counts a read attempt against a live secret and returns
	// its blob with the attempt number, starting at 1. Counting before the
	// passcode is checked keeps concurrent guesses within MaxReadAttempts. It
	// returns ErrNotFound if the secret is gone, and ErrTooManyAttempts if
	// every attempt is taken.
	ReserveAttempt(ctx context.Context, id string) ([]byte, int64, error)
	// DeleteSecret removes the secret and reports whether it was still present,
	// so a caller can detect a concurrent read and keep the read-once guarantee.
	DeleteSecret(ctx context.Context, id string) (bool, error)
	Ping(ctx context.Context) error
}

type redisRepository struct {
	rdb *redis.Client
}

func NewRedisRepository(rdb *redis.Client) SecretRepository {
	return &redisRepository{rdb: rdb}
}

func (r *redisRepository) Ping(ctx context.Context) error {
	return r.rdb.Ping(ctx).Err()
}

func (r *redisRepository) StoreSecret(
	ctx context.Context, id string, secret []byte, ttl time.Duration,
) error {
	return r.rdb.Set(ctx, redisKey(id), secret, ttl).Err()
}

// DeleteSecret removes the secret and its attempts counter. The blob for an
// id is never overwritten, so a plain DEL is safe: the key either still holds
// the value we read or is already gone.
func (r *redisRepository) DeleteSecret(ctx context.Context, id string) (bool, error) {
	pipe := r.rdb.Pipeline()
	del := pipe.Del(ctx, redisKey(id))
	pipe.Del(ctx, attemptsKey(id))
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	return del.Val() == 1, nil
}

// reserveAttemptScript runs atomically on the server, so no WATCH/retry loop
// is needed. It only counts attempts against a live secret, keeps the
// counter's TTL aligned with the secret, and hands back an attempt over the
// limit at once so it never inflates the counter.
var reserveAttemptScript = redis.NewScript(`
local blob = redis.call('GET', KEYS[1])
if not blob then return false end
local n = redis.call('INCR', KEYS[2])
if n > tonumber(ARGV[1]) then
  redis.call('DECR', KEYS[2])
  return {n - 1}
end
local ttl = redis.call('PTTL', KEYS[1])
if ttl > 0 then redis.call('PEXPIRE', KEYS[2], ttl) end
return {n, blob}
`)

func (r *redisRepository) ReserveAttempt(ctx context.Context, id string) ([]byte, int64, error) {
	keys := []string{redisKey(id), attemptsKey(id)}
	res, err := reserveAttemptScript.Run(ctx, r.rdb, keys, MaxReadAttempts).Slice()
	if errors.Is(err, redis.Nil) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	if len(res) == 0 {
		return nil, 0, errors.New("empty reply from attempt script")
	}
	n, ok := res[0].(int64)
	if !ok {
		return nil, 0, fmt.Errorf("unexpected attempt counter type %T", res[0])
	}
	if len(res) < 2 {
		return nil, n, ErrTooManyAttempts
	}
	blob, ok := res[1].(string)
	if !ok {
		return nil, 0, fmt.Errorf("unexpected secret type %T", res[1])
	}
	return []byte(blob), n, nil
}

func redisKey(id string) string    { return "secret:" + id }
func attemptsKey(id string) string { return "secret:attempts:" + id }
