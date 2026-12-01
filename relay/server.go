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

var ErrBadSignature = errors.New("relay: invalid signature")

type Server struct {
	mu    sync.Mutex
	peers map[key.PublicKey]*websocket.Conn
}

func NewServer() *Server {
	return &Server{
		peers: make(map[key.PublicKey]*websocket.Conn),
	}
}

func (s *Server) register(pk key.PublicKey, conn *websocket.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers[pk] = conn
}

func (s *Server) unregister(pk key.PublicKey, conn *websocket.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Only remove the entry if it still belongs to this connection. If the
	// peer reconnected, a newer connection already replaced it, and deleting
	// it here would make the peer unreachable.
	if s.peers[pk] == conn {
		delete(s.peers, pk)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(proto.MaxFrameSize)
	pk, err := s.handshake(r.Context(), ws)
	if err != nil {
		log.Printf("handshake failed: %v", err)
		ws.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}
	log.Printf("peer %v connected", pk)

	s.register(pk, ws)
	defer s.unregister(pk, ws)

	err = s.serve(r.Context(), pk, ws)
	log.Printf("peer %v disconnected: %v", pk, err)
}

// handshake sends the server challenge and authenticate the peer based on their provided key
func (s *Server) handshake(ctx context.Context, conn *websocket.Conn) (key.PublicKey, error) {
	// puts a timeout on the context to avoid listening forever
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var nonce [proto.NonceSize]byte

	rand.Read(nonce[:])

	// challenge frame (first)
	challenge := proto.ServerChallenge{
		Version: proto.Version,
		Nonce:   nonce,
	}

	encodedChallenge, err := proto.Encode(challenge)
	if err != nil {
		return key.PublicKey{}, fmt.Errorf("encode challenge: %w", err)
	}

	// writing the frame
	if err := conn.Write(ctx, websocket.MessageBinary, encodedChallenge); err != nil {
		return key.PublicKey{}, fmt.Errorf("send challenge: %w", err)
	}

	// listen for the client response
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return key.PublicKey{}, fmt.Errorf("conn read: %w", err)
	}

	if typ != websocket.MessageBinary {
		return key.PublicKey{}, fmt.Errorf("invalid websocket message format: expected binary, got: %v", typ)
	}

	frame, err := proto.Decode(data)
	if err != nil {
		return key.PublicKey{}, fmt.Errorf("decoding: %w", err)
	}

	auth, ok := frame.(proto.ClientAuth)
	if !ok {
		return key.PublicKey{}, fmt.Errorf("expected ClientAuth, got: %v", frame.Type())
	}

	// verifies the received signature
	verified := auth.Key.Verify(proto.AuthMessage(nonce), auth.Signature[:])
	if !verified {
		return key.PublicKey{}, ErrBadSignature
	}

	authOk, err := proto.Encode(proto.ServerAuthOK{})
	if err != nil {
		return key.PublicKey{}, fmt.Errorf("auth failed: %w", err)
	}

	if err := conn.Write(ctx, websocket.MessageBinary, authOk); err != nil {
		return key.PublicKey{}, fmt.Errorf("send auth ok: %w", err)
	}

	return auth.Key, nil
}

// connection after the authentication
// here goes the loop that handles packets for each peer
func (s *Server) serve(ctx context.Context, pk key.PublicKey, conn *websocket.Conn) error {
	for {
		frame, err := readFrame(ctx, conn)
		if err != nil {
			return err
		}

		// f is the frame itself (protocol.go)
		switch f := frame.(type) {
		case proto.Ping:
			pong := proto.Pong{Data: f.Data}
			if err := writeFrame(ctx, conn, pong); err != nil {
				return fmt.Errorf("pong: %w", err)
			}

		case proto.SendPacket:
			dst, ok := s.lookup(f.Dst)
			// if cannot find the peer
			if !ok {
				// peer gone
				gone := proto.PeerGone{Key: f.Dst}
				if err := writeFrame(ctx, conn, gone); err != nil {
					// we are gone
					return fmt.Errorf("we are gone: %w", err)
				}
				continue
			}
			out := proto.RecvPacket{Src: pk, Payload: f.Payload}
			if err := writeFrame(ctx, dst, out); err != nil {
				log.Printf("deliver to %v: %v", f.Dst, err)
			}

		default:
			return fmt.Errorf("unexpected frame from peer: %v", frame.Type())
		}
	}
}

// lookup returns the *websocket.Conn for a given public key
func (s *Server) lookup(pk key.PublicKey) (*websocket.Conn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	conn, ok := s.peers[pk]
	return conn, ok
}

func readFrame(ctx context.Context, conn *websocket.Conn) (proto.Frame, error) {
	typ, msg, err := conn.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read frame: %w", err)
	}
	if typ != websocket.MessageBinary {
		return nil, fmt.Errorf("expected MessageBinary, got: %v", typ)
	}
	decoded, err := proto.Decode(msg)
	if err != nil {
		return nil, fmt.Errorf("decoded frame: %w", err)
	}
	return decoded, nil
}

func writeFrame(ctx context.Context, conn *websocket.Conn, f proto.Frame) error {
	encoded, err := proto.Encode(f)
	if err != nil {
		return fmt.Errorf("encoding: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, encoded); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
