package silk

import (
	"context"
	"crypto/tls"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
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
	// listening for the requested protocol, or when only one of the two uses
	// sessions.
	ErrProtocolRefused = errors.New("silk: peer does not accept this protocol")

	// ErrUnauthorized is returned when the peer doesn't let this endpoint's key
	// connect, see [WithAuthorize]. Then trying again won't help until the peer
	// changes that. It can also mean that the peer called [Endpoint.Disconnect],
	// even if it still allows this key, and trying again may work. The error
	// doesn't tell one from the other.
	//
	// Dial returns it if both peers use silk v0.3.0 or newer. DialSession
	// usually works, because it doesn't wait for the peer's decision, and the
	// methods of [Session] and [Stream] return it afterwards. Those of [Conn]
	// do too, if the peer ends the connection later.
	//
	// Except from Dial, the error also matches [net.ErrClosed], as any other
	// about a connection that ended. So check for ErrUnauthorized first, or a
	// refusal may look like a normal end.
	ErrUnauthorized = errors.New("silk: peer does not allow this key to connect")

	// ErrProtocolInUse is returned when an endpoint already has a listener
	// for a protocol.
	ErrProtocolInUse = errors.New("silk: already listening for this protocol")
)

// errDisconnected ends the dials that Disconnect finds in progress.
var errDisconnected = fmt.Errorf("silk: disconnected by this endpoint: %w", net.ErrClosed)

// Codes sent to the other side when closing a connection.
const (
	codeOK      quic.ApplicationErrorCode = 0
	codeRefused quic.ApplicationErrorCode = 1
	codeUnused  quic.ApplicationErrorCode = 2 // another path was faster
	codeDone    quic.ApplicationErrorCode = 3 // a Conn ended with all data read

	// codeRefused may be temporary, but this is a decision about the peer.
	codeUnauthorized quic.ApplicationErrorCode = 4
)

// tlsNoProtocol is the QUIC error for TLS alert 120, no_application_protocol.
const tlsNoProtocol quic.TransportErrorCode = 0x100 + 120

// acceptBacklog is how many connections may wait for Listener.Accept.
const acceptBacklog = 64

// maxAuthorizing is how many calls to the function of WithAuthorize may run at
// the same time.
const maxAuthorizing = 64

var quicConfig = &quic.Config{
	HandshakeIdleTimeout: 10 * time.Second,
	KeepAlivePeriod:      15 * time.Second,
	// Long enough for connections to survive a relay restart.
	MaxIdleTimeout: time.Minute,
}

const (
	// relayTimeout and directTimeout bound trying to reach a peer in one
	// way, since there may be others.
	relayTimeout  = 10 * time.Second
	directTimeout = 5 * time.Second

	// relayDelay gives direct connections a head start over relays, if the
	// endpoint can make them. The local network answers well within it.
	relayDelay = 250 * time.Millisecond

	// relayPatience is how long to wait for one relay before also trying
	// the next. If a relay fails, the next one is tried immediately.
	relayPatience = time.Second

	// addrDelay separates attempts to reach several addresses of one peer,
	// so that usually only the first one that works is used.
	addrDelay = 100 * time.Millisecond

	// The DHT drops records after two hours, so they are published again
	// every hour. Failures are retried sooner.
	publishInterval = time.Hour
	publishRetry    = time.Minute
	publishTimeout  = time.Minute
)

