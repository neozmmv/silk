package silk

import (
	"context"
	"net"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/neozmmv/silk/key"
)

// Listener accepts connections for one protocol.
type Listener struct {
	endpoint *Endpoint
	protocol string
	backlog  chan *Conn
	done     chan struct{}
	owned    bool // close the endpoint along with the listener
}

// Accept waits for the next connection. Anyone who knows this peer's key can
// connect: use Conn.RemoteKey to decide who to talk to. After the listener is
// closed, the error matches net.ErrClosed.
func (l *Listener) Accept(ctx context.Context) (*Conn, error) {
	select {
	case <-l.done: // checked first: select picks randomly when both are ready
		return nil, l.closedError()
	default:
	}
	for {
		select {
		case c := <-l.backlog:
			if c.quic.Context().Err() != nil {
				continue // already over: the dialer found a faster path
			}
			return c, nil
		case <-l.done:
			return nil, l.closedError()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (l *Listener) closedError() error {
	l.endpoint.mu.Lock()
	defer l.endpoint.mu.Unlock()
	if l.endpoint.closed != nil {
		return l.endpoint.closed
	}
	return net.ErrClosed
}

// Key returns the public key that peers must dial.
func (l *Listener) Key() key.PublicKey { return l.endpoint.Key() }

// Close stops accepting. Connections already accepted stay open, unless the
// listener came from the package-level Listen.
func (l *Listener) Close() error {
	e := l.endpoint
	e.mu.Lock()
	if e.listeners[l.protocol] == l {
		delete(e.listeners, l.protocol)
		close(l.done)
	}
	e.mu.Unlock()

	// Nothing can be added to the backlog anymore, so refuse what's left.
	for {
		select {
		case c := <-l.backlog:
			c.quic.CloseWithError(codeRefused, "refused")
			continue
		default:
		}
		break
	}
	if l.owned {
		return e.Close()
	}
	return nil
}

// Conn is an encrypted connection to one peer. Data is exchanged over
// streams: open as many as needed, they don't slow each other down.
type Conn struct {
	quic     *quic.Conn
	packets  *packetConn
	local    key.PublicKey
	remote   key.PublicKey
	protocol string
	owned    *Endpoint // closed along with the connection, if set
}

// RemoteKey returns the other peer's public key, which it proved it owns.
func (c *Conn) RemoteKey() key.PublicKey { return c.remote }

// Protocol returns the protocol both sides agreed on.
func (c *Conn) Protocol() string { return c.protocol }

// Direct reports whether data currently goes straight to the peer instead of
// through a relay. This can change at any time: connections usually start on
// a relay and move to a direct path some moments later, if there is one. They
// go back to the relay if that path stops working.
func (c *Conn) Direct() bool {
	addr, relayed := c.quic.RemoteAddr().(peerAddr)
	return !relayed || c.packets.isDirect(addr)
}

// Context ends when the connection does, whichever side closed it.
func (c *Conn) Context() context.Context { return c.quic.Context() }

// OpenStream opens a stream. The other side only notices it, and returns
// from AcceptStream, once something is written to it.
func (c *Conn) OpenStream(ctx context.Context) (*Stream, error) {
	s, err := c.quic.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	return &Stream{s, c}, nil
}

// AcceptStream waits for the other side to open a stream. After the
// connection is closed by either side, the error matches net.ErrClosed.
func (c *Conn) AcceptStream(ctx context.Context) (*Stream, error) {
	s, err := c.quic.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	return &Stream{s, c}, nil
}

// Close ends the connection immediately. Data the other side has not
// received yet is lost, so the side that reads last should be the one to
// close, once it has everything it expects.
func (c *Conn) Close() error {
	err := c.quic.CloseWithError(codeOK, "")
	if c.owned != nil {
		c.owned.Close()
	}
	return err
}

// Stream is a reliable, ordered stream of bytes in both directions. It is a
// net.Conn, so it works with anything that uses one.
type Stream struct {
	quic *quic.Stream
	conn *Conn
}

var _ net.Conn = (*Stream)(nil)

// Read returns io.EOF once the other side finished writing.
func (s *Stream) Read(b []byte) (int, error) { return s.quic.Read(b) }

// Write sends data, waiting if the other side is reading too slowly.
func (s *Stream) Write(b []byte) (int, error) { return s.quic.Write(b) }

// CloseWrite tells the other side there is no more data, so it reads io.EOF.
// Reading still works. It must not be called at the same time as Write.
func (s *Stream) CloseWrite() error { return s.quic.Close() }

// Close finishes writing, as CloseWrite does, and stops reading. Data already
// written is still delivered while the connection stays open.
func (s *Stream) Close() error {
	s.quic.CancelRead(0)
	return s.quic.Close()
}

// LocalAddr returns this peer's public key as an address.
func (s *Stream) LocalAddr() net.Addr { return peerAddr{key: s.conn.local} }

// RemoteAddr returns the other peer's public key as an address.
func (s *Stream) RemoteAddr() net.Addr { return peerAddr{key: s.conn.remote} }

func (s *Stream) SetDeadline(t time.Time) error      { return s.quic.SetDeadline(t) }
func (s *Stream) SetReadDeadline(t time.Time) error  { return s.quic.SetReadDeadline(t) }
func (s *Stream) SetWriteDeadline(t time.Time) error { return s.quic.SetWriteDeadline(t) }
