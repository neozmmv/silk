package silk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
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

	// linkIdleTimeout is how long an unused link stays open.
	linkIdleTimeout = 10 * time.Second
)

// peerAddr is the address of a peer: its key on some relay. Two paths to the
// same peer through different relays are different addresses.
//
// The key is only a routing address. TLS decides who a peer really is.
type peerAddr struct {
	key   key.PublicKey
	relay string // canonical URL, empty if it doesn't matter
}

func (peerAddr) Network() string { return "silk" }

func (a peerAddr) String() string {
	if a.relay == "" {
		return a.key.String()
	}
	return a.key.String() + "@" + a.relay
}

type packet struct {
	from peerAddr
	data []byte
}

// packetConn makes relays look like a UDP socket whose addresses are public
// keys, which is all QUIC needs. QUIC doesn't know how packets travel, so
// they can move to a direct path (see udpPaths) without it noticing.
//
// As with UDP, packets can get lost: while a relay is unreachable they are
// dropped, and QUIC resends them once the link has reconnected.
type packetConn struct {
	local     key.Key
	transport http.RoundTripper
	log       *slog.Logger
	onGone    func(peerAddr) // a packet could not be delivered
	onFatal   func(error)    // a home relay can't be used anymore

	online     chan struct{} // closed once any home relay was reached
	onlineOnce sync.Once

	recv   chan packet
	ctx    context.Context // ends when closed
	cancel context.CancelFunc

	mu       sync.Mutex
	udp      *udpPaths        // opened when first needed
	links    map[string]*link // by canonical relay URL
	deadline chan struct{}    // closed when the read deadline passes
	timer    *time.Timer
}

// link is a connection to one relay, which reconnects when lost.
//
// Home relays are our own. We stay connected to all of them, so that other
// peers can reach us by our public key on any, and losing one changes
// nothing. Links to any other relay exist only while something uses them.
type link struct {
	url  string
	home bool
	key  key.Key // what we authenticate with

	ready chan struct{} // closed once the first attempt to connect ends
	err   error         // why it failed; read only after ready

	ctx    context.Context // ends when the link is no longer needed
	cancel context.CancelFunc

	// Guarded by packetConn.mu.
	client *relay.Client // nil while disconnected
	users  int
	idle   *time.Timer
}

func newPacketConn(local key.Key, transport http.RoundTripper, log *slog.Logger, onGone func(peerAddr), onFatal func(error)) *packetConn {
	c := &packetConn{
		local:     local,
		transport: transport,
		log:       log,
		online:    make(chan struct{}),
		onGone:    onGone,
		onFatal:   onFatal,
		recv:      make(chan packet, 256),
		links:     make(map[string]*link),
		deadline:  make(chan struct{}),
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	return c
}

// addHome starts staying connected to a home relay.
func (c *packetConn) addHome(url string) *link {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.newLink(url, c.local, true)
}

// newLink adds a link and starts connecting it. The caller must hold c.mu.
func (c *packetConn) newLink(url string, k key.Key, home bool) *link {
	l := &link{url: url, home: home, key: k, ready: make(chan struct{})}
	l.ctx, l.cancel = context.WithCancel(c.ctx)
	c.links[url] = l
	go c.run(l)
	return l
}

// waitHome waits until one of the home links works, or all of them failed.
func (c *packetConn) waitHome(ctx context.Context, links []*link) error {
	var errs []error
	for _, l := range links {
		select {
		case <-c.online:
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-l.ready:
			if l.err == nil {
				return nil
			}
			errs = append(errs, l.err)
		}
	}
	return errors.Join(errs...)
}

// acquire makes sure there is a link to a relay, connecting if needed. The
// caller must call release, once, when it no longer needs the link.
func (c *packetConn) acquire(ctx context.Context, url string) (release func(), err error) {
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return nil, net.ErrClosed
	}
	l := c.links[url]
	if l == nil {
		// Never use our real key on a relay chosen by someone else. It
		// could pass our login on to our home relay and take our place
		// there. A random key is worthless to it, and tells it nothing.
		k, err := key.Generate()
		if err != nil {
			c.mu.Unlock()
			return nil, err
		}
		l = c.newLink(url, k, false)
	}
	l.users++
	if l.idle != nil {
		l.idle.Stop()
		l.idle = nil
	}
	c.mu.Unlock()

	select {
	case <-l.ready:
		if l.err != nil && !l.home {
			return nil, l.err // run already discarded the link
		}
		return func() { c.release(l) }, nil
	case <-ctx.Done():
		c.release(l)
		return nil, context.Cause(ctx)
	}
}

// release ends one use of a link. An unused link stays open a little longer,
// so that final packets get through and it can be reused.
func (c *packetConn) release(l *link) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.links[l.url] != l {
		return // already discarded, and maybe replaced by a new link
	}
	if l.users--; l.users > 0 || l.home {
		return
	}
	l.idle = time.AfterFunc(linkIdleTimeout, func() {
		c.mu.Lock()
		if c.links[l.url] != l || l.users > 0 {
			c.mu.Unlock()
			return
		}
		client := c.drop(l)
		c.mu.Unlock()
		if client != nil {
			client.Close()
		}
	})
}