// Endpoint is a peer: one identity that can dial and accept connections.
// Its methods are safe to call from several goroutines.
type Endpoint struct {
	key        key.Key
	cert       tls.Certificate // to dial
	confirms   bool            // our listeners confirm every Conn
	acceptCert tls.Certificate // to accept, says so if confirms is set
	lookups    []lookup.Lookup
	fallback   []string // canonical URLs of relays to use if we listen
	punching   bool     // look for direct paths for relayed connections
	stun       []string
	log        *slog.Logger
	authorize  func(peer key.PublicKey, protocol string) error // or nil

	// authorizing has a value for each call to authorize that is running.
	authorizing chan struct{}

	packets   *packetConn
	transport *quic.Transport // through relays, using packets
	direct    *quic.Transport // straight to other peers, or nil

	ctx        context.Context // ends when closing begins
	cancel     context.CancelCauseFunc
	background sync.WaitGroup // lookups and publishing
	closeOnce  sync.Once

	mu        sync.Mutex                  // guards the fields below
	home      []string                    // canonical URLs of our relays
	closed    error                       // why the endpoint closed, nil while open
	accepting bool                        // the accept loop was started
	listeners map[string]*SessionListener // by TLS protocol name
	conns     map[*quic.Conn]*tracked
	dials     map[*dialing]struct{}
	attempts  map[*attempt]struct{}
}

// tracked is what we know about a connection that hasn't ended.
type tracked struct {
	peer         key.PublicKey
	disconnected bool // by Disconnect, which is about to close it
}

// dialing is a dial that has no connection to return yet. cancel ends it with
// an error.
type dialing struct {
	peer   key.PublicKey
	cancel context.CancelCauseFunc
}

// attempt is a handshake in progress. cancel ends it with an error.
type attempt struct {
	addr   peerAddr
	cancel context.CancelCauseFunc
}

// Bind creates an endpoint and connects it to its relays, if it has any,
// returning as soon as one works. ctx only limits how long that takes. The
// endpoint keeps trying the others, and reconnects to any it loses.
func Bind(ctx context.Context, opts ...Option) (*Endpoint, error) {
	cfg := config{logger: slog.Default(), stun: DefaultSTUNServers}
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
	if len(cfg.relays) == 0 && len(cfg.lookups) == 0 {
		return nil, ErrNoRelay
	}
	if cfg.hasAuthorize && cfg.authorize == nil {
		return nil, errors.New("silk: WithAuthorize needs a function")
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
		punching:  cfg.punch,
		stun:      cfg.stun,
		log:       cfg.logger,
		authorize: cfg.authorize,
		listeners: make(map[string]*SessionListener),
		conns:     make(map[*quic.Conn]*tracked),
		dials:     make(map[*dialing]struct{}),
		attempts:  make(map[*attempt]struct{}),

		authorizing: make(chan struct{}, maxAuthorizing),
	}
	var err error
	if e.cert, err = newCertificate(e.key); err != nil {
		return nil, err
	}
	// Confirming makes Dial take one more round trip, so only do it when a
	// connection may be refused.
	e.confirms = e.authorize != nil
	e.acceptCert = e.cert
	if e.confirms {
		e.acceptCert, err = newCertificate(e.key, pkix.Extension{Id: confirmsOID, Value: asn1.NullBytes})
		if err != nil {
			return nil, err
		}
	}
	home, err := parseRelays(cfg.relays)
	if err != nil {
		return nil, err
	}
	if len(home) == 0 {
		if e.fallback, err = parseRelays(cfg.fallbackRelays); err != nil {
			return nil, err
		}
	}

	e.ctx, e.cancel = context.WithCancelCause(context.Background())
	e.packets = newPacketConn(e.key, cfg.transport(), e.log, e.peerGone, func(err error) {
		e.close(fmt.Errorf("silk: endpoint closed: %w", err))
	})
	e.transport = &quic.Transport{Conn: e.packets}
	if slices.ContainsFunc(e.lookups, isLocal) {
		udp, err := net.ListenUDP("udp", nil)
		if err != nil {
			return nil, fmt.Errorf("silk: open UDP socket: %w", err)
		}
		e.direct = &quic.Transport{Conn: udp}
	}
	if len(home) > 0 {
		if err := e.packets.waitHome(ctx, e.addHome(home)); err != nil {
			e.lookups = nil // Bind closes them
			e.close(err)
			return nil, err
		}
	}
	return e, nil
}

