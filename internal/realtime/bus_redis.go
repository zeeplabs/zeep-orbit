package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// redisPingInterval is how long the subscriber connection may stay silent
// before it is pinged, and again before it is given up.
const redisPingInterval = 5 * time.Second

// RedisBus is the Bus of several replicas, on Redis pub/sub. Nothing is
// replayed: whenever the subscription is lost an Event with Lost set is
// delivered, and the subscriber connection is rebuilt.
type RedisBus struct {
	client *redis.Client
	// prefix keeps installations sharing one Redis apart: pub/sub ignores the
	// database number.
	prefix  string
	events  chan Event
	healthy atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}

	mu   sync.Mutex
	ps   *redis.PubSub
	subs map[string]*redisSub
}

type redisSub struct {
	topic
	// ready is closed once Redis confirms the subscription.
	ready     chan struct{}
	confirmed bool
}

var _ Bus = (*RedisBus)(nil)

// NewRedisBus connects to url (redis:// or rediss://). It does not fail when
// Redis is down: the bus stays unhealthy until it can subscribe.
func NewRedisBus(url, installationID string, buffer int) (*RedisBus, error) {
	o, err := redis.ParseURL(url)
	if err != nil {
		// The parse error may quote the URL, password included.
		return nil, errors.New("realtime: invalid redis URL")
	}
	b := &RedisBus{
		client: redis.NewClient(o),
		prefix: "zo:" + installationID + ":",
		events: make(chan Event, buffer),
		done:   make(chan struct{}),
		subs:   map[string]*redisSub{},
	}
	b.ctx, b.cancel = context.WithCancel(context.Background())
	b.ps = b.client.Subscribe(b.ctx, b.controlChannel())
	go b.receive()
	return b, nil
}

func (b *RedisBus) controlChannel() string { return b.prefix + "control" }

// channelName is unambiguous because app names have no colon.
func (b *RedisBus) channelName(appID, channel string) string {
	return b.prefix + "c:" + appID + ":" + channel
}

// Healthy reports whether the bus is subscribed and receiving.
func (b *RedisBus) Healthy() bool { return b.healthy.Load() }

// Publish sends e to every pod subscribed to the channel.
func (b *RedisBus) Publish(ctx context.Context, appID, channel string, e Envelope) error {
	return b.publish(ctx, b.channelName(appID, channel), e)
}

// Control sends m to every pod.
func (b *RedisBus) Control(ctx context.Context, m ControlMsg) error {
	return b.publish(ctx, b.controlChannel(), m)
}

func (b *RedisBus) publish(ctx context.Context, name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.client.Publish(ctx, name, data).Err()
}

// Subscribe returns once Redis confirmed it, so that nothing published after
// is missed.
func (b *RedisBus) Subscribe(ctx context.Context, appID, channel string) error {
	name := b.channelName(appID, channel)
	b.mu.Lock()
	sub := b.subs[name]
	var err error
	if sub == nil {
		sub = &redisSub{topic: topic{appID, channel}, ready: make(chan struct{})}
		b.subs[name] = sub
		err = b.ps.Subscribe(ctx, name)
	}
	b.mu.Unlock()
	if err == nil {
		select {
		case <-sub.ready:
			return nil
		case <-ctx.Done():
			err = ctx.Err()
		case <-b.ctx.Done():
			err = errBusClosed
		}
	}
	_ = b.Unsubscribe(context.WithoutCancel(ctx), appID, channel)
	return err
}

// Unsubscribe stops delivering a channel. A failure to tell Redis is repaired
// when the subscriber connection is rebuilt.
func (b *RedisBus) Unsubscribe(ctx context.Context, appID, channel string) error {
	name := b.channelName(appID, channel)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.subs, name)
	return b.ps.Unsubscribe(ctx, name)
}

// Receive returns the single stream of events. It is never closed.
func (b *RedisBus) Receive() <-chan Event { return b.events }

// Close stops receiving and closes the Redis connections.
func (b *RedisBus) Close() {
	b.cancel()
	b.mu.Lock()
	_ = b.ps.Close() // unblocks the receive loop
	b.mu.Unlock()
	<-b.done
	_ = b.client.Close()
}

// receive reads the subscriber connection. The library's own channel is not
// used: it drops messages when its buffer is full.
func (b *RedisBus) receive() {
	defer close(b.done)
	pinged := false
	for b.ctx.Err() == nil {
		b.mu.Lock()
		ps := b.ps
		b.mu.Unlock()
		msg, err := ps.ReceiveTimeout(b.ctx, redisPingInterval)
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() && !pinged && ps.Ping(b.ctx) == nil {
				pinged = true
				continue
			}
			pinged = false
			b.resubscribe()
			continue
		}
		pinged = false
		switch m := msg.(type) {
		case *redis.Subscription:
			if m.Kind == "subscribe" {
				b.confirm(m.Channel)
			}
		case *redis.Message:
			b.deliver(m.Channel, []byte(m.Payload))
		}
	}
}

func (b *RedisBus) confirm(name string) {
	if name == b.controlChannel() {
		b.healthy.Store(true)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if sub := b.subs[name]; sub != nil && !sub.confirmed {
		sub.confirmed = true
		close(sub.ready)
	}
}

// resubscribe reports the loss and starts a new subscriber connection with the
// same channels.
func (b *RedisBus) resubscribe() {
	if b.ctx.Err() != nil {
		return
	}
	if b.healthy.Swap(false) {
		b.emit(Event{Lost: true})
	}
	// Redis may be down: do not spin.
	select {
	case <-b.ctx.Done():
		return
	case <-time.After(500 * time.Millisecond):
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	names := []string{b.controlChannel()}
	for name := range b.subs {
		names = append(names, name)
	}
	_ = b.ps.Close()
	b.ps = b.client.Subscribe(b.ctx, names...)
}

func (b *RedisBus) deliver(name string, data []byte) {
	if name == b.controlChannel() {
		var m ControlMsg
		if json.Unmarshal(data, &m) == nil {
			b.emit(Event{AppID: m.AppID, Control: &m})
		}
		return
	}
	b.mu.Lock()
	sub := b.subs[name]
	b.mu.Unlock()
	var e Envelope
	if sub == nil || json.Unmarshal(data, &e) != nil {
		return
	}
	b.emit(Event{AppID: sub.appID, Channel: sub.channel, Envelope: &e})
}

// emit waits for room: a full queue slows Redis down instead of dropping.
func (b *RedisBus) emit(e Event) {
	select {
	case b.events <- e:
	case <-b.ctx.Done():
	}
}
