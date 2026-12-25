// Package relay implements the silk relay: a server that forwards encrypted
// packets between peers, addressed by public key, when they can't reach each
// other directly.
package relay

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/key"
)

const (
	// DefaultMaxConns is the connection limit unless WithMaxConns is used.
	DefaultMaxConns = 10_000

	// DefaultRateLimit is how many bytes per second each peer may send
	// unless WithRateLimit is used.
	DefaultRateLimit = 4 << 20 // 4 MiB/s

	// StatusReplaced is the WebSocket close code a peer receives when a
	// newer connection authenticated with the same key.
	StatusReplaced websocket.StatusCode = 4001

	// handshakeTimeout is how long a new connection has to authenticate.
	handshakeTimeout = 10 * time.Second

	// writeTimeout bounds a single write to a peer. A peer that can't take
	// a frame within this time is too slow to keep.
	writeTimeout = 5 * time.Second

	// A peer that doesn't answer a ping within keepAliveTimeout is dropped.
	keepAliveInterval = 30 * time.Second
	keepAliveTimeout  = 15 * time.Second
)

// ErrBadSignature is returned when a peer's ClientAuth signature does not
// match the challenge it was sent.
var ErrBadSignature = errors.New("relay: invalid signature")

// Server is a relay. It is an http.Handler: mount it on the route peers
// connect to, for example http.Handle(relay.Path, relay.NewServer()).
type Server struct {
	log               *slog.Logger
	maxConns          int
	rateLimit         int
	keepAliveInterval time.Duration
	keepAliveTimeout  time.Duration

	// ctx ends when the server is closed, which ends every connection.
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup // one per open connection

	mu     sync.Mutex // guards the fields below
	peers  map[key.PublicKey]*peer
	conns  int // open connections, including ones still authenticating
	closed bool
}

// Option configures a Server.
type Option func(*Server)

// WithMaxConns limits how many connections may be open at once. Further ones
// get "503 Service Unavailable". It panics if n is not positive.
func WithMaxConns(n int) Option {
	if n <= 0 {
		panic("relay: max connections must be positive")
	}
	return func(s *Server) { s.maxConns = n }
}

// WithRateLimit limits how many bytes per second each peer may send. Peers
// over the limit are slowed down, not disconnected. It panics if
// bytesPerSecond is not positive.
func WithRateLimit(bytesPerSecond int) Option {
	if bytesPerSecond <= 0 {
		panic("relay: rate limit must be positive")
	}
	return func(s *Server) { s.rateLimit = bytesPerSecond }
}

// WithLogger sets where the relay logs. The default is slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(s *Server) { s.log = l }
}

// NewServer creates a relay with no connected peers.
func NewServer(opts ...Option) *Server {
	s := &Server{
		log:               slog.Default(),
		maxConns:          DefaultMaxConns,
		rateLimit:         DefaultRateLimit,
		keepAliveInterval: keepAliveInterval,
		keepAliveTimeout:  keepAliveTimeout,
		peers:             make(map[key.PublicKey]*peer),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Close disconnects every peer and waits for their connections to end. New
// connections are refused from then on. http.Server.Shutdown does not do
// this, because it ignores WebSocket connections.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	peers := make([]*peer, 0, len(s.peers))
	for _, p := range s.peers {
		peers = append(peers, p)
	}
	s.mu.Unlock()

	// Say goodbye to everyone at the same time: one unresponsive peer can
	// take several seconds.
	var closing sync.WaitGroup
	for _, p := range peers {
		closing.Go(func() {
			p.conn.Close(websocket.StatusGoingAway, "relay shutting down")
		})
	}
	closing.Wait()

	s.cancel()
	s.wg.Wait()
	return nil
}

// ServeHTTP handles one peer: it upgrades the request to a WebSocket,
// authenticates the peer, and forwards its packets until it disconnects.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.acquire() {
		http.Error(w, "relay unavailable", http.StatusServiceUnavailable)
		return
	}
	defer s.release()

	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept already wrote the HTTP error response.
	}
	defer ws.CloseNow()
	ws.SetReadLimit(proto.MaxFrameSize)

	// End this connection when either the request or the server ends.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()

	pk, err := s.handshake(ctx, ws)
	if err != nil {
		s.log.Debug("handshake failed", "err", err)
		ws.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}

	err = s.run(ctx, pk, ws)
	s.log.Info("peer disconnected", "peer", pk, "reason", err)
}

// acquire reserves a connection slot, or reports false if there is none.
func (s *Server) acquire() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.conns >= s.maxConns {
		return false
	}
	s.conns++
	s.wg.Add(1)
	return true
}

func (s *Server) release() {
	s.mu.Lock()
	s.conns--
	s.mu.Unlock()
	s.wg.Done()
}

