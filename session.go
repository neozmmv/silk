package silk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/neozmmv/silk/key"
)

// SessionListener accepts sessions for one protocol. See
// Endpoint.ListenSession.
type SessionListener struct {
	endpoint *Endpoint
	alpn     string
	backlog  chan *Session
	done     chan struct{}
}

// Accept waits for the next session. Without [WithAuthorize], anyone who knows
// this peer's key can connect. Use [Session.RemoteKey] to see who it is. After
// the listener is closed, the error matches net.ErrClosed.
func (l *SessionListener) Accept(ctx context.Context) (*Session, error) {
	select {
	case <-l.done: // checked first: select picks randomly when both are ready
		return nil, l.closedError()
	default:
	}
	for {
		select {
		case s := <-l.backlog:
			if s.quic.Context().Err() != nil {
				continue // already over: the dialer found a faster path
			}
			return s, nil
		case <-l.done:
			return nil, l.closedError()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (l *SessionListener) closedError() error {
	l.endpoint.mu.Lock()
	defer l.endpoint.mu.Unlock()
	if l.endpoint.closed != nil {
		return l.endpoint.closed
	}
	return net.ErrClosed
}

// Key returns the public key that peers must dial.
func (l *SessionListener) Key() key.PublicKey { return l.endpoint.Key() }

// Close stops accepting. Sessions already accepted stay open.
func (l *SessionListener) Close() error {
	e := l.endpoint
	e.mu.Lock()
	if e.listeners[l.alpn] == l {
		delete(e.listeners, l.alpn)
		close(l.done)
	}
	e.mu.Unlock()

	// Nothing can be added to the backlog anymore, so refuse what's left.
	for {
		select {
		case s := <-l.backlog:
			s.refuse()
		default:
			return nil
		}
	}
}

// Session is an encrypted connection to one peer that can carry many streams.
// Open as many as needed, they don't slow each other down.
//
// Most programs don't need sessions: a Conn is simpler, and is a net.Conn.
//
// A dialed session may still be refused by the peer, see [WithAuthorize]. Its
// methods and those of its streams then fail with [ErrUnauthorized]. Writing
// isn't enough to find out, because it can work before the refusal arrives. A
// program that only writes should finish with [Stream.CloseWrite], and read an
// answer from the other side before it closes the session.
type Session struct {
	quic     *quic.Conn
	packets  *packetConn
	local    key.PublicKey
	remote   key.PublicKey
	protocol string
	confirms bool // the listener confirms every Conn
}

// isUnauthorized reports whether an error means that the peer closed the
// connection because it doesn't allow our key.
func isUnauthorized(err error) bool {
	app, ok := errors.AsType[*quic.ApplicationError](err)
	return ok && app.Remote && app.ErrorCode == codeUnauthorized
}

// refusal returns an error that matches ErrUnauthorized if the peer ended the
// session for that reason, or else nil.
func (s *Session) refusal() error {
	if err := context.Cause(s.quic.Context()); isUnauthorized(err) {
		return fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	return nil
}

// explain makes an error of the session or its streams match ErrUnauthorized if
// that is why it happened. QUIC gives other errors for some methods, or none.
func (s *Session) explain(err error) error {
	switch {
	case err == nil || err == io.EOF || errors.Is(err, ErrUnauthorized):
		return err
	case isUnauthorized(err): // may come before the context ends
		return fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	if refusal := s.refusal(); refusal != nil {
		return refusal
	}
	return err
}

// orRefusal is for methods where QUIC reports no error after the session ended.
func (s *Session) orRefusal(err error) error {
	if refusal := s.refusal(); refusal != nil {
		return refusal
	}
	return err
}

// RemoteKey returns the other peer's public key, which it proved it owns.
func (s *Session) RemoteKey() key.PublicKey { return s.remote }

// Protocol returns the protocol both sides agreed on.
func (s *Session) Protocol() string { return s.protocol }

// Direct reports whether data currently goes straight to the peer instead of
// through a relay. This can change at any time: connections usually start on
// a relay and move to a direct path some moments later, if there is one. They
// go back to the relay if that path stops working.
func (s *Session) Direct() bool {
	addr, relayed := s.quic.RemoteAddr().(peerAddr)
	return !relayed || s.packets.isDirect(addr)
}

// Context ends when the session does, whichever side closed it.
func (s *Session) Context() context.Context { return s.quic.Context() }

// OpenStream opens a stream. The other side only notices it, and returns
// from AcceptStream, once something is written to it.
func (s *Session) OpenStream(ctx context.Context) (*Stream, error) {
	qs, err := s.quic.OpenStreamSync(ctx)
	if err != nil {
		return nil, s.explain(err)
	}
	return &Stream{qs, s}, nil
}

// AcceptStream waits for the other side to open a stream. After the session
// is closed by either side, the error matches net.ErrClosed. If the peer refused
// this endpoint, it also matches [ErrUnauthorized], so check for that first.
func (s *Session) AcceptStream(ctx context.Context) (*Stream, error) {
	qs, err := s.quic.AcceptStream(ctx)
	if err != nil {
		return nil, s.explain(err)
	}
	return &Stream{qs, s}, nil
}

// Close ends the session immediately. Unlike Conn.Close, it doesn't wait:
// data the other side has not read yet is lost. So the side that reads last
// should be the one to close, once it has everything it expects.
//
// It always returns nil, even if the peer refused this endpoint.
func (s *Session) Close() error { return s.quic.CloseWithError(codeOK, "") }

func (s *Session) refuse() { s.quic.CloseWithError(codeRefused, "refused") }

// Stream is one of the streams of a Session: reliable, ordered bytes in both
// directions. It is a net.Conn, so it works with anything that uses one.
type Stream struct {
	quic    *quic.Stream
	session *Session
}

var _ net.Conn = (*Stream)(nil)

// Read returns io.EOF once the other side finished writing.
func (s *Stream) Read(b []byte) (int, error) {
	n, err := s.quic.Read(b)
	return n, s.session.explain(err)
}

// Write sends data, waiting if the other side is reading too slowly. Success
// doesn't mean that the other side got it, or that it accepted the session.
func (s *Stream) Write(b []byte) (int, error) {
	n, err := s.quic.Write(b)
	return n, s.session.explain(err)
}

// CloseWrite tells the other side there is no more data, so it reads io.EOF.
// Reading still works. It must not be called at the same time as Write.
func (s *Stream) CloseWrite() error { return s.session.orRefusal(s.quic.Close()) }

// Close finishes writing, as CloseWrite does, and stops reading. Data already
// written is still delivered while the session stays open.
func (s *Stream) Close() error {
	s.quic.CancelRead(0)
	return s.CloseWrite()
}

// LocalAddr returns this peer's public key as an address.
func (s *Stream) LocalAddr() net.Addr { return peerAddr{key: s.session.local} }

// RemoteAddr returns the other peer's public key as an address.
func (s *Stream) RemoteAddr() net.Addr { return peerAddr{key: s.session.remote} }

// SetDeadline limits how long reading and writing may take, like
// [Stream.SetReadDeadline] and [Stream.SetWriteDeadline] together.
func (s *Stream) SetDeadline(t time.Time) error { return s.session.orRefusal(s.quic.SetDeadline(t)) }

// SetReadDeadline sets when Read gives up, including one already waiting. The
// error then matches [os.ErrDeadlineExceeded]. Reading works again after
// setting a later time, and the zero time means no limit.
func (s *Stream) SetReadDeadline(t time.Time) error {
	return s.session.orRefusal(s.quic.SetReadDeadline(t))
}

// SetWriteDeadline sets when Write gives up, including one already waiting. The
// error then matches [os.ErrDeadlineExceeded], and part of the data may have
// been sent. Writing works again after setting a later time, and the zero time
// means no limit.
func (s *Stream) SetWriteDeadline(t time.Time) error {
	return s.session.orRefusal(s.quic.SetWriteDeadline(t))
}
