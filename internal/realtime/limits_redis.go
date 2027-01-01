package realtime

import (
	"context"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// SharedLimits enforces the per-app quotas across pods. NewRedisLimits is the
// implementation.
type SharedLimits interface {
	// connect takes one of the app's connection places; disconnect frees it.
	connect(ctx context.Context, app string, limit int) (bool, error)
	disconnect(ctx context.Context, app string) error
	// sync sets what this pod really holds, healing lost releases.
	sync(ctx context.Context, connections map[string]int) error
	message(ctx context.Context, app string, rate int) (bool, error)
	join(ctx context.Context, app string, rate, burst int) (bool, error)
}

// KEYS: the app's hash of pod to connections. ARGV: limit, pod, prefix of the
// pod keys, TTL in milliseconds. A dead pod's connections stop counting.
var connectScript = redis.NewScript(`
local total = 0
local held = redis.call('HGETALL', KEYS[1])
for i = 1, #held, 2 do
  if held[i] ~= ARGV[2] and redis.call('EXISTS', ARGV[3] .. held[i]) == 0 then
    redis.call('HDEL', KEYS[1], held[i])
  else
    total = total + tonumber(held[i + 1])
  end
end
if total >= tonumber(ARGV[1]) then return 0 end
redis.call('HINCRBY', KEYS[1], ARGV[2], 1)
redis.call('PEXPIRE', KEYS[1], ARGV[4])
return 1`)

var disconnectScript = redis.NewScript(`
if redis.call('HINCRBY', KEYS[1], ARGV[1], -1) <= 0 then redis.call('HDEL', KEYS[1], ARGV[1]) end
return 1`)

// Reserves a batch of the app's messages of the current second, by the clock
// of Redis. KEYS: counter prefix. ARGV: rate, batch. Returns what was granted
// and the microseconds left in the second.
var reserveScript = redis.NewScript(`
local now = redis.call('TIME')
local key = KEYS[1] .. now[1]
local rate, batch = tonumber(ARGV[1]), tonumber(ARGV[2])
local used = redis.call('INCRBY', key, batch)
redis.call('EXPIRE', key, 2)
return { math.max(0, math.min(batch, rate - (used - batch))), 1000000 - tonumber(now[2]) }`)

// A token bucket. KEYS: the bucket. ARGV: rate, burst.
var bucketScript = redis.NewScript(`
local now = redis.call('TIME')
local at = tonumber(now[1]) + tonumber(now[2]) / 1000000
local rate, burst = tonumber(ARGV[1]), tonumber(ARGV[2])
local state = redis.call('HMGET', KEYS[1], 'tokens', 'at')
local tokens = tonumber(state[1]) or burst
tokens = math.min(burst, tokens + math.max(0, at - (tonumber(state[2]) or at)) * rate)
local ok = 0
if tokens >= 1 then tokens, ok = tokens - 1, 1 end
redis.call('HSET', KEYS[1], 'tokens', tokens, 'at', string.format('%.6f', at))
redis.call('PEXPIRE', KEYS[1], math.ceil(burst / rate * 1000) + 1000)
return ok`)

// RedisLimits counts the quotas in Redis.
type RedisLimits struct {
	pods *RedisPresence

	mu sync.Mutex
	// counted holds the apps this pod has a connection count for.
	counted map[string]bool
	batches map[string]*messageBatch
}

// messageBatch is what is left of the messages reserved for one app.
type messageBatch struct {
	mu    sync.Mutex
	left  int
	empty bool
	until time.Time
}

var _ SharedLimits = (*RedisLimits)(nil)

// NewRedisLimits shares quotas among the pods of presence, whose pod keys tell
// which of them are alive.
func NewRedisLimits(presence *RedisPresence) *RedisLimits {
	return &RedisLimits{pods: presence, counted: map[string]bool{}, batches: map[string]*messageBatch{}}
}

func (l *RedisLimits) key(kind, app string) string { return l.pods.prefix + kind + ":" + app }

func (l *RedisLimits) connect(ctx context.Context, app string, limit int) (bool, error) {
	l.mu.Lock()
	l.counted[app] = true
	l.mu.Unlock()
	n, err := connectScript.Run(ctx, l.pods.client, []string{l.key("conns", app)},
		limit, l.pods.pod, l.pods.podKey(""), presenceTTL.Milliseconds()).Int()
	return n == 1, err
}

func (l *RedisLimits) disconnect(ctx context.Context, app string) error {
	return disconnectScript.Run(ctx, l.pods.client, []string{l.key("conns", app)}, l.pods.pod).Err()
}

func (l *RedisLimits) sync(ctx context.Context, connections map[string]int) error {
	l.mu.Lock()
	for app := range connections {
		l.counted[app] = true
	}
	apps := make([]string, 0, len(l.counted))
	for app := range l.counted {
		apps = append(apps, app)
	}
	l.mu.Unlock()
	for _, app := range apps {
		key, n := l.key("conns", app), connections[app]
		if n == 0 {
			if err := l.pods.client.HDel(ctx, key, l.pods.pod).Err(); err != nil {
				return err
			}
			l.mu.Lock()
			delete(l.counted, app)
			l.mu.Unlock()
			continue
		}
		if _, err := l.pods.client.TxPipelined(ctx, func(tx redis.Pipeliner) error {
			tx.HSet(ctx, key, l.pods.pod, n)
			tx.PExpire(ctx, key, presenceTTL)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// message spends from a batch of a tenth of the rate, so that a publish rarely
// waits on Redis. A batch left unused by one pod is lost to the others.
func (l *RedisLimits) message(ctx context.Context, app string, rate int) (bool, error) {
	l.mu.Lock()
	b := l.batches[app]
	if b == nil {
		b = &messageBatch{}
		l.batches[app] = b
	}
	l.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	current := now.Before(b.until)
	if current && b.left > 0 {
		b.left--
		return true, nil
	}
	// An empty grant is remembered: the second is spent.
	if current && b.empty {
		return false, nil
	}
	got, err := reserveScript.Run(ctx, l.pods.client, []string{l.key("rate", app) + ":"}, rate, max(1, rate/10)).Int64Slice()
	if err != nil {
		return false, err
	}
	// A batch is only good within its second.
	b.left, b.empty, b.until = int(got[0]), got[0] == 0, now.Add(time.Duration(got[1])*time.Microsecond)
	if b.empty {
		return false, nil
	}
	b.left--
	return true, nil
}

func (l *RedisLimits) join(ctx context.Context, app string, rate, burst int) (bool, error) {
	n, err := bucketScript.Run(ctx, l.pods.client, []string{l.key("joins", app)}, rate, burst).Int()
	return n == 1, err
}
