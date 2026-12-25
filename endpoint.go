package silk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/relay"
)

var (
	// ErrNoRelay is returned by Bind when no option gives it a relay.
	ErrNoRelay = errors.New("silk: no relay configured, use silk.RelayOnly")

	// ErrPeerOffline is returned when the peer isn't connected to the relay.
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

// Endpoint is a peer: one identity that can dial and accept connections.
// Its methods are safe to call from several goroutines.
type Endpoint struct {
	key       key.Key
	cert      tls.Certificate
	packets   *packetConn
	transport *quic.Transport

	closeOnce sync.Once

	mu        sync.Mutex // guards the fields below
	closed    error      // why the endpoint closed, nil while open
	accepting bool       // the accept loop was started
	listeners map[string]*Listener
	conns     map[*quic.Conn]struct{}
	dials     map[*dialAttempt]struct{}
}

// dialAttempt is a Dial in progress. cancel ends it with an error.
type dialAttempt struct {
	peer   key.PublicKey
	cancel context.CancelCauseFunc
}

// Bind creates an endpoint and connects it to its relay. ctx only limits how
// long that takes. If the relay is lost later, the endpoint reconnects.
func Bind(ctx context.Context, opts ...Option) (*Endpoint, error) {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.relayURL == "" {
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
		listeners: make(map[string]*Listener),
		conns:     make(map[*quic.Conn]struct{}),
		dials:     make(map[*dialAttempt]struct{}),
	}
	var err error
	if e.cert, err = newCertificate(e.key); err != nil {
		return nil, err
	}

	transport := cfg.transport()
	connect := func(ctx context.Context) (*relay.Client, error) {
		return relay.Connect(ctx, cfg.relayURL, e.key, transport)
	}
	client, err := connect(ctx)
	if err != nil {
		return nil, err
	}
	e.packets = newPacketConn(e.key.Public(), connect, e.peerGone, func(err error) {
		e.close(fmt.Errorf("silk: endpoint closed: %w", err))
	})
	e.transport = &quic.Transport{Conn: e.packets}
	e.packets.start(client)
	return e, nil
}

// Key returns the endpoint's public key, which other peers dial.
func (e *Endpoint) Key() key.PublicKey { return e.key.Public() }

// Dial connects to the peer that owns the given public key. The peer must be
// listening for the same protocol.
func (e *Endpoint) Dial(ctx context.Context, peer key.PublicKey, protocol string) (*Conn, error) {
	if err := checkProtocol(protocol); err != nil {
		return nil, err
	}
	if peer == e.Key() {
		return nil, errors.New("silk: can't dial own key")
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	attempt := &dialAttempt{peer, cancel}
	e.mu.Lock()
	if e.closed != nil {
		e.mu.Unlock()
		return nil, e.closed
	}
	e.dials[attempt] = struct{}{}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.dials, attempt)
		e.mu.Unlock()
	}()

	qc, err := e.transport.Dial(ctx, peerAddr(peer), clientTLS(e.cert, peer, protocol), quicConfig)
	if err != nil {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		var terr *quic.TransportError
		if errors.As(err, &terr) && terr.ErrorCode == tlsNoProtocol {
			err = ErrProtocolRefused
		}
		return nil, fmt.Errorf("%w (dialing %v)", err, peer)
	}
	if err := e.track(qc); err != nil {
		qc.CloseWithError(codeOK, "")
		return nil, err
	}
	return &Conn{quic: qc, remote: peer, protocol: protocol}, nil
}

// peerGone ends attempts to reach a peer the relay says isn't there. Open
// connections are left alone, since the peer may just be reconnecting.
func (e *Endpoint) peerGone(peer key.PublicKey) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for a := range e.dials {
		if a.peer == peer {
			a.cancel(ErrPeerOffline)
		}
	}
}

// Listen starts accepting connections for one protocol. An endpoint can have
// many listeners, each for a different protocol.
func (e *Endpoint) Listen(protocol string) (*Listener, error) {
	if err := checkProtocol(protocol); err != nil {
		return nil, err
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
	remote, err := remoteKey(state)
	// The key proven in TLS must be the one the packets came from.
	if err != nil || qc.RemoteAddr() != net.Addr(peerAddr(remote)) {
		return false
	}
	if e.track(qc) != nil {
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
		for a := range e.dials {
			a.cancel(reason)
		}
		for _, l := range e.listeners {
			close(l.done)
		}
		clear(e.listeners)
		e.mu.Unlock()

		// Tell the other side now, instead of letting it time out.
		var closing sync.WaitGroup
		for _, qc := range conns {
			closing.Go(func() { qc.CloseWithError(codeOK, "") })
		}
		closing.Wait()
		e.transport.Close()
		e.packets.Close()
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