// drop forgets a link and returns its client, which the caller must close
// after unlocking c.mu.
func (c *packetConn) drop(l *link) *relay.Client {
	delete(c.links, l.url)
	l.cancel()
	client := l.client
	l.client = nil
	return client
}

// setClient reports false, and closes the client, if the link has ended.
func (c *packetConn) setClient(l *link, client *relay.Client) bool {
	c.mu.Lock()
	ended := l.ctx.Err() != nil
	if !ended {
		l.client = client
		if client != nil && l.home {
			c.onlineOnce.Do(func() { close(c.online) })
		}
	}
	c.mu.Unlock()
	if ended && client != nil {
		client.Close()
	}
	return !ended
}

func (c *packetConn) connect(l *link) (*relay.Client, error) {
	ctx, cancel := context.WithTimeout(l.ctx, connectTimeout)
	defer cancel()
	return relay.Connect(ctx, l.url, l.key, c.transport)
}

// run connects a link and receives its packets until it ends, reconnecting
// when needed. If the first attempt fails, only home links keep trying.
func (c *packetConn) run(l *link) {
	client, err := c.connect(l)
	if err == nil && !c.setClient(l, client) {
		err = net.ErrClosed
	}
	if err != nil && (!l.home || l.ctx.Err() != nil) {
		c.mu.Lock()
		if c.links[l.url] == l {
			c.drop(l)
		}
		c.mu.Unlock()
		l.err = err
		close(l.ready)
		return
	}
	l.err = err
	close(l.ready)
	if err != nil {
		c.log.Warn("silk: can't connect to relay, will keep trying", "relay", l.url, "err", err)
		if client = c.reconnect(l); client == nil {
			return
		}
	}

	for {
		err := c.receive(l, client)
		c.setClient(l, nil)
		if l.ctx.Err() != nil {
			return
		}
		client.Close()
		if l.home && errors.Is(err, relay.ErrReplaced) {
			// Reconnecting would replace the other endpoint, which would
			// then replace this one, forever.
			c.onFatal(err)
			return
		}
		if client = c.reconnect(l); client == nil {
			return
		}
	}
}

func (c *packetConn) receive(l *link, client *relay.Client) error {
	for {
		m, err := client.Recv()
		if err != nil {
			return err
		}
		from := peerAddr{m.Peer, l.url}
		if m.Gone {
			c.onGone(from)
			continue
		}
		select {
		case c.recv <- packet{from, m.Payload}:
		case <-l.ctx.Done():
			return l.ctx.Err()
		}
	}
}

// reconnect retries, waiting longer each time, until the link ends. It then
// returns nil.
func (c *packetConn) reconnect(l *link) *relay.Client {
	for delay := minReconnectDelay; ; delay = min(delay*2, maxReconnectDelay) {
		// Randomness keeps peers from all returning to a restarted relay
		// at the same moment.
		wait := delay/2 + rand.N(delay/2)
		select {
		case <-l.ctx.Done():
			return nil
		case <-time.After(wait):
		}
		client, err := c.connect(l)
		if err == nil {
			if !c.setClient(l, client) {
				return nil
			}
			return client
		}
	}
}

// openUDP returns the socket for direct paths.
func (c *packetConn) openUDP() (*udpPaths, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if c.udp == nil {
		udp, err := newUDPPaths(func(p packet) {
			select {
			case c.recv <- p:
			case <-c.ctx.Done():
			}
		})
		if err != nil {
			return nil, err
		}
		c.udp = udp
	}
	return c.udp, nil
}

// isDirect reports whether packets to a peer currently avoid the relay.
func (c *packetConn) isDirect(to peerAddr) bool {
	c.mu.Lock()
	udp := c.udp
	c.mu.Unlock()
	if udp == nil {
		return false
	}
	_, ok := udp.path(to)
	return ok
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
	udp := c.udp
	var client *relay.Client
	if l := c.links[to.relay]; l != nil {
		client = l.client
	}
	c.mu.Unlock()
	if udp != nil && udp.send(b, to) {
		return len(b), nil
	}
	if client != nil {
		client.Send(to.key, b)
	}
	return len(b), nil
}

func (c *packetConn) Close() error {
	c.mu.Lock()
	c.cancel()
	if c.udp != nil {
		c.udp.close()
	}
	var clients []*relay.Client
	for _, l := range c.links {
		if l.idle != nil {
			l.idle.Stop()
		}
		if client := c.drop(l); client != nil {
			clients = append(clients, client)
		}
	}
	c.mu.Unlock()

	// Closing properly makes sure the last packets reach the relays, but an
	// unresponsive one must not hold us up.
	done := make(chan struct{})
	go func() {
		var closing sync.WaitGroup
		for _, client := range clients {
			closing.Go(func() { client.Close() })
		}
		closing.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(relayCloseTimeout):
	}
	return nil
}

func (c *packetConn) LocalAddr() net.Addr { return peerAddr{key: c.local.Public()} }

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