// parseRelays returns the canonical form of the URLs, without repetitions.
func parseRelays(urls []string) ([]string, error) {
	var out []string
	for _, raw := range urls {
		u, err := relay.ParseURL(raw)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, u.String()) {
			out = append(out, u.String())
		}
	}
	if len(out) > lookup.MaxRelays {
		return nil, fmt.Errorf("silk: %d relays configured, the limit is %d", len(out), lookup.MaxRelays)
	}
	return out, nil
}

// addHome makes the given relays ours and starts connecting to them. The
// caller must hold e.mu, unless nothing else can be using e yet.
func (e *Endpoint) addHome(urls []string) []*link {
	e.home = urls
	var links []*link
	for _, url := range urls {
		links = append(links, e.packets.addHome(url))
	}
	return links
}

func isLocal(l lookup.Lookup) bool {
	_, ok := l.(lookup.Local)
	return ok
}

// Key returns the endpoint's public key, which other peers dial.
func (e *Endpoint) Key() key.PublicKey { return e.key.Public() }

// Dial connects to the peer with the given public key, like the package-level
// Dial.
func (e *Endpoint) Dial(peer, protocol string) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	return e.DialContext(ctx, peer, protocol)
}

// DialContext is like Dial, but gives up when ctx ends. Once connected, ctx
// no longer matters.
func (e *Endpoint) DialContext(ctx context.Context, peer, protocol string) (*Conn, error) {
	s, err := e.dialSession(ctx, peer, protocol, connPrefix)
	if err != nil {
		return nil, err
	}
	c, err := openConn(ctx, s)
	if err != nil {
		s.Close()
		switch {
		case errors.Is(err, ErrUnauthorized):
			err = ErrUnauthorized // nothing was open yet, so not net.ErrClosed
		case e.disconnectedByUs(s.quic):
			err = errDisconnected
		case ctx.Err() != nil:
			err = context.Cause(ctx)
		case e.ctx.Err() != nil:
			err = context.Cause(e.ctx)
		}
		return nil, fmt.Errorf("%w (dialing %v)", err, s.remote)
	}
	return c, nil
}

// DialSession is like DialContext, for a session that carries many streams.
// The peer must be listening with ListenSession.
//
// It tries every way of reaching the peer that it knows or finds: directly on
// the local network, through this endpoint's own relays, and through the ones
// the peer is on. The first that works is used, preferring direct ones.
//
// It doesn't wait for the peer to authorize this endpoint. If the peer refuses,
// using the session fails with [ErrUnauthorized].
func (e *Endpoint) DialSession(ctx context.Context, peer, protocol string) (*Session, error) {
	return e.dialSession(ctx, peer, protocol, "")
}

// parsePeer reads a public key that the application got from somewhere.
func parsePeer(s string) (key.PublicKey, error) {
	pk, err := key.ParsePublicKey(s)
	if err != nil {
		return pk, fmt.Errorf("silk: %q is not a peer's public key: %w", s, err)
	}
	return pk, nil
}

func (e *Endpoint) dialSession(ctx context.Context, peerKey, protocol, prefix string) (*Session, error) {
	peer, err := parsePeer(peerKey)
	if err != nil {
		return nil, err
	}
	if err := checkProtocol(protocol); err != nil {
		return nil, err
	}
	if peer == e.Key() {
		return nil, errors.New("silk: can't dial own key")
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(e.ctx, func() { cancel(context.Cause(e.ctx)) })()

	d := &dialing{peer, cancel}
	e.mu.Lock()
	e.dials[d] = struct{}{}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.dials, d)
	}()

	session, err := e.dial(ctx, peer, prefix+protocol)
	if err != nil {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
		return nil, fmt.Errorf("%w (dialing %v)", err, peer)
	}
	session.protocol = protocol
	return session, nil
}

// outcome is how one way of reaching a peer went.
type outcome struct {
	session *Session
	err     error
	addr    net.Addr
}

