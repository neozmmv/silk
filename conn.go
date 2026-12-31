package silk

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/neozmmv/silk/key"
)

// A Conn is a session with two streams, both opened by the dialer. The first
// carries the data. The second, which applications don't see, carries reports:
// 8-byte numbers with how much data its sender has read so far, or finished.
//
// Reports exist because a program may exit right after Close. With TCP the
// operating system would still deliver what was written. Here nobody would,
// and QUIC also discards what the other side received but has not read yet. So
// Close waits until the other side reports having read everything.
//
// If the listener may refuse connections, it also sends a report at once, before
// the application calls Accept. Dial waits for it, or a program that only writes
// could take a refused connection for a good one. See confirmsOID.

const (
	// finished is the report of a side that won't read any more.
	finished = math.MaxUint64

	// reportInterval limits how often reports are sent.
	reportInterval = 100 * time.Millisecond

	// closePatience is how long Close waits for the other side to read more.
	closePatience = 10 * time.Second

	// setupTimeout is how long a new connection has to open its streams.
	setupTimeout = 10 * time.Second

	// maxPrepared is how many connections of a Listener can be opening their
	// streams or waiting for Accept.
	maxPrepared = 128
)

var errUnread = errors.New("silk: the other side stopped reading, some data was not delivered")

// Conn is an encrypted connection to one peer. It is a net.Conn, and works
// like a TCP connection.
type Conn struct {
	session *Session
	data    *Stream
	reports *Stream
	owner   *owner // of a private endpoint, or nil

	written  atomic.Uint64 // by us
	read     atomic.Uint64 // by us
	peerRead atomic.Uint64 // as reported by the peer

	readMore chan struct{} // we read something, so report it
	progress chan struct{} // peerRead changed
	closing  chan struct{} // closed by Close

	writeMu   sync.Mutex // held while writing or closing data for writing
	closeOnce sync.Once

	deadlineMu sync.Mutex // guards closed and changing deadlines
	closed     bool
}

var _ net.Conn = (*Conn)(nil)

// newConn starts sending and receiving reports. With confirm, the first is sent
// at once.
func newConn(s *Session, data, reports *Stream, confirm bool) *Conn {
	c := &Conn{
		session:  s,
		data:     data,
		reports:  reports,
		readMore: make(chan struct{}, 1),
		progress: make(chan struct{}, 1),
		closing:  make(chan struct{}),
	}
	go c.sendReports(confirm)
	go c.receiveReports()
	return c
}

// openConn makes a Conn from a session we dialed.
func openConn(ctx context.Context, s *Session) (*Conn, error) {
	data, err := s.OpenStream(ctx)
	if err != nil {
		return nil, err
	}
	reports, err := s.OpenStream(ctx)
	if err != nil {
		return nil, err
	}
	// The other side only sees streams once something is written. Writing to
	// the second reveals both.
	if err := writeReport(reports, 0); err != nil {
		return nil, err
	}
	if s.confirms {
		// A clean close confirms it too. The application only gets to close what
		// it accepted, and closing discards a report that we haven't read yet.
		// As without confirmation, Dial works and Read returns io.EOF.
		if err := waitReport(ctx, reports); err != nil && !closedCleanly(err) {
			return nil, err
		}
	}
	return newConn(s, data, reports, false), nil
}

// waitReport waits for one report, until ctx ends.
func waitReport(ctx context.Context, reports *Stream) error {
	stop := context.AfterFunc(ctx, func() { reports.SetReadDeadline(time.Unix(1, 0)) })
	var b [8]byte
	_, err := io.ReadFull(reports, b[:])
	if !stop() {
		// The deadline would also end later reads, so it's too late even if
		// the report arrived.
		return context.Cause(ctx)
	}
	return err
}

// acceptConn makes a Conn from a session we accepted.
func acceptConn(ctx context.Context, s *Session) (*Conn, error) {
	data, err := s.AcceptStream(ctx) // always in the order they were opened
	if err != nil {
		return nil, err
	}
	reports, err := s.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	return newConn(s, data, reports, s.confirms), nil
}

func writeReport(w io.Writer, n uint64) error {
	_, err := w.Write(binary.BigEndian.AppendUint64(nil, n))
	return err
}

func (c *Conn) sendReports(confirm bool) {
	if confirm && writeReport(c.reports, 0) != nil {
		return
	}
	for {
		select {
		case <-c.readMore:
			if writeReport(c.reports, c.read.Load()) != nil {
				return
			}
			select {
			case <-time.After(reportInterval):
			case <-c.closing:
			case <-c.session.Context().Done():
			}
		case <-c.closing:
			writeReport(c.reports, finished)
			return
		case <-c.session.Context().Done():
			return
		}
	}
}

