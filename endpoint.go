package silk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/lookup"
	"github.com/neozmmv/silk/relay"
)

var (
	// ErrNoRelay is returned when listening without a relay, and by Bind when
	// there is neither a relay nor a lookup, so no peer could be reached.
	ErrNoRelay = errors.New("silk: no relay configured, use silk.WithRelay")

	// ErrPeerNotFound is returned when no lookup knows the peer. A peer that
	// just started may take some seconds to be found.
	ErrPeerNotFound = errors.New("silk: peer not found")

	// ErrPeerOffline is returned when the peer isn't connected to its relay.
	ErrPeerOffline = errors.New("silk: peer is not connected to the relay")

	// ErrProtocolRefused is returned when the peer is online but isn't
	// listening for the requested protocol.
	ErrProtocolRefused = errors.New("silk: peer does not accept this protocol")

	// ErrProtocolInUse is returned when an endpoint already has a listener
	// for a protocol.
	ErrProtocolInUse = errors.New("silk: already listening for this protocol")
)

// Codes sent to the other side when closing a connection.
const (
	codeOK      quic.ApplicationErrorCode = 0
	codeRefused quic.ApplicationErrorCode = 1
)

// tlsNoProtocol is the QUIC error for TLS alert 120, no_application_protocol.
const tlsNoProtocol quic.TransportErrorCode = 0x100 + 120

// acceptBacklog is how many connections may wait for Listener.Accept.
const acceptBacklog = 64

var quicConfig = &quic.Config{
	HandshakeIdleTimeout: 10 * time.Second,
	KeepAlivePeriod:      15 * time.Second,
	// Long enough for connections to survive a relay restart.
	MaxIdleTimeout: time.Minute,
}

const (
	// attemptTimeout bounds trying to reach a peer through one relay when
	// there may be others to try.
	attemptTimeout = 10 * time.Second

	// The DHT drops records after two hours, so they are published again
	// every hour. Failures are retried sooner.
	publishInterval = time.Hour
	publishRetry    = time.Minute
	publishTimeout  = time.Minute
)

// Endpoint is a peer: one identity that can dial and accept connections.
// Its methods are safe to call from several goroutines.
type Endpoint struct {
	key       key.Key
	cert      tls.Certificate
	home      string // canonical URL of the home relay, or empty
	lookups   []lookup.Lookup
	log       *slog.Logger
	packets   *packetConn
	transport *quic.Transport

	ctx        context.Context // ends when closing begins
	cancel     context.CancelCauseFunc
	background sync.WaitGroup // lookups and publishing
	closeOnce  sync.Once

	mu        sync.Mutex // guards the fields below
	closed    error      // why the endpoint closed, nil while open
	accepting bool       // the accept loop was started
	listeners map[string]*Listener
	conns     map[*quic.Conn]struct{}
	attempts  map[*attempt]struct{}
}

// attempt is a handshake in progress. cancel ends it with an error.
type attempt struct {
	addr   peerAddr
	cancel context.CancelCauseFunc
}

// Bind creates an endpoint and connects it to its relay, if it has one. ctx
// only limits how long that takes. If the relay is lost later, the endpoint
// reconnects.
func Bind(ctx context.Context, opts ...Option) (*Endpoint, error) {
	cfg := config{logger: slog.Default()}
	Default()(&cfg)
	for _, opt := range opts {
		opt(&cfg)
	}
	e, err := newEndpoint(ctx, &cfg)
	if err != nil {
		for _, l := range cfg.lookups {
			l.Close()
		}
		return nil, err
	}
	return e, nil
}

func newEndpoint(ctx context.Context, cfg *config) (*Endpoint, error) {
	if cfg.relayURL == "" && len(cfg.lookups) == 0 {
		return nil, ErrNoRelay
	}
	if cfg.key == nil {
		k, err := key.Generate()
		if err != nil {
			return nil, err
		}
		cfg.key = &k
	} else if _, err := cfg.key.MarshalPEM(); err != nil {
		return nil, err // an empty Key, which would panic when used
	}

	e := &Endpoint{
		key:       *cfg.key,
		lookups:   cfg.lookups,
		log:       cfg.logger,
		listeners: make(map[string]*Listener),
		conns:     make(map[*quic.Conn]struct{}),
		attempts:  make(map[*attempt]struct{}),
	}
	var err error
	if e.cert, err = newCertificate(e.key); err != nil {
		return nil, err
	}
	if cfg.relayURL != "" {
		u, err := relay.ParseURL(cfg.relayURL)
		if err != nil {
			return nil, err
		}
		e.home = u.String()
	}

	e.ctx, e.cancel = context.WithCancelCause(context.Background())
	e.packets = newPacketConn(e.key, cfg.transport(), e.peerGone, func(err error) {
		e.close(fmt.Errorf("silk: endpoint closed: %w", err))
	})
	e.transport = &quic.Transport{Conn: e.packets}
	if e.home != "" {
		if _, err := e.packets.acquire(ctx, e.home, true); err != nil {
			e.cancel(err)
			e.packets.Close()
			return nil, err
		}
	}
	return e, nil
}