func (e *Endpoint) dial(ctx context.Context, peer key.PublicKey, alpn string) (*Session, error) {
	ctx, cancel := context.WithCancel(ctx) // stops the slower attempts
	defer cancel()

	start := time.Now()
	outcomes := make(chan outcome)
	running := 0
	tried := make(map[string]bool)
	try := func(addr net.Addr, delay time.Duration) {
		if tried[addr.String()] {
			return
		}
		tried[addr.String()] = true
		running++
		go func() {
			var o outcome
			select {
			case <-time.After(delay):
				o.session, o.err = e.dialAddr(ctx, addr, peer, alpn)
			case <-ctx.Done():
				o.err = ctx.Err()
			}
			o.addr = addr
			outcomes <- o
		}()
	}
	// Whatever is still running when we return must be read, and closed if
	// it worked after all.
	defer func() {
		go func(running int) {
			for range running {
				if o := <-outcomes; o.session != nil {
					o.session.quic.CloseWithError(codeUnused, "")
				}
			}
		}(running)
	}()

	// Relays are tried one after another, see relayPatience.
	var (
		relays    []string         // still to be tried
		nextRelay <-chan time.Time // when to try the next, nil if none is due
		earliest  = start
	)
	if e.direct != nil {
		earliest = start.Add(relayDelay)
	}
	addRelay := func(url string) {
		if tried[url] {
			return
		}
		tried[url] = true
		relays = append(relays, url)
		if nextRelay == nil {
			nextRelay = time.After(time.Until(earliest))
		}
	}
	e.mu.Lock()
	home := e.home
	e.mu.Unlock()
	for _, url := range home {
		addRelay(url)
	}

	var errs dialErrors
	found := e.resolve(ctx, peer)
	for found != nil || running > 0 || len(relays) > 0 {
		select {
		case r, ok := <-found:
			if !ok {
				found = nil // never ready again
				continue
			}
			if r.err != nil {
				errs.lookup = append(errs.lookup, r.err)
				continue
			}
			if e.direct != nil {
				for i, a := range r.info.Addrs {
					try(net.UDPAddrFromAddrPort(a), time.Duration(i)*addrDelay)
				}
			}
			for _, raw := range r.info.Relays[:min(len(r.info.Relays), lookup.MaxRelays)] {
				u, err := relay.ParseURL(raw)
				if err != nil {
					errs.lookup = append(errs.lookup, fmt.Errorf("peer published a bad relay: %w", err))
					continue
				}
				addRelay(u.String())
			}

		case <-nextRelay:
			nextRelay = nil
			if len(relays) > 0 {
				try(peerAddr{peer, relays[0]}, 0)
				relays = relays[1:]
				nextRelay = time.After(relayPatience)
			}

		case o := <-outcomes:
			running--
			if o.err == nil {
				return o.session, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(o.err, ErrUnauthorized) {
				// The peer proved its key before saying this, so it is
				// final, whichever way we reached it.
				return nil, o.err
			}
			_, relayed := o.addr.(peerAddr)
			if relayed && errors.Is(o.err, ErrProtocolRefused) {
				// The peer itself refused, so nothing else would help. An
				// IP address, though, may now belong to another peer.
				return nil, o.err
			}
			errs.attempts = append(errs.attempts, o.err)
			if relayed && len(relays) > 0 {
				nextRelay = time.After(time.Until(earliest))
			}
		}
	}
	return nil, errs.best()
}

// dialErrors collects everything that went wrong in a dial.
type dialErrors struct {
	attempts, lookup []error
}

// best returns the error that says the most about why a dial failed.
func (d dialErrors) best() error {
	for _, want := range []error{ErrProtocolRefused, ErrPeerOffline} {
		for _, err := range d.attempts {
			if errors.Is(err, want) {
				return err
			}
		}
	}
	if len(d.attempts) > 0 {
		return d.attempts[len(d.attempts)-1]
	}
	return fmt.Errorf("%w: %w", ErrPeerNotFound, errors.Join(d.lookup...))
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

// dialAddr connects to a peer in one way: through a relay if addr is a
// peerAddr, or else directly.
func (e *Endpoint) dialAddr(ctx context.Context, addr net.Addr, peer key.PublicKey, alpn string) (*Session, error) {
	transport, timeout := e.direct, directTimeout
	release := func() {}
	relayed, ok := addr.(peerAddr)
	if ok {
		transport, timeout = e.transport, relayTimeout
	}
	ctx, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	if ok {
		var err error
		if release, err = e.packets.acquire(ctx, relayed.relay); err != nil {
			return nil, err
		}
		a := &attempt{relayed, cancel}
		e.mu.Lock()
		e.attempts[a] = struct{}{}
		e.mu.Unlock()
		defer func() {
			e.mu.Lock()
			delete(e.attempts, a)
			e.mu.Unlock()
		}()
	}

	qc, err := transport.Dial(ctx, addr, clientTLS(e.cert, peer, alpn), quicConfig)
	if err != nil {
		release()
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if terr, ok := errors.AsType[*quic.TransportError](err); ok && terr.ErrorCode == tlsNoProtocol {
			return nil, ErrProtocolRefused
		}
		if isUnauthorized(err) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	context.AfterFunc(qc.Context(), release)
	if err := e.trackDialed(ctx, qc, peer); err != nil {
		return nil, err
	}
	s := e.newSession(qc, peer)
	s.confirms = confirmsConns(qc.ConnectionState().TLS)
	return s, nil
}

func (e *Endpoint) newSession(qc *quic.Conn, remote key.PublicKey) *Session {
	return &Session{quic: qc, packets: e.packets, local: e.Key(), remote: remote}
}

// publish keeps this endpoint's record available through one lookup.
func (e *Endpoint) publish(l lookup.Lookup) {
	e.mu.Lock()
	info := lookup.Info{Relays: e.home}
	e.mu.Unlock()
	if isLocal(l) {
		port := e.direct.Conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
		info.Addrs = []netip.AddrPort{netip.AddrPortFrom(netip.IPv6Unspecified(), port)}
	} else {
		// Without a relay that works, others couldn't use the record.
		select {
		case <-e.packets.online:
		case <-e.ctx.Done():
			return
		}
	}
	for {
		ctx, cancel := context.WithTimeout(e.ctx, publishTimeout)
		err := l.Publish(ctx, e.key, info)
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
	sessions, err := e.listenSession(protocol, connPrefix)
	if err != nil {
		return nil, err
	}
	return newListener(sessions), nil
}

// ListenSession is like Listen, for sessions that carry many streams. Peers
// must dial with DialSession.
func (e *Endpoint) ListenSession(protocol string) (*SessionListener, error) {
	return e.listenSession(protocol, "")
}

func (e *Endpoint) listenSession(protocol, prefix string) (*SessionListener, error) {
	alpn := prefix + protocol
	if err := checkProtocol(protocol); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.home) == 0 && len(e.fallback) == 0 && e.direct == nil {
		return nil, ErrNoRelay // nobody could reach us
	}
	if e.closed != nil {
		return nil, e.closed
	}
	if e.listeners[alpn] != nil {
		return nil, fmt.Errorf("%w: %q", ErrProtocolInUse, protocol)
	}
	if !e.accepting {
		transports := []*quic.Transport{e.transport}
		if e.direct != nil {
			transports = append(transports, e.direct)
		}
		for _, t := range transports {
			ql, err := t.Listen(serverTLS(e.acceptCert, e.protocols), quicConfig)
			if err != nil {
				return nil, fmt.Errorf("silk: listen: %w", err)
			}
			go e.acceptLoop(ql)
		}
		e.accepting = true
		if len(e.home) == 0 {
			e.addHome(e.fallback) // in the background, as they may be down
		}
		for _, l := range e.lookups {
			e.background.Go(func() { e.publish(l) })
		}
	}
	l := &SessionListener{
		endpoint: e,
		alpn:     alpn,
		backlog:  make(chan *Session, acceptBacklog),
		done:     make(chan struct{}),
	}
	e.listeners[alpn] = l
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
		e.deliver(qc)
	}
}

// deliver gives a connection to the listener for its protocol, if the peer may
// connect, or else closes it. The handshake is over, so the peer has proved that
// it owns its key.
//
// It never waits for the application, which would keep others from connecting.
func (e *Endpoint) deliver(qc *quic.Conn) {
	state := qc.ConnectionState().TLS
	// Only TLS says who this is. The address is often a throwaway key, see
	// packetConn.acquire.
	remote, err := remoteKey(state)
	if err != nil {
		e.refuse(qc)
		return
	}
	// Before asking the application, so that Disconnect either finds this
	// connection, or was called early enough for the answer to be up to date.
	e.mu.Lock()
	err = e.track(qc, remote)
	l := e.listeners[state.NegotiatedProtocol]
	e.mu.Unlock()
	if err != nil || l == nil {
		e.refuse(qc)
		return
	}
	if e.authorize == nil {
		if !e.enqueue(qc, remote, l) {
			e.refuse(qc)
		}
		return
	}

	select {
	case e.authorizing <- struct{}{}:
	default:
		e.refuse(qc) // too many calls are running
		return
	}
	// Not in e.background, so that closing doesn't wait for the application.
	go func() {
		defer func() { <-e.authorizing }()
		protocol := strings.TrimPrefix(l.alpn, connPrefix)
		if err := e.authorize(remote, protocol); err != nil {
			e.log.Debug("silk: refused a peer", "peer", remote, "protocol", protocol, "err", err)
			qc.CloseWithError(codeUnauthorized, "unauthorized")
			return
		}
		if !e.enqueue(qc, remote, l) {
			e.refuse(qc)
		}
	}()
}

// refuse closes a connection that can't be accepted now.
func (e *Endpoint) refuse(qc *quic.Conn) {
	if e.disconnectedByUs(qc) {
		// Disconnect is closing it too. Whoever is first must say the same.
		qc.CloseWithError(codeUnauthorized, "unauthorized")
		return
	}
	qc.CloseWithError(codeRefused, "refused")
}

// disconnectedByUs reports whether Disconnect ended a connection, or is about to.
func (e *Endpoint) disconnectedByUs(qc *quic.Conn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.conns[qc]; c != nil {
		return c.disconnected
	}
	// It has ended and is forgotten, but still knows why.
	app, ok := errors.AsType[*quic.ApplicationError](context.Cause(qc.Context()))
	return ok && !app.Remote && app.ErrorCode == codeUnauthorized
}

// enqueue makes a connection wait for Accept, and only then starts looking for
// a direct path, since that tells the peer our IP addresses. It reports false if
// the connection can't be accepted. Much may have changed while the application
// was deciding.
func (e *Endpoint) enqueue(qc *quic.Conn, remote key.PublicKey, l *SessionListener) bool {
	// Holding the lock keeps the listener from closing halfway through.
	e.mu.Lock()
	defer e.mu.Unlock()
	// Closing the endpoint also removes its listeners.
	if e.listeners[l.alpn] != l || qc.Context().Err() != nil {
		return false
	}
	// Disconnect closes connections after releasing the lock, so this one may
	// still look open.
	if c := e.conns[qc]; c == nil || c.disconnected {
		return false
	}
	session := e.newSession(qc, remote)
	session.protocol = strings.TrimPrefix(l.alpn, connPrefix)
	session.confirms = e.confirms
	select {
	case l.backlog <- session:
		e.punch(qc)
		return true
	default:
		return false // the application isn't keeping up
	}
}

// trackDialed remembers a connection that we dialed and starts looking for a
// direct path, or else closes it. ctx is of the dial: if it has ended, because of
// Disconnect or because another path was faster, nobody will use the connection.
//
// Disconnect ends dials while holding the lock. So a handshake that completes at
// the same time is either tracked before, and closed by it, or stops here.
func (e *Endpoint) trackDialed(ctx context.Context, qc *quic.Conn, peer key.PublicKey) error {
	e.mu.Lock()
	err, code := context.Cause(ctx), codeUnused
	if err == nil {
		err, code = e.track(qc, peer), codeOK
	}
	if err == nil {
		e.punch(qc) // we chose this peer, so there is nothing else to wait for
	}
	e.mu.Unlock()
	if errors.Is(err, errDisconnected) {
		code = codeUnauthorized
	}
	if err != nil {
		qc.CloseWithError(code, "")
	}
	return err
}

// track remembers a connection until it ends, so that close and Disconnect can
// close it. The caller must hold e.mu.
func (e *Endpoint) track(qc *quic.Conn, peer key.PublicKey) error {
	if e.closed != nil {
		return e.closed
	}
	e.conns[qc] = &tracked{peer: peer}
	context.AfterFunc(qc.Context(), func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.conns, qc)
	})
	return nil
}