func (c *Conn) receiveReports() {
	var b [8]byte
	for {
		if _, err := io.ReadFull(c.reports, b[:]); err != nil {
			return
		}
		c.peerRead.Store(binary.BigEndian.Uint64(b[:]))
		notify(c.progress)
	}
}

// notify wakes up whoever waits for ch, now or later. It never blocks.
func notify(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// RemoteKey returns the other peer's public key, which it proved it owns.
func (c *Conn) RemoteKey() key.PublicKey { return c.session.RemoteKey() }

// Direct reports whether data currently goes straight to the peer instead of
// through a relay. This can change at any time, see Session.Direct.
func (c *Conn) Direct() bool { return c.session.Direct() }

// LocalAddr returns this peer's public key as an address.
func (c *Conn) LocalAddr() net.Addr { return c.data.LocalAddr() }

// RemoteAddr returns the other peer's public key as an address.
func (c *Conn) RemoteAddr() net.Addr { return c.data.RemoteAddr() }

// Read returns io.EOF once the other side closed the connection or its
// writing half, and everything it wrote was read.
func (c *Conn) Read(b []byte) (int, error) {
	n, err := c.data.Read(b)
	if n > 0 {
		c.read.Add(uint64(n))
		notify(c.readMore)
	}
	if err != nil && err != io.EOF {
		switch {
		case c.isClosed():
			err = net.ErrClosed
		case closedCleanly(err):
			err = io.EOF
		}
	}
	return n, err
}

// closedCleanly reports whether an error means that the other side closed the
// connection knowing that we have everything it wrote.
func closedCleanly(err error) bool {
	app, ok := errors.AsType[*quic.ApplicationError](err)
	return ok && app.Remote && app.ErrorCode == codeDone
}

// Write sends data, waiting if the other side is reading too slowly.
func (c *Conn) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() {
		return 0, net.ErrClosed
	}
	n, err := c.data.Write(b)
	c.written.Add(uint64(n))
	if err != nil && c.isClosed() {
		err = net.ErrClosed
	}
	return n, err
}

// CloseWrite tells the other side there is no more data, so it reads io.EOF.
// Reading still works.
func (c *Conn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() {
		return net.ErrClosed
	}
	return c.data.CloseWrite()
}

// Close ends the connection. First it waits until the other side has read
// everything that was written, so a program can exit right after it. That
// takes as long as the other side needs, but if it reads nothing for 10
// seconds, Close gives up and returns an error.
//
// It is safe to call at the same time as Read and Write, which then return an
// error that matches net.ErrClosed.
func (c *Conn) Close() error {
	err := net.ErrClosed
	c.closeOnce.Do(func() { err = c.close() })
	return err
}

func (c *Conn) close() error {
	c.deadlineMu.Lock()
	c.closed = true
	c.data.SetWriteDeadline(time.Unix(1, 0)) // interrupts Write
	c.deadlineMu.Unlock()

	c.writeMu.Lock()
	c.data.Close() // also interrupts Read
	c.writeMu.Unlock()
	close(c.closing)

	err := c.waitUntilRead()
	if err == nil {
		err = c.session.refusal()
	}
	code := codeDone
	if err != nil {
		code = codeOK
	}
	c.session.quic.CloseWithError(code, "")
	c.owner.release(c)
	return err
}

func (c *Conn) waitUntilRead() error {
	patience := time.NewTimer(closePatience)
	defer patience.Stop()
	written, ctx := c.written.Load(), c.session.Context()
	for c.peerRead.Load() < written {
		select {
		case <-c.progress:
			patience.Reset(closePatience)
		case <-patience.C:
			return errUnread
		case <-ctx.Done():
			if err := context.Cause(ctx); !closedCleanly(err) {
				return fmt.Errorf("silk: connection lost before everything was delivered: %w", c.session.explain(err))
			}
			return nil
		}
	}
	return nil
}

func (c *Conn) isClosed() bool {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	return c.closed
}

func (c *Conn) setDeadline(set func(time.Time) error, t time.Time) error {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	if c.closed { // Close needs the one it set
		return net.ErrClosed
	}
	return set(t)
}

// SetDeadline limits how long reading and writing may take, like
// [Conn.SetReadDeadline] and [Conn.SetWriteDeadline] together.
//
// After Close, it returns an error that matches [net.ErrClosed].
func (c *Conn) SetDeadline(t time.Time) error { return c.setDeadline(c.data.SetDeadline, t) }

