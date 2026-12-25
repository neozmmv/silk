package silk

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"sync"
	"time"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/relay"
)

const (
	minReconnectDelay = 250 * time.Millisecond
	maxReconnectDelay = 30 * time.Second
	connectTimeout    = 15 * time.Second

	// relayCloseTimeout is how long closing waits for the relay to answer.
	relayCloseTimeout = 2 * time.Second
)

// peerAddr is the address of a peer: its public key.
type peerAddr key.PublicKey

func (peerAddr) Network() string  { return "silk" }
func (a peerAddr) String() string { return key.PublicKey(a).String() }

type packet struct {
	from peerAddr
	data []byte
}

// packetConn makes a relay look like a UDP socket whose addresses are public
// keys, which is all QUIC needs. QUIC doesn't know how packets travel, so
// direct paths can be added here later without it noticing.
//
// As with UDP, packets can get lost: while the relay is unreachable they are
// dropped, and QUIC resends them once packetConn has reconnected.
type packetConn struct {
	local   peerAddr
	connect func(context.Context) (*relay.Client, error)
	onGone  func(key.PublicKey) // a packet could not be delivered
	onFatal func(error)         // the relay connection can't be recovered

	recv   chan packet
	ctx    context.Context // ends when closed
	cancel context.CancelFunc

	mu       sync.Mutex
	client   *relay.Client // nil while disconnected
	deadline chan struct{} // closed when the read deadline passes
	timer    *time.Timer
}

func newPacketConn(local key.PublicKey, connect func(context.Context) (*relay.Client, error), onGone func(key.PublicKey), onFatal func(error)) *packetConn {
	c := &packetConn{
		local:    peerAddr(local),
		connect:  connect,
		onGone:   onGone,
		onFatal:  onFatal,
		recv:     make(chan packet, 256),
		deadline: make(chan struct{}),
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	return c
}

// start begins receiving from an already connected client.
func (c *packetConn) start(client *relay.Client) {
	c.setClient(client)
	go c.run(client)
}

// setClient reports false, and closes the client, if c was closed.
func (c *packetConn) setClient(client *relay.Client) bool {
	c.mu.Lock()
	closed := c.ctx.Err() != nil
	if !closed {
		c.client = client
	}
	c.mu.Unlock()
	if closed && client != nil {
		client.Close()
	}
	return !closed
}

// run receives packets until c is closed, reconnecting when needed.
func (c *packetConn) run(client *relay.Client) {
	for {
		err := c.receive(client)
		c.setClient(nil)
		if c.ctx.Err() != nil {
			return
		}
		client.Close()
		if errors.Is(err, relay.ErrReplaced) {
			// Reconnecting would replace the other endpoint, which would
			// then replace this one, forever.
			c.onFatal(err)
			return
		}
		if client = c.reconnect(); client == nil {
			return
		}
	}
}

func (c *packetConn) receive(client *relay.Client) error {
	for {
		m, err := client.Recv()
		if err != nil {
			return err
		}
		if m.Gone {
			c.onGone(m.Peer)
			continue
		}
		select {
		case c.recv <- packet{peerAddr(m.Peer), m.Payload}:
		case <-c.ctx.Done():
			return c.ctx.Err()
		}
	}
}

// reconnect retries, waiting longer each time, and returns nil if c closes.
func (c *packetConn) reconnect() *relay.Client {
	for delay := minReconnectDelay; ; delay = min(delay*2, maxReconnectDelay) {
		// Randomness keeps peers from all returning to a restarted relay
		// at the same moment.
		wait := delay/2 + rand.N(delay/2)
		select {
		case <-c.ctx.Done():
			return nil
		case <-time.After(wait):
		}
		ctx, cancel := context.WithTimeout(c.ctx, connectTimeout)
		client, err := c.connect(ctx)
		cancel()
		if err == nil {
			if !c.setClient(client) {
				return nil
			}
			return client
		}
	}
}

// ReadFrom returns the next packet and the key of the peer that sent it.
func (c *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	c.mu.Lock()
	deadline := c.deadline
	c.mu.Unlock()
	for {
		select {
		case <-c.ctx.Done():
			return 0, nil, net.ErrClosed
		case <-deadline:
			return 0, nil, os.ErrDeadlineExceeded
		case p := <-c.recv:
			if len(p.data) > len(b) {
				continue // too large to be a QUIC packet
			}
			return copy(b, p.data), p.from, nil
		}
	}
}

// WriteTo sends a packet to a peer. Losing it is not an error: reporting one
// would make QUIC give up on the connection instead of trying again.
func (c *packetConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	to, ok := addr.(peerAddr)
	if !ok {
		return 0, fmt.Errorf("silk: unexpected address type %T", addr)
	}
	if c.ctx.Err() != nil {
		return 0, net.ErrClosed
	}
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client != nil {
		client.Send(key.PublicKey(to), b)
	}
	return len(b), nil
}

func (c *packetConn) Close() error {
	c.mu.Lock()
	c.cancel()
	client := c.client
	c.client = nil
	c.mu.Unlock()
	if client == nil {
		return nil
	}

	// Closing properly makes sure the last packets reach the relay, but an
	// unresponsive relay must not hold us up.
	done := make(chan struct{})
	go func() {
		client.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(relayCloseTimeout):
	}
	return nil
}

func (c *packetConn) LocalAddr() net.Addr { return c.local }

// SetReadDeadline applies to ReadFrom calls made after it, and wakes up one
// already waiting if the deadline it is using passes.
func (c *packetConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	select {
	case <-c.deadline: // already passed, so it needs a new channel
		c.deadline = make(chan struct{})
	default:
	}
	if t.IsZero() {
		return nil
	}
	deadline := c.deadline
	if d := time.Until(t); d > 0 {
		c.timer = time.AfterFunc(d, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.deadline == deadline {
				closeOnce(deadline)
			}
		})
	} else {
		closeOnce(deadline)
	}
	return nil
}

// closeOnce closes ch unless it is closed. The caller must hold packetConn.mu.
func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (c *packetConn) SetWriteDeadline(time.Time) error { return nil }
func (c *packetConn) SetDeadline(t time.Time) error    { return c.SetReadDeadline(t) }

// quic-go logs a warning if a connection lacks these. There is no socket
// buffer to resize here.
func (c *packetConn) SetReadBuffer(int) error  { return nil }
func (c *packetConn) SetWriteBuffer(int) error { return nil }
