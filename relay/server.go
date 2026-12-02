package relay

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/key"
)

const (
	// handshakeTimeout is how long a new connection has to authenticate.
	handshakeTimeout = 10 * time.Second

	// writeTimeout bounds a single write to a peer. A peer that can't take
	// a frame within this time is too slow to keep, and the failed write
	// closes its connection instead of stalling the sender.
	writeTimeout = 5 * time.Second
)

// ErrBadSignature is returned when a peer's ClientAuth signature does not
// match the challenge it was sent.
var ErrBadSignature = errors.New("relay: invalid signature")

// Server is a relay. It is an http.Handler: mount it on the route peers
// connect to, for example http.Handle("/relay", relay.NewServer()).
type Server struct {
	mu    sync.Mutex
	peers map[key.PublicKey]*peer
}

// peer is one authenticated connection.
//
// Several goroutines may write to the same peer at once: its own serve loop
// (Pong, PeerGone) and the serve loops of everyone sending it packets.
// writeMu makes those writes happen one at a time.
type peer struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
}

// send writes one frame to the peer, waiting for any write in progress.
func (p *peer) send(ctx context.Context, f proto.Frame) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return writeFrame(ctx, p.conn, f)
}

// NewServer creates a relay with no connected peers.
func NewServer() *Server {
	return &Server{
		peers: make(map[key.PublicKey]*peer),
	}
}

// ServeHTTP handles one peer: it upgrades the request to a WebSocket,
// authenticates the peer, and forwards its packets until it disconnects.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept already wrote the HTTP error response.
	}
	defer ws.CloseNow()
	ws.SetReadLimit(proto.MaxFrameSize)

	ctx := r.Context()

	pk, err := s.handshake(ctx, ws)
	if err != nil {
		log.Printf("handshake failed: %v", err)
		ws.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}

	p := &peer{conn: ws}
	if err := s.registerAndConfirm(ctx, pk, p); err != nil {
		log.Printf("confirm auth to %v: %v", pk, err)
		return
	}
	defer s.unregister(pk, p)
	log.Printf("peer %v connected", pk)

	err = s.serve(ctx, pk, p)
	log.Printf("peer %v disconnected: %v", pk, err)
}

// registerAndConfirm adds the peer to the map and sends it ServerAuthOK.
//
// Both steps happen while holding the peer's write lock. Registering first
// means the peer is reachable from the moment it learns it is authenticated.
// Holding the lock means anyone delivering a packet to it in the meantime
// waits, so ServerAuthOK is always the first frame the peer receives.
func (s *Server) registerAndConfirm(ctx context.Context, pk key.PublicKey, p *peer) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	s.register(pk, p)

	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := writeFrame(ctx, p.conn, proto.ServerAuthOK{}); err != nil {
		s.unregister(pk, p)
		return err
	}
	return nil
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

	frame, err := readFrame(ctx, conn)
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
// connection ends. It runs in that peer's own goroutine.
func (s *Server) serve(ctx context.Context, pk key.PublicKey, p *peer) error {
	for {
		frame, err := readFrame(ctx, p.conn)
		if err != nil {
			return err
		}

		switch f := frame.(type) {
		case proto.Ping:
			if err := p.send(ctx, proto.Pong{Data: f.Data}); err != nil {
				return fmt.Errorf("send pong: %w", err)
			}

		case proto.SendPacket:
			dst, ok := s.lookup(f.Dst)
			if !ok {
				if err := p.send(ctx, proto.PeerGone{Key: f.Dst}); err != nil {
					return fmt.Errorf("send peer gone: %w", err)
				}
				continue
			}

			// Src is the key this connection authenticated with, never
			// something the sender claims. That is what stops spoofing.
			out := proto.RecvPacket{Src: pk, Payload: f.Payload}

			// A failed delivery is the destination's problem, not the
			// sender's: log it and keep serving the sender.
			if err := dst.send(ctx, out); err != nil {
				log.Printf("deliver %v -> %v: %v", pk, f.Dst, err)
			}

		default:
			return fmt.Errorf("unexpected frame type 0x%02x from peer", byte(frame.Type()))
		}
	}
}

// register adds a peer, replacing any older connection with the same key.
func (s *Server) register(pk key.PublicKey, p *peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers[pk] = p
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

// lookup returns a registered peer. The map lock is held only for the
// lookup itself, never while writing to the peer, so a slow peer cannot
// stall the whole relay.
func (s *Server) lookup(pk key.PublicKey) (*peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[pk]
	return p, ok
}

// readFrame reads one binary WebSocket message and decodes it.
func readFrame(ctx context.Context, conn *websocket.Conn) (proto.Frame, error) {
	typ, msg, err := conn.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read frame: %w", err)
	}
	if typ != websocket.MessageBinary {
		return nil, fmt.Errorf("expected binary message, got %v", typ)
	}
	frame, err := proto.Decode(msg)
	if err != nil {
		return nil, fmt.Errorf("decode frame: %w", err)
	}
	return frame, nil
}

// writeFrame encodes f and sends it as one binary WebSocket message.
// Callers writing to a registered peer must go through peer.send instead,
// so writes to the same connection never overlap.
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
