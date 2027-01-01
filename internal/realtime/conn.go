package realtime

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type outFrame struct {
	typ  websocket.MessageType
	data []byte
}

// conn is one authenticated connection of the hub.
//
// opMu guards session, channels, expiry and checked, which the read loop and
// reconciliation both change. Without it, other goroutines only use app, id,
// userID, sid and tokenID, which never change, and send or shutdown.
type conn struct {
	hub *Hub
	ws  *websocket.Conn
	app string
	id  string
	sid string
	// userID is set for users, tokenID for app tokens.
	userID  string
	tokenID string

	opMu    sync.Mutex
	checked *AppConfig // the config the channels were last checked against
	session Session
	// The quotas of the config quotasFor, and what was spent of them; guarded
	// by opMu too.
	quotas    Quotas
	quotasFor *AppConfig
	messages  bucket
	control   bucket
	refusals  bucket
	channels  map[string]Member
	expiry    *time.Timer

	out  chan outFrame
	wg   sync.WaitGroup
	mu   sync.Mutex
	done bool // no more frames are accepted
	// queued is the bytes waiting in out.
	queued int
}

// send queues a frame without blocking. A consumer that lets its queue fill up
// is disconnected, so it never holds up anyone else.
func (c *conn) send(typ websocket.MessageType, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return
	}
	n := len(data)
	if c.queued+n <= c.hub.QueueBytes && c.hub.queued.Load()+int64(n) <= c.hub.PodQueueBytes {
		select {
		case c.out <- outFrame{typ, data}:
			c.queued += n
			c.hub.queued.Add(int64(n))
			return
		default:
		}
	}
	c.closeLocked(CloseSlowConsumer, "consumer too slow")
}

// shutdown closes the connection with a code. The first call wins.
func (c *conn) shutdown(code int, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked(code, reason)
}

func (c *conn) closeLocked(code int, reason string) {
	if c.done {
		return
	}
	c.done = true
	// In the background: closing waits for the peer, and callers include the
	// dispatcher.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		_ = c.ws.Close(websocket.StatusCode(code), reason)
	}()
}

func (c *conn) isClosing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done
}

// release stops accepting frames and returns the queued bytes to the pod.
func (c *conn) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done = true
	c.hub.queued.Add(-int64(c.queued))
	c.queued = -1
}

func (c *conn) sent(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queued < 0 {
		return
	}
	c.queued -= n
	c.hub.queued.Add(-int64(n))
}

func (c *conn) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			// Not derived from ctx: cancelling a write drops the connection.
			writeCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
			err := c.ws.Write(writeCtx, f.typ, f.data)
			cancel()
			c.sent(len(f.data))
			if err != nil {
				return
			}
		}
	}
}

func (c *conn) pingLoop(ctx context.Context) {
	t := time.NewTicker(c.hub.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := c.ws.Ping(pingCtx)
			cancel()
			if err != nil {
				_ = c.ws.CloseNow()
				return
			}
		}
	}
}

// expireAt closes the connection when its token expires. A token without
// expiry never does.
func (c *conn) expireAt(t time.Time) {
	if c.expiry != nil {
		c.expiry.Stop()
		c.expiry = nil
	}
	if !t.IsZero() {
		c.expiry = time.AfterFunc(time.Until(t), func() { c.shutdown(CloseTokenExpired, "token expired") })
	}
}
