package realtime

import (
	"context"
	"errors"
	"sync"
)

// Envelope is a publish travelling between pods: the sender stamped by the
// server, the target filter and the opaque payload.
type Envelope struct {
	// Presence is set on a presence change; the other fields are then unused.
	Presence *PresenceEvent `json:"presence,omitempty"`

	From    Sender  `json:"from"`
	To      *Target `json:"to,omitempty"`
	Self    bool    `json:"self,omitempty"`
	Binary  bool    `json:"binary,omitempty"`
	Payload []byte  `json:"payload"`
}

// PresenceEvent is a member joining, changing or leaving a channel.
type PresenceEvent struct {
	Event  string `json:"event"`
	Member Member `json:"member"`
}

// ControlKind is what a control message asks every pod to do.
type ControlKind string

const (
	// ControlRevokeSession closes the connections of one login session.
	ControlRevokeSession ControlKind = "revoke_session"
	// ControlRevokeUser closes every connection of a user.
	ControlRevokeUser ControlKind = "revoke_user"
	// ControlRevokeToken closes the connections of one app token, by jti.
	ControlRevokeToken ControlKind = "revoke_token"
)

// ControlMsg is delivered to every pod, whatever it is subscribed to.
type ControlMsg struct {
	Kind  ControlKind `json:"kind"`
	AppID string      `json:"app_id"`
	ID    string      `json:"id"`
}

// Event is one thing received from the bus: an Envelope on a channel of an
// app, or a Control message.
type Event struct {
	AppID    string
	Channel  string
	Envelope *Envelope
	Control  *ControlMsg
	// Lost means publishes may have been missed: clients have to resync.
	Lost bool
}

// Bus carries publishes and control messages between pods. Delivery is at most
// once. The app is a separate argument, taken by callers from the authenticated
// connection, so no channel name can reach another app.
type Bus interface {
	Publish(ctx context.Context, appID, channel string, e Envelope) error
	Subscribe(ctx context.Context, appID, channel string) error
	Unsubscribe(ctx context.Context, appID, channel string) error
	Control(ctx context.Context, m ControlMsg) error
	Receive() <-chan Event
	Close()
}

var errBusClosed = errors.New("realtime: bus is closed")

type topic struct{ appID, channel string }

// MemoryBus is the Bus of a single replica.
type MemoryBus struct {
	events chan Event
	done   chan struct{}
	close  sync.Once

	mu   sync.RWMutex
	subs map[topic]struct{}
}

var _ Bus = (*MemoryBus)(nil)

// NewMemoryBus returns a bus queueing up to buffer events. A full queue makes
// publishers wait: nothing is dropped and memory does not grow.
func NewMemoryBus(buffer int) *MemoryBus {
	return &MemoryBus{
		events: make(chan Event, buffer),
		done:   make(chan struct{}),
		subs:   map[topic]struct{}{},
	}
}

// Publish queues e if this pod is subscribed to the channel.
func (b *MemoryBus) Publish(ctx context.Context, appID, channel string, e Envelope) error {
	b.mu.RLock()
	_, subscribed := b.subs[topic{appID, channel}]
	b.mu.RUnlock()
	if !subscribed {
		return nil
	}
	return b.send(ctx, Event{AppID: appID, Channel: channel, Envelope: &e})
}

// Subscribe starts delivering a channel to Receive.
func (b *MemoryBus) Subscribe(_ context.Context, appID, channel string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[topic{appID, channel}] = struct{}{}
	return nil
}

// Unsubscribe stops delivering a channel.
func (b *MemoryBus) Unsubscribe(_ context.Context, appID, channel string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.subs, topic{appID, channel})
	return nil
}

// Control queues m.
func (b *MemoryBus) Control(ctx context.Context, m ControlMsg) error {
	return b.send(ctx, Event{AppID: m.AppID, Control: &m})
}

// Receive returns the single stream of events. It is never closed.
func (b *MemoryBus) Receive() <-chan Event { return b.events }

// Close makes further sends fail and releases blocked publishers.
func (b *MemoryBus) Close() { b.close.Do(func() { close(b.done) }) }

func (b *MemoryBus) send(ctx context.Context, e Event) error {
	// Checked first: select would otherwise pick a free slot after Close.
	select {
	case <-b.done:
		return errBusClosed
	default:
	}
	select {
	case b.events <- e:
		return nil
	case <-b.done:
		return errBusClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}