// punch starts looking for a direct path, if the connection goes through a
// relay. This tells the peer our IP addresses, so it must be allowed to connect.
// The caller must hold e.mu.
func (e *Endpoint) punch(qc *quic.Conn) {
	if _, relayed := qc.RemoteAddr().(peerAddr); !relayed || !e.punching || e.closed != nil {
		return
	}
	paths, err := e.packets.openUDP()
	if err != nil {
		e.log.Warn("silk: can't look for a direct path", "err", err)
		return
	}
	e.background.Go(newPuncher(qc, paths, e.stun).run)
}

// Disconnect ends every connection with a peer: each [Session] and [Conn],
// accepted or dialed, those that the function of [WithAuthorize] is still
// deciding about, and dials to the peer in progress. It does nothing if there
// are none. Other peers aren't affected.
//
// It doesn't block the peer, which can connect again if it is allowed. To revoke
// access, first change what the function of WithAuthorize answers, and only then
// call Disconnect. In the opposite order, the peer could come back in between.
// This needs a function that looks at a list that can change. The list of
// [AllowKeys] can't.
//
// It also doesn't stop this endpoint from dialing the peer again, and
// WithAuthorize isn't asked about connections that this endpoint dials. A program
// that reconnects by itself must stop doing it for a revoked peer. To be sure, it
// can check its list again after Dial returns, before using the connection.
//
// When Disconnect returns, the connections have ended on this side, and methods
// that use them fail with an error that matches [net.ErrClosed]. It doesn't wait
// for the peer, nor for the application, so it can be called from the function of
// WithAuthorize. The peer gets [ErrUnauthorized] if it uses silk v0.3.0 or newer.
// It isn't told if it can't be reached, or if a dial hadn't completed its handshake.
//
// Data already written may never arrive, even if Write succeeded. To deliver it,
// use [Conn.Close] instead.
//
// It is safe to call from several goroutines.
func (e *Endpoint) Disconnect(peer key.PublicKey) {
	var closing sync.WaitGroup
	e.mu.Lock()
	for d := range e.dials {
		if d.peer == peer {
			d.cancel(errDisconnected)
		}
	}
	for qc, c := range e.conns {
		if c.peer == peer {
			c.disconnected = true
			closing.Go(func() { qc.CloseWithError(codeUnauthorized, "unauthorized") })
		}
	}
	e.mu.Unlock()
	closing.Wait()
}

// Close closes every listener and connection, then leaves the relay. It
// doesn't wait for data to be delivered, so close each Conn before.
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
		if e.direct != nil {
			e.direct.Close()
			e.direct.Conn.Close()
		}
		e.background.Wait()
		for _, l := range e.lookups {
			l.Close()
		}
	})
}

// connPrefix goes before the protocol name of a Conn in the TLS handshake. If
// only one side uses sessions, they then fail to connect with a clear error,
// instead of misunderstanding each other.
const connPrefix = "conn:"

func checkProtocol(p string) error {
	if len(p) == 0 || len(connPrefix+p) > 255 { // the limit of TLS
		return errors.New("silk: protocol name must have 1 to 250 bytes")
	}
	if p == noProtocol || strings.HasPrefix(p, connPrefix) {
		return fmt.Errorf("silk: protocol name %q is reserved", p)
	}
	return nil
}