// SetReadDeadline sets when Read gives up, including one already waiting. The
// error then matches [os.ErrDeadlineExceeded]. Reading works again after
// setting a later time, and the zero time means no limit.
//
// After Close, it returns an error that matches [net.ErrClosed].
func (c *Conn) SetReadDeadline(t time.Time) error { return c.setDeadline(c.data.SetReadDeadline, t) }

// SetWriteDeadline sets when Write gives up, including one already waiting. The
// error then matches [os.ErrDeadlineExceeded], and part of the data may have
// been sent. Writing works again after setting a later time, and the zero time
// means no limit.
//
// After Close, it returns an error that matches [net.ErrClosed].
func (c *Conn) SetWriteDeadline(t time.Time) error {
	return c.setDeadline(c.data.SetWriteDeadline, t)
}

// Listener accepts connections for one protocol. It is a net.Listener, so it
// works with http.Serve and anything else that uses one.
type Listener struct {
	sessions *SessionListener
	ready    chan *Conn
	owner    *owner // of a private endpoint, or nil
}

var _ net.Listener = (*Listener)(nil)

func newListener(sessions *SessionListener) *Listener {
	l := &Listener{sessions: sessions, ready: make(chan *Conn)}
	go l.run()
	return l
}

// run prepares connections in the background, so that a slow one doesn't
// keep others from being accepted.
func (l *Listener) run() {
	slots := make(chan struct{}, maxPrepared)
	for {
		s, err := l.sessions.Accept(context.Background())
		if err != nil {
			return // closed
		}
		select {
		case slots <- struct{}{}:
		default:
			// Without this, Dial would wait until the application calls Accept.
			s.refuse()
			continue
		}
		go func() {
			defer func() { <-slots }()
			l.prepare(s)
		}()
	}
}

func (l *Listener) prepare(s *Session) {
	ctx, cancel := context.WithTimeout(s.Context(), setupTimeout)
	defer cancel()
	c, err := acceptConn(ctx, s)
	if err != nil {
		s.refuse()
		return
	}
	select {
	case l.ready <- c:
	case <-l.sessions.done:
		s.refuse()
	case <-s.Context().Done():
	}
}

// Accept waits for the next connection. It is always a *Conn, see AcceptConn.
// After the listener is closed, the error matches net.ErrClosed.
func (l *Listener) Accept() (net.Conn, error) {
	c, err := l.AcceptConn()
	if err != nil {
		return nil, err // a nil *Conn would not be a nil net.Conn
	}
	return c, nil
}

// AcceptConn is like Accept, for programs that need what only a Conn has.
// Without [WithAuthorize], anyone who knows this peer's key can connect. Use
// [Conn.RemoteKey] to see who it is.
func (l *Listener) AcceptConn() (*Conn, error) {
	select {
	case <-l.sessions.done:
		return nil, l.sessions.closedError()
	default:
	}
	select {
	case c := <-l.ready:
		if !l.owner.add(c) {
			c.session.refuse()
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.sessions.done:
		return nil, l.sessions.closedError()
	}
}

// Key returns the public key that peers must dial.
func (l *Listener) Key() key.PublicKey { return l.sessions.Key() }

// Addr returns the public key that peers must dial, as an address.
func (l *Listener) Addr() net.Addr { return peerAddr{key: l.Key()} }

// Close stops accepting. Connections already accepted stay open.
func (l *Listener) Close() error {
	l.sessions.Close()
	l.owner.release(l)
	return nil
}

// owner closes an endpoint that Dial or Listen created, once nothing uses it
// anymore. A nil owner does nothing: the application closes the endpoint.
type owner struct {
	endpoint *Endpoint

	mu    sync.Mutex
	users map[any]struct{}
}

func newOwner(e *Endpoint, listener any) *owner {
	o := &owner{endpoint: e, users: make(map[any]struct{})}
	if listener != nil {
		o.users[listener] = struct{}{}
	}
	return o
}

// add makes c a user until it is closed or lost. It reports false if the
// endpoint is already closing.
func (o *owner) add(c *Conn) bool {
	if o == nil {
		return true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.users == nil {
		return false
	}
	o.users[c] = struct{}{}
	c.owner = o
	context.AfterFunc(c.session.Context(), func() { o.release(c) })
	return true
}

// release returns after the endpoint is closed, if this was the last user.
func (o *owner) release(user any) {
	if o == nil {
		return
	}
	o.mu.Lock()
	delete(o.users, user)
	last := len(o.users) == 0
	if last {
		o.users = nil
	}
	o.mu.Unlock()
	if last {
		o.endpoint.Close()
	}
}
