package realtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// podTTL is how long a pod counts as alive after it last said so. With a
	// sweep every 5 seconds, a dead pod's members leave within 20.
	podTTL = 15 * time.Second
	// presenceTTL drops a channel no live pod has members in any more.
	presenceTTL = 4 * podTTL
)

// departure is a member a sweep removed, still to be announced.
type departure struct {
	topic
	Member Member
}

// RedisPresence is the Presence of several replicas: one hash per channel,
// from connection id to member and the pod holding it.
type RedisPresence struct {
	client *redis.Client
	prefix string
	pod    string

	mu sync.Mutex
	// registered is set once the pod's key has been written.
	registered bool
	// pending holds the leaves that failed, to be retried.
	pending map[pendingLeave]Member
}

type pendingLeave struct {
	topic
	connectionID string
}

var _ Presence = (*RedisPresence)(nil)

type redisMember struct {
	Member
	Pod string `json:"pod"`
}

// NewRedisPresence keeps presence in the Redis of bus, which owns the client.
func NewRedisPresence(bus *RedisBus) *RedisPresence {
	var id [16]byte
	_, _ = rand.Read(id[:]) // never fails
	p := &RedisPresence{client: bus.client, prefix: bus.prefix, pod: hex.EncodeToString(id[:]), pending: map[pendingLeave]Member{}}
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	defer cancel()
	// If it fails, the first sweep registers the pod.
	p.registered = p.client.Set(ctx, p.podKey(p.pod), 1, podTTL).Err() == nil
	return p
}

// Close takes the pod out, on a clean shutdown.
func (p *RedisPresence) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	defer cancel()
	_ = p.client.Del(ctx, p.podKey(p.pod)).Err()
}

func (p *RedisPresence) podKey(pod string) string { return p.prefix + "pod:" + pod }

// key is unambiguous because app names have no colon.
func (p *RedisPresence) key(appID, channel string) string {
	return p.prefix + "p:" + appID + ":" + channel
}

// Join implements Presence.
func (p *RedisPresence) Join(ctx context.Context, appID, channel string, m Member) ([]Member, error) {
	p.mu.Lock()
	delete(p.pending, pendingLeave{topic{appID, channel}, m.ConnectionID})
	p.mu.Unlock()
	data, err := encodeJSON(redisMember{m, p.pod})
	if err != nil {
		return nil, err
	}
	key := p.key(appID, channel)
	var all *redis.MapStringStringCmd
	if _, err := p.client.TxPipelined(ctx, func(tx redis.Pipeliner) error {
		tx.HSet(ctx, key, m.ConnectionID, data)
		tx.Expire(ctx, key, presenceTTL)
		all = tx.HGetAll(ctx, key)
		return nil
	}); err != nil {
		return nil, err
	}
	return members(all.Val()), nil
}

// List implements Presence.
func (p *RedisPresence) List(ctx context.Context, appID, channel string) ([]Member, error) {
	all, err := p.client.HGetAll(ctx, p.key(appID, channel)).Result()
	if err != nil {
		return nil, err
	}
	return members(all), nil
}

// members decodes a channel's hash in the same order as the memory store.
func members(all map[string]string) []Member {
	out := make([]Member, 0, len(all))
	for _, data := range all {
		var m redisMember
		if json.Unmarshal([]byte(data), &m) == nil {
			out = append(out, m.Member)
		}
	}
	slices.SortFunc(out, func(a, b Member) int { return strings.Compare(a.ConnectionID, b.ConnectionID) })
	return out
}

func (p *RedisPresence) get(ctx context.Context, key, connectionID string) (redisMember, bool, error) {
	var m redisMember
	data, err := p.client.HGet(ctx, key, connectionID).Bytes()
	if errors.Is(err, redis.Nil) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, false, err
	}
	return m, true, nil
}

// Update implements Presence. A connection's changes are serialized by its
// hub, so reading then writing is safe.
func (p *RedisPresence) Update(ctx context.Context, appID, channel, connectionID string, state json.RawMessage) (Member, bool, error) {
	key := p.key(appID, channel)
	m, ok, err := p.get(ctx, key, connectionID)
	if !ok || err != nil {
		return Member{}, false, err
	}
	m.State = state
	data, err := encodeJSON(m)
	if err != nil {
		return Member{}, false, err
	}
	if err := p.client.HSet(ctx, key, connectionID, data).Err(); err != nil {
		return Member{}, false, err
	}
	return m.Member, true, nil
}

// Leave implements Presence.
func (p *RedisPresence) Leave(ctx context.Context, appID, channel, connectionID string) (Member, bool, error) {
	key := p.key(appID, channel)
	m, ok, err := p.get(ctx, key, connectionID)
	var removed int64
	if ok && err == nil {
		removed, err = p.client.HDel(ctx, key, connectionID).Result()
	}
	if err != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		// Enough to announce it: clients apply presence by connection_id.
		p.pending[pendingLeave{topic{appID, channel}, connectionID}] = Member{ConnectionID: connectionID, UserID: m.UserID, SessionID: m.SessionID, Principal: m.Principal}
		return Member{}, false, err
	}
	return m.Member, removed == 1, nil
}

// sweep keeps the pod alive, retries failed leaves and removes the members of
// dead pods from the channels this pod has members in. expired reports that
// this pod had been given up, so others may have removed its members.
func (p *RedisPresence) sweep(ctx context.Context, here []topic) (gone []departure, expired bool, err error) {
	if expired, err = p.refresh(ctx); err != nil {
		return nil, false, err
	}
	p.mu.Lock()
	retry := make(map[pendingLeave]Member, len(p.pending))
	for leave, m := range p.pending {
		retry[leave] = m
	}
	p.mu.Unlock()
	for leave, m := range retry {
		if err := p.client.HDel(ctx, p.key(leave.appID, leave.channel), leave.connectionID).Err(); err != nil {
			return gone, expired, err
		}
		p.mu.Lock()
		delete(p.pending, leave)
		p.mu.Unlock()
		// Announced even if it was already gone: the first try may have
		// removed it without telling anyone.
		gone = append(gone, departure{leave.topic, m})
	}
	alive := map[string]bool{p.pod: true}
	for _, t := range here {
		key := p.key(t.appID, t.channel)
		all, err := p.client.HGetAll(ctx, key).Result()
		if err != nil {
			return gone, expired, err
		}
		for connectionID, data := range all {
			var m redisMember
			if json.Unmarshal([]byte(data), &m) != nil {
				continue
			}
			up, known := alive[m.Pod]
			if !known {
				n, err := p.client.Exists(ctx, p.podKey(m.Pod)).Result()
				if err != nil {
					return gone, expired, err
				}
				up = n == 1
				alive[m.Pod] = up
			}
			if up {
				continue
			}
			// Only whoever removes it announces it.
			n, err := p.client.HDel(ctx, key, connectionID).Result()
			if err != nil {
				return gone, expired, err
			}
			if n == 1 {
				gone = append(gone, departure{t, m.Member})
			}
		}
		if err := p.client.Expire(ctx, key, presenceTTL).Err(); err != nil {
			return gone, expired, err
		}
	}
	return gone, expired, nil
}

func (p *RedisPresence) refresh(ctx context.Context) (expired bool, err error) {
	err = p.client.SetArgs(ctx, p.podKey(p.pod), 1, redis.SetArgs{Mode: "XX", TTL: podTTL}).Err()
	if !errors.Is(err, redis.Nil) {
		return false, err
	}
	if err := p.client.Set(ctx, p.podKey(p.pod), 1, podTTL).Err(); err != nil {
		return false, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	expired, p.registered = p.registered, true
	return expired, nil
}