// run serves an authenticated peer until its connection ends, and returns
// why it ended.
func (s *Server) run(ctx context.Context, pk key.PublicKey, ws *websocket.Conn) error {
	// The burst must fit the largest frame, or it could never be sent.
	burst := max(s.rateLimit, proto.MaxFrameSize+frameOverhead)
	p := newPeer(ws, rate.NewLimiter(rate.Limit(s.rateLimit), burst))

	// The order here matters. Queueing ServerAuthOK before registering makes
	// it the first frame the peer receives. Registering before the write
	// loop starts means the peer is already reachable when it reads it.
	if _, err := p.enqueue(proto.ServerAuthOK{}); err != nil {
		return err
	}
	if !s.register(pk, p) {
		ws.Close(websocket.StatusGoingAway, "relay shutting down")
		return errors.New("relay is closed")
	}
	defer s.unregister(pk, p)
	s.log.Info("peer connected", "peer", pk)

	// Three loops share the connection. The first to fail stops the others
	// and its error is the reason the connection ended.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var loops sync.WaitGroup
	loops.Go(func() { cancel(p.writeLoop(ctx)) })
	loops.Go(func() { cancel(p.keepAlive(ctx, s.keepAliveInterval, s.keepAliveTimeout)) })
	cancel(s.serve(ctx, pk, p))
	loops.Wait()
	return context.Cause(ctx)
}

// handshake sends a challenge and checks that the peer signed it with the
// secret key matching the public key it claims. It returns that key.
func (s *Server) handshake(ctx context.Context, conn *websocket.Conn) (key.PublicKey, error) {
	// A peer that never answers must not hold the connection open forever.
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()

	// A fresh random nonce per connection, so a recorded ClientAuth from an
	// earlier connection is useless.
	var nonce [proto.NonceSize]byte
	rand.Read(nonce[:])

	challenge := proto.ServerChallenge{Version: proto.Version, Nonce: nonce}
	if err := writeFrame(ctx, conn, challenge); err != nil {
		return key.PublicKey{}, fmt.Errorf("send challenge: %w", err)
	}

	frame, _, err := readFrame(ctx, conn)
	if err != nil {
		return key.PublicKey{}, fmt.Errorf("read auth: %w", err)
	}

	auth, ok := frame.(proto.ClientAuth)
	if !ok {
		return key.PublicKey{}, fmt.Errorf("expected ClientAuth, got frame type 0x%02x", byte(frame.Type()))
	}

	// Verify against our own nonce, never anything sent by the peer.
	if !auth.Key.Verify(proto.AuthMessage(nonce), auth.Signature[:]) {
		return key.PublicKey{}, ErrBadSignature
	}

	return auth.Key, nil
}

// serve reads frames from one authenticated peer and acts on them until the
// connection ends.
func (s *Server) serve(ctx context.Context, pk key.PublicKey, p *peer) error {
	for {
		frame, err := p.read(ctx)
		if err != nil {
			return err
		}

		// Frames that don't fit in a queue are dropped (see enqueue).
		switch f := frame.(type) {
		case proto.Ping:
			if _, err := p.enqueue(proto.Pong{Data: f.Data}); err != nil {
				return err
			}

		case proto.SendPacket:
			dst, ok := s.lookup(f.Dst)
			if !ok {
				if _, err := p.enqueue(proto.PeerGone{Key: f.Dst}); err != nil {
					return err
				}
				continue
			}

			// Src is the key this connection authenticated with, never
			// something the sender claims. That is what stops spoofing.
			if _, err := dst.enqueue(proto.RecvPacket{Src: pk, Payload: f.Payload}); err != nil {
				return err
			}

		default:
			return fmt.Errorf("unexpected frame type 0x%02x from peer", byte(frame.Type()))
		}
	}
}

// register adds a peer, disconnecting any older connection with the same
// key. It reports false if the server is closed.
func (s *Server) register(pk key.PublicKey, p *peer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if old := s.peers[pk]; old != nil {
		// Close waits for the other side to answer, so it can't run here.
		go old.conn.Close(StatusReplaced, "replaced by a newer connection")
	}
	s.peers[pk] = p
	return true
}

// unregister removes a peer, but only if the entry still belongs to this
// connection. If the peer reconnected, a newer connection already replaced
// it, and deleting it here would make the peer unreachable.
func (s *Server) unregister(pk key.PublicKey, p *peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peers[pk] == p {
		delete(s.peers, pk)
	}
}

// lookup returns a registered peer.
func (s *Server) lookup(pk key.PublicKey) (*peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[pk]
	return p, ok
}

// readFrame reads one binary WebSocket message and decodes it. It also
// returns the message's size in bytes.
func readFrame(ctx context.Context, conn *websocket.Conn) (proto.Frame, int, error) {
	typ, msg, err := conn.Read(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("read frame: %w", err)
	}
	if typ != websocket.MessageBinary {
		return nil, 0, fmt.Errorf("expected binary message, got %v", typ)
	}
	frame, err := proto.Decode(msg)
	if err != nil {
		return nil, 0, fmt.Errorf("decode frame: %w", err)
	}
	return frame, len(msg), nil
}

// writeFrame encodes f and sends it as one binary WebSocket message. It is
// only for the handshake: registered peers are written to by their writeLoop.
func writeFrame(ctx context.Context, conn *websocket.Conn, f proto.Frame) error {
	data, err := proto.Encode(f)
	if err != nil {
		return fmt.Errorf("encode frame: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, data); err != nil {
		return fmt.Errorf("write frame: %w", err)
	}
	return nil
}