// Key returns the endpoint's public key, which other peers dial.
func (e *Endpoint) Key() key.PublicKey { return e.key.Public() }

// Dial connects to the peer that owns the given public key. The peer must be
// listening for the same protocol.
//
// It first tries this endpoint's own relay, if any, and then the relays that
// the lookups say the peer is on.
func (e *Endpoint) Dial(ctx context.Context, peer key.PublicKey, protocol string) (*Conn, error) {
	if err := checkProtocol(protocol); err != nil {
		return nil, err
	}
	if peer == e.Key() {
		return nil, errors.New("silk: can't dial own key")
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(e.ctx, func() { cancel(context.Cause(e.ctx)) })()

	conn, err := e.dial(ctx, peer, protocol)
	if err != nil {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		return nil, fmt.Errorf("%w (dialing %v)", err, peer)
	}
	return conn, nil
}

func (e *Endpoint) dial(ctx context.Context, peer key.PublicKey, protocol string) (*Conn, error) {
	// Start looking now, so no time is lost if our own relay doesn't work.
	found := e.resolve(ctx, peer)

	var lastErr error
	tried := make(map[string]bool)
	try := func(url string) (_ *Conn, done bool) {
		tried[url] = true
		conn, err := e.dialVia(ctx, peerAddr{peer, url}, protocol)
		lastErr = err
		if err == nil {
			return conn, true
		}
		// The peer itself refused, so other relays would not help.
		return nil, errors.Is(err, ErrProtocolRefused) || ctx.Err() != nil
	}

	if e.home != "" {
		if conn, done := try(e.home); done {
			return conn, lastErr
		}
	}
	var lookupErrs []error
	for r := range found {
		if r.err != nil {
			lookupErrs = append(lookupErrs, r.err)
			continue
		}
		u, err := relay.ParseURL(r.info.Relay)
		if err != nil {
			lookupErrs = append(lookupErrs, fmt.Errorf("peer published a bad relay: %w", err))
			continue
		}
		if tried[u.String()] {
			continue
		}
		if conn, done := try(u.String()); done {
			return conn, lastErr
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("%w: %w", ErrPeerNotFound, errors.Join(lookupErrs...))
}

type resolved struct {
	info lookup.Info
	err  error
}

// resolve asks every lookup at once. Answers arrive on the channel as they
// come, and it is closed after the last one.
func (e *Endpoint) resolve(ctx context.Context, peer key.PublicKey) <-chan resolved {
	results := make(chan resolved, len(e.lookups))
	var pending sync.WaitGroup
	for _, l := range e.lookups {
		pending.Go(func() {
			info, err := l.Resolve(ctx, peer)
			results <- resolved{info, err}
		})
	}
	go func() {
		pending.Wait()
		close(results)
	}()
	return results
}

// dialVia connects to a peer through one relay.
func (e *Endpoint) dialVia(ctx context.Context, addr peerAddr, protocol string) (*Conn, error) {
	ctx, stop := context.WithTimeout(ctx, attemptTimeout)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	release, err := e.packets.acquire(ctx, addr.relay, false)
	if err != nil {
		return nil, err
	}
	a := &attempt{addr, cancel}
	e.mu.Lock()
	e.attempts[a] = struct{}{}
	e.mu.Unlock()
	qc, err := e.transport.Dial(ctx, addr, clientTLS(e.cert, addr.key, protocol), quicConfig)
	e.mu.Lock()
	delete(e.attempts, a)
	e.mu.Unlock()

	if err != nil {
		release()
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if terr, ok := errors.AsType[*quic.TransportError](err); ok && terr.ErrorCode == tlsNoProtocol {
			return nil, ErrProtocolRefused
		}
		return nil, err
	}
	context.AfterFunc(qc.Context(), release)
	if err := e.track(qc); err != nil {
		qc.CloseWithError(codeOK, "")
		return nil, err
	}
	return &Conn{quic: qc, remote: addr.key, protocol: protocol}, nil
}

// publish keeps this endpoint's record available through one lookup.
func (e *Endpoint) publish(l lookup.Lookup) {
	for {
		ctx, cancel := context.WithTimeout(e.ctx, publishTimeout)
		err := l.Publish(ctx, e.key, lookup.Info{Relay: e.home})
		cancel()
		wait := publishInterval
		if err != nil {
			if e.ctx.Err() != nil {
				return
			}
			e.log.Warn("silk: publishing failed, will retry", "err", err)
			wait = publishRetry
		}
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// peerGone ends attempts to reach a peer the relay says isn't there. Open
// connections are left alone, since the peer may just be reconnecting.
func (e *Endpoint) peerGone(addr peerAddr) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for a := range e.attempts {
		if a.addr == addr {
			a.cancel(ErrPeerOffline)
		}
	}
}

// Listen starts accepting connections for one protocol. An endpoint can have
// many listeners, each for a different protocol.
//
// The first call also starts publishing how to reach this endpoint, if it has
// lookups. That happens in the background and takes some seconds.
func (e *Endpoint) Listen(protocol string) (*Listener, error) {
	if err := checkProtocol(protocol); err != nil {
		return nil, err
	}
	if e.home == "" {
		return nil, ErrNoRelay
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed != nil {
		return nil, e.closed
	}
	if e.listeners[protocol] != nil {
		return nil, fmt.Errorf("%w: %q", ErrProtocolInUse, protocol)
	}
	if !e.accepting {
		ql, err := e.transport.Listen(serverTLS(e.cert, e.protocols), quicConfig)
		if err != nil {
			return nil, fmt.Errorf("silk: listen: %w", err)
		}
		e.accepting = true
		go e.acceptLoop(ql)
		for _, l := range e.lookups {
			e.background.Go(func() { e.publish(l) })
		}
	}
	l := &Listener{
		endpoint: e,
		protocol: protocol,
		backlog:  make(chan *Conn, acceptBacklog),
		done:     make(chan struct{}),
	}
	e.listeners[protocol] = l
	return l, nil
}

// protocols lists what can be accepted right now.
func (e *Endpoint) protocols() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := make([]string, 0, len(e.listeners))
	for p := range e.listeners {
		list = append(list, p)
	}
	return list
}

// acceptLoop hands every new connection to the listener for its protocol.
func (e *Endpoint) acceptLoop(ql *quic.Listener) {
	for {
		qc, err := ql.Accept(context.Background())
		if err != nil {
			return // the endpoint closed
		}
		if !e.deliver(qc) {
			qc.CloseWithError(codeRefused, "refused")
		}
	}
}

// deliver reports false if the connection can't be accepted.
func (e *Endpoint) deliver(qc *quic.Conn) bool {
	state := qc.ConnectionState().TLS
	// Only TLS says who this is. The address is often a throwaway key, see
	// packetConn.acquire.
	remote, err := remoteKey(state)
	if err != nil || e.track(qc) != nil {
		return false
	}
	// Holding the lock keeps the listener from closing halfway through.
	e.mu.Lock()
	defer e.mu.Unlock()
	l := e.listeners[state.NegotiatedProtocol]
	if l == nil {
		return false
	}
	select {
	case l.backlog <- &Conn{quic: qc, remote: remote, protocol: l.protocol}:
		return true
	default:
		return false // the application isn't keeping up
	}
}

// track remembers a connection until it ends, so close can close it.
func (e *Endpoint) track(qc *quic.Conn) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed != nil {
		return e.closed
	}
	e.conns[qc] = struct{}{}
	context.AfterFunc(qc.Context(), func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.conns, qc)
	})
	return nil
}

// Close closes every listener and connection, then leaves the relay.
func (e *Endpoint) Close() error {
	e.close(fmt.Errorf("silk: endpoint: %w", net.ErrClosed))
	return nil
}

func (e *Endpoint) close(reason error) {
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = reason
		conns := make([]*quic.Conn, 0, len(e.conns))
		for qc := range e.conns {
			conns = append(conns, qc)
		}
		for _, l := range e.listeners {
			close(l.done)
		}
		clear(e.listeners)
		e.mu.Unlock()
		e.cancel(reason) // ends dials and publishing

		// Tell the other side now, instead of letting it time out.
		var closing sync.WaitGroup
		for _, qc := range conns {
			closing.Go(func() { qc.CloseWithError(codeOK, "") })
		}
		closing.Wait()
		e.transport.Close()
		e.packets.Close()
		e.background.Wait()
		for _, l := range e.lookups {
			l.Close()
		}
	})
}

func checkProtocol(p string) error {
	if len(p) == 0 || len(p) > 255 {
		return errors.New("silk: protocol name must have 1 to 255 bytes")
	}
	if p == noProtocol {
		return fmt.Errorf("silk: protocol name %q is reserved", p)
	}
	return nil
}
