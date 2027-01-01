package realtime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"
)

// Member is one connection present in a channel.
type Member struct {
	ConnectionID string          `json:"connection_id"`
	UserID       string          `json:"user_id,omitempty"`
	SessionID    string          `json:"sid,omitempty"`
	Principal    PrincipalKind   `json:"principal"`
	State        json.RawMessage `json:"state,omitempty"`
}

// Presence records who is in each channel of each app, across pods. Callers
// announce the changes; the store only keeps them.
type Presence interface {
	// Join adds or replaces m and returns every member, m included.
	Join(ctx context.Context, appID, channel string, m Member) ([]Member, error)
	List(ctx context.Context, appID, channel string) ([]Member, error)
	// Update and Leave report false when the connection is not a member.
	Update(ctx context.Context, appID, channel, connectionID string, state json.RawMessage) (Member, bool, error)
	Leave(ctx context.Context, appID, channel, connectionID string) (Member, bool, error)
}

// MemoryPresence is the Presence of a single replica.
type MemoryPresence struct {
	mu       sync.Mutex
	channels map[topic]map[string]Member
}

var _ Presence = (*MemoryPresence)(nil)

// NewMemoryPresence returns an empty store.
func NewMemoryPresence() *MemoryPresence {
	return &MemoryPresence{channels: map[topic]map[string]Member{}}
}

// Join implements Presence.
func (p *MemoryPresence) Join(_ context.Context, appID, channel string, m Member) ([]Member, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := topic{appID, channel}
	if p.channels[t] == nil {
		p.channels[t] = map[string]Member{}
	}
	m.State = bytes.Clone(m.State)
	p.channels[t][m.ConnectionID] = m
	return p.snapshot(t), nil
}

// List implements Presence.
func (p *MemoryPresence) List(_ context.Context, appID, channel string) ([]Member, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshot(topic{appID, channel}), nil
}

// Update implements Presence.
func (p *MemoryPresence) Update(_ context.Context, appID, channel, connectionID string, state json.RawMessage) (Member, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	members := p.channels[topic{appID, channel}]
	m, ok := members[connectionID]
	if !ok {
		return Member{}, false, nil
	}
	m.State = bytes.Clone(state)
	members[connectionID] = m
	return m, true, nil
}

// Leave implements Presence.
func (p *MemoryPresence) Leave(_ context.Context, appID, channel, connectionID string) (Member, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := topic{appID, channel}
	m, ok := p.channels[t][connectionID]
	if !ok {
		return Member{}, false, nil
	}
	delete(p.channels[t], connectionID)
	if len(p.channels[t]) == 0 {
		delete(p.channels, t)
	}
	return m, true, nil
}

// snapshot returns the members in a stable order. The caller holds mu.
func (p *MemoryPresence) snapshot(t topic) []Member {
	return slices.SortedFunc(maps.Values(p.channels[t]), func(a, b Member) int {
		return cmp.Compare(a.ConnectionID, b.ConnectionID)
	})
}

// ValidState reports whether a presence state is acceptable: absent, or a JSON
// object of at most maxBytes.
func ValidState(state json.RawMessage, maxBytes int) bool {
	return len(state) == 0 || len(state) <= maxBytes && isObject(state)
}
