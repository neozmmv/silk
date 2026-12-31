package silk

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neozmmv/silk/key"
)

// wantDisconnected checks what the side that called Disconnect gets.
func wantDisconnected(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, net.ErrClosed) || errors.Is(err, ErrUnauthorized) {
		t.Errorf("%s: got %v, want net.ErrClosed and not ErrUnauthorized", what, err)
	}
}

// openWith counts the connections and dials with a peer that nobody has ended.
func openWith(e *Endpoint, peer key.PublicKey) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for qc, c := range e.conns {
		if c.peer == peer && qc.Context().Err() == nil {
			n++
		}
	}
	for d := range e.dials {
		if d.peer == peer {
			n++
		}
	}
	return n
}

// punchers counts the connections that are looking for a direct path.
func punchers(e *Endpoint) int {
	e.packets.mu.Lock()
	u := e.packets.udp
	e.packets.mu.Unlock()
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return len(u.punchers)
}

func TestDisconnectEndsEverythingWithThePeer(t *testing.T) {
	r := startRelay(t)
	records := localMemory{newMemory()}
	for name, bind := range map[string]func(...Option) *Endpoint{
		"relay":  func(opts ...Option) *Endpoint { return bind(t, r, opts...) },
		"direct": func(opts ...Option) *Endpoint { return bindLocal(t, records, opts...) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := testContext(t)
			us, peer, other := bind(), bind(), bind()
			// Every endpoint listens for both kinds.
			sessions, conns := map[*Endpoint]*SessionListener{}, map[*Endpoint]*Listener{}
			for _, e := range []*Endpoint{us, peer, other} {
				var err error
				if sessions[e], err = e.ListenSession("sessions/1"); err != nil {
					t.Fatal(err)
				}
				if conns[e], err = e.Listen("conns/1"); err != nil {
					t.Fatal(err)
				}
				if name == "direct" {
					records.waitFor(t, e.Key())
				}
			}
			connect := func(from, to *Endpoint) (*Session, *Session, *Conn, *Conn) {
				t.Helper()
				s, err := from.DialSession(ctx, to.Key().String(), "sessions/1")
				if err != nil {
					t.Fatal(err)
				}
				s2, err := sessions[to].Accept(ctx)
				if err != nil {
					t.Fatal(err)
				}
				c, err := from.DialContext(ctx, to.Key().String(), "conns/1")
				if err != nil {
					t.Fatal(err)
				}
				c2, err := conns[to].AcceptConn()
				if err != nil {
					t.Fatal(err)
				}
				return s, s2, c, c2
			}

			s1, theirs1, c1, theirc1 := connect(us, peer)
			theirs2, s2, theirc2, c2 := connect(peer, us)
			o1, o2, oc1, oc2 := connect(us, other)
			o3, o4, oc3, oc4 := connect(other, us)

			us.Disconnect(peer.Key())
			for _, s := range []*Session{s1, s2, c1.session, c2.session} {
				if s.Context().Err() == nil {
					t.Error("a session was still open when Disconnect returned")
				}
				_, err := s.OpenStream(ctx)
				wantDisconnected(t, "OpenStream", err)
			}
			for _, c := range []*Conn{c1, c2} {
				_, err := c.Read(make([]byte, 1))
				wantDisconnected(t, "Read", err)
				_, err = c.Write([]byte("hello"))
				wantDisconnected(t, "Write", err)
			}
			for _, s := range []*Session{theirs1, theirs2} {
				_, err := s.AcceptStream(ctx)
				wantUnauthorized(t, "the peer's AcceptStream", err)
			}
			for _, c := range []*Conn{theirc1, theirc2} {
				_, err := c.Read(make([]byte, 1))
				wantUnauthorized(t, "the peer's Read", err)
			}

			for _, s := range []*Session{o1, o2, o3, o4, oc1.session, oc2.session, oc3.session, oc4.session} {
				if err := s.Context().Err(); err != nil {
					t.Errorf("a connection with another peer ended: %v", context.Cause(s.Context()))
				}
			}
			go io.WriteString(oc1, "hi")
			if _, err := io.ReadFull(oc2, make([]byte, 2)); err != nil {
				t.Errorf("another peer's connection: %v", err)
			}

			// It isn't blocked, in either direction.
			connect(peer, us)
			connect(us, peer)
		})
	}
}

func TestDisconnectWithNothingToEnd(t *testing.T) {
	r := startRelay(t)
	e := bind(t, r)
	e.Disconnect(newKey(t).Public())
	e.Disconnect(e.Key())
	e.Disconnect(key.PublicKey{})
	e.Close()
	e.Disconnect(newKey(t).Public())
}

func TestDisconnectDuringAuthorize(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client := bindMinimal(t, r, WithRelay(r.http.URL))
	auth := newSlowAuthorize(t, client.Key())
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(), WithAuthorize(auth.authorize))
	ln, err := server.listenSession(testProtocol, connPrefix)
	if err != nil {
		t.Fatal(err)
	}
	dialed := make(chan error, 1)
	go func() {
		_, err := client.DialContext(ctx, server.Key().String(), testProtocol)
		dialed <- err
	}()
	auth.waitEntered(t, ctx, 1)
	server.Disconnect(client.Key()) // while the function is running
	if err := <-dialed; !errors.Is(err, ErrUnauthorized) {
		t.Errorf("the peer's Dial: got %v, want ErrUnauthorized", err)
	}

	auth.release() // it allows the peer, but too late
	eventually(t, ctx, "the call ends", func() bool { return len(server.authorizing) == 0 })
	if len(ln.backlog) > 0 {
		t.Error("delivered a connection that Disconnect had ended")
	}
	if usesUDP(server) {
		t.Error("hole punching started after Disconnect")
	}
}

func TestDisconnectFromAuthorize(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	var server *Endpoint
	server = bind(t, r, WithAuthorize(func(peer key.PublicKey, _ string) error {
		server.Disconnect(peer)
		return nil
	}))
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	s, err := bind(t, r).DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AcceptStream(ctx)
	wantUnauthorized(t, "AcceptStream", err)
	eventually(t, ctx, "the call ends", func() bool { return len(server.authorizing) == 0 })
	if len(ln.backlog) > 0 {
		t.Error("delivered a connection that Disconnect had ended")
	}
}

// Disconnect marks connections and closes them a moment later. An approval that
// comes in between must not have any effect.
func TestApprovalBeforeDisconnectCloses(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client := bindMinimal(t, r, WithRelay(r.http.URL))
	auth := newSlowAuthorize(t, client.Key())
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(), WithAuthorize(auth.authorize))
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	s, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	auth.waitEntered(t, ctx, 1)
	server.mu.Lock()
	for _, c := range server.conns {
		c.disconnected = true // the first half of Disconnect
	}
	server.mu.Unlock()
	auth.release()
	_, err = s.AcceptStream(ctx)
	wantUnauthorized(t, "AcceptStream", err) // whoever closes it
	eventually(t, ctx, "the call ends", func() bool { return len(server.authorizing) == 0 })
	if len(ln.backlog) > 0 {
		t.Error("delivered a connection that is being ended")
	}
	if usesUDP(server) {
		t.Error("hole punching started")
	}
}

// The same for a handshake of ours that completes just after Disconnect.
func TestHandshakeCompletesAfterDisconnect(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server := bindMinimal(t, r, WithRelay(r.http.URL))
	client := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN())
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	addr := peerAddr{server.Key(), r.http.URL + "/relay"}
	qc, err := client.transport.Dial(ctx, addr, clientTLS(client.cert, server.Key(), testProtocol), quicConfig)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := ln.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dialCtx, cancel := context.WithCancelCause(ctx)
	cancel(errDisconnected)
	wantDisconnected(t, "trackDialed", client.trackDialed(dialCtx, qc, server.Key()))
	if qc.Context().Err() == nil {
		t.Error("the connection is still open")
	}
	if usesUDP(client) {
		t.Error("hole punching started")
	}
	_, err = accepted.AcceptStream(ctx)
	wantUnauthorized(t, "the peer's AcceptStream", err)
}

func TestDisconnectEndsDialsInProgress(t *testing.T) {
	r := startRelay(t)
	t.Run("looking for the peer", func(t *testing.T) {
		client := bindMinimal(t, r, WithRelay(r.http.URL), WithLookup(slow{newMemory()}))
		testDialInProgress(t, client, newKey(t).Public(), nil)
	})
	t.Run("handshake", func(t *testing.T) {
		silent := bind(t, r) // on the relay, but not listening
		testDialInProgress(t, bind(t, r), silent.Key(), nil)
	})
	t.Run("waiting for confirmation", func(t *testing.T) {
		client := bind(t, r)
		auth := newSlowAuthorize(t, client.Key())
		server := bind(t, r, WithAuthorize(auth.authorize))
		if _, err := server.Listen(testProtocol); err != nil {
			t.Fatal(err)
		}
		testDialInProgress(t, client, server.Key(), func(ctx context.Context) { auth.waitEntered(t, ctx, 1) })
	})
}

// testDialInProgress dials peer, and disconnects from it once ready returns.
func testDialInProgress(t *testing.T, client *Endpoint, peer key.PublicKey, ready func(context.Context)) {
	t.Helper()
	ctx := testContext(t)
	dialed := make(chan error, 1)
	go func() {
		_, err := client.DialContext(ctx, peer.String(), testProtocol)
		dialed <- err
	}()
	if ready != nil {
		ready(ctx)
	} else {
		eventually(t, ctx, "the dial begins", func() bool { return openWith(client, peer) > 0 })
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-dialed:
		t.Fatalf("Dial ended too early, with %v", err)
	default:
	}
	client.Disconnect(newKey(t).Public()) // of someone else, must do nothing
	select {
	case err := <-dialed:
		t.Fatalf("disconnecting from another peer ended the dial with %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	start := time.Now()
	client.Disconnect(peer)
	err := <-dialed
	wantDisconnected(t, "Dial", err)
	if !errors.Is(err, errDisconnected) {
		t.Errorf("Dial: got %v, which doesn't say why", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Dial took %v to end", d)
	}
	eventually(t, ctx, "the dial is forgotten", func() bool { return openWith(client, peer) == 0 })
}

// A dial to another peer must not only survive, but also work in the end.
func TestDisconnectKeepsDialsToOthers(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client, peer := bind(t, r), bind(t, r)
	auth := newSlowAuthorize(t, client.Key())
	other := bind(t, r, WithAuthorize(auth.authorize))
	listenOn(t, peer)
	otherListener, err := other.Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	late := bind(t, r) // not listening yet, so the handshake can't complete

	if _, err := client.DialSession(ctx, peer.Key().String(), testProtocol); err != nil {
		t.Fatal(err)
	}
	waiting, handshaking := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := client.DialContext(ctx, other.Key().String(), testProtocol)
		waiting <- err
	}()
	go func() {
		_, err := client.DialSession(ctx, late.Key().String(), testProtocol)
		handshaking <- err
	}()
	auth.waitEntered(t, ctx, 1)
	eventually(t, ctx, "the other dial begins", func() bool { return openWith(client, late.Key()) > 0 })

	client.Disconnect(peer.Key())
	if n := openWith(client, peer.Key()); n != 0 {
		t.Errorf("%d connections with the peer are still open", n)
	}
	listenOn(t, late)
	auth.release()
	if err := <-waiting; err != nil {
		t.Errorf("a dial waiting for confirmation: %v", err)
	} else if _, err := otherListener.Accept(); err != nil {
		t.Error(err)
	}
	if err := <-handshaking; err != nil {
		t.Errorf("a dial during its handshake: %v", err)
	}
}

func TestDisconnectInterruptsWrite(t *testing.T) {
	r := startRelay(t)
	ctx := testContext(t)
	server, client := bind(t, r), bind(t, r)
	ln, err := server.Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.DialContext(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ln.Accept(); err != nil {
		t.Fatal(err)
	}
	wrote := make(chan error, 1)
	go func() {
		_, err := c.Write(make([]byte, 100<<20)) // nobody reads it
		wrote <- err
	}()
	eventually(t, ctx, "some data is written", func() bool {
		return c.session.quic.ConnectionStats().BytesSent > 100_000
	})
	client.Disconnect(server.Key())
	wantDisconnected(t, "Write", <-wrote)
	if err := c.Close(); err == nil {
		t.Error("Close says that everything was delivered")
	}
}

// Connections that end as soon as they begin must not hang anyone, look like a
// normal end, or stay registered.
func TestDisconnectAtOnce(t *testing.T) {
	r := startRelay(t)
	for name, opts := range map[string][]Option{
		"with WithAuthorize":    {WithAuthorize(allowAll)},
		"without WithAuthorize": nil,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := testContext(t)
			server, client := bind(t, r, opts...), bind(t, r)
			ln, err := server.Listen(testProtocol)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for {
					c, err := ln.AcceptConn()
					if err != nil {
						return
					}
					server.Disconnect(c.RemoteKey())
				}
			}()
			for range 200 {
				c, err := client.DialContext(ctx, server.Key().String(), testProtocol)
				if err == nil {
					_, err = c.Read(make([]byte, 1))
				}
				if !errors.Is(err, ErrUnauthorized) {
					t.Fatalf("got %v, want ErrUnauthorized", err)
				}
			}
			// And the dialer, as soon as it has a session.
			for range 200 {
				c, err := client.DialContext(ctx, server.Key().String(), testProtocol)
				client.Disconnect(server.Key())
				if err == nil && c.session.Context().Err() == nil {
					t.Fatal("still open after Disconnect")
				}
			}
			for _, e := range []*Endpoint{server, client} {
				eventually(t, ctx, "everything is forgotten", func() bool {
					e.mu.Lock()
					defer e.mu.Unlock()
					return len(e.conns)+len(e.dials)+len(e.attempts) == 0
				})
			}
		})
	}
}

// A peer keeps connecting while it is allowed and revoked many times.
func TestRevokeRace(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	peer := bindMinimal(t, r, WithRelay(r.http.URL))
	friend := bindMinimal(t, r, WithRelay(r.http.URL))
	var allowed atomic.Bool
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(),
		WithAuthorize(func(k key.PublicKey, _ string) error {
			if k == friend.Key() || allowed.Load() {
				return nil
			}
			return errors.New("revoked")
		}))
	sessions, err := server.ListenSession("sessions/1")
	if err != nil {
		t.Fatal(err)
	}
	conns, err := server.Listen("conns/1")
	if err != nil {
		t.Fatal(err)
	}
	listenOn(t, server)
	kept, err := friend.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := echo(ctx, kept, []byte("hello")); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var accepted []*Session // from the peer
	add := func(s *Session) {
		mu.Lock()
		accepted = append(accepted, s)
		mu.Unlock()
	}
	open := func() (n int) {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range accepted {
			if s.Context().Err() == nil {
				n++
			}
		}
		return n
	}
	go func() {
		for {
			s, err := sessions.Accept(context.Background())
			if err != nil {
				return
			}
			add(s)
		}
	}()
	go func() {
		for {
			c, err := conns.AcceptConn()
			if err != nil {
				return
			}
			add(c.session)
		}
	}()
	// Few enough for calls not to reach their limit.
	dialCtx, stop := context.WithCancel(ctx)
	var dialers sync.WaitGroup
	defer dialers.Wait()
	defer stop()
	for i := range 6 {
		dialers.Go(func() {
			for dialCtx.Err() == nil {
				if i%2 == 0 {
					if s, err := peer.DialSession(dialCtx, server.Key().String(), "sessions/1"); err == nil {
						<-s.Context().Done()
					}
				} else if c, err := peer.DialContext(dialCtx, server.Key().String(), "conns/1"); err == nil {
					<-c.session.Context().Done()
				}
			}
		})
	}

	for range 300 {
		allowed.Store(true)
		time.Sleep(time.Duration(rand.IntN(4000)) * time.Microsecond)
		allowed.Store(false)
		server.Disconnect(peer.Key())
		if n := open(); n > 0 {
			t.Fatalf("%d sessions open after Disconnect", n)
		}
		// Those that end take a moment to stop. The friend's is the last one.
		eventually(t, ctx, "hole punching with the peer stops", func() bool { return punchers(server) == 1 })
		time.Sleep(2 * time.Millisecond)
		if n := open(); n > 0 {
			t.Fatalf("%d sessions opened while revoked", n)
		}
		if n := punchers(server); n != 1 {
			t.Fatalf("%d connections are looking for a direct path while revoked", n-1)
		}
	}
	mu.Lock()
	n := len(accepted)
	mu.Unlock()
	if n < 50 {
		t.Errorf("only %d sessions were accepted, too few to test anything", n)
	}
	if err := echo(ctx, kept, []byte("hello")); err != nil {
		t.Errorf("the friend's session: %v", err)
	}
}

// Dials of ours that complete at any moment around Disconnect.
func TestDialRacesWithDisconnect(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server := bindMinimal(t, r, WithRelay(r.http.URL))
	client := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN())
	listenOn(t, server)
	worked := 0
	for range 300 {
		dialed := make(chan *Session, 1)
		go func() {
			s, err := client.DialSession(ctx, server.Key().String(), testProtocol)
			if err != nil && !errors.Is(err, net.ErrClosed) {
				t.Errorf("got %v, want net.ErrClosed", err)
			}
			dialed <- s
		}()
		// Only a dial that has begun is ended.
		eventually(t, ctx, "the dial begins", func() bool { return openWith(client, server.Key()) > 0 })
		time.Sleep(time.Duration(rand.IntN(2000)) * time.Microsecond)
		client.Disconnect(server.Key())
		if s := <-dialed; s != nil {
			worked++
			if s.Context().Err() == nil {
				t.Fatal("a session is open after Disconnect")
			}
		}
		if n := openWith(client, server.Key()); n > 0 {
			t.Fatalf("%d connections are open after Disconnect", n)
		}
	}
	eventually(t, ctx, "hole punching stops", func() bool { return punchers(client) == 0 })
	t.Logf("%d of 300 dials had completed", worked)
}

func TestDisconnectFromManyGoroutines(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server, client := bind(t, r), bind(t, r)
	listenOn(t, server)
	var sessions []*Session
	for range 20 {
		s, err := client.DialSession(ctx, server.Key().String(), testProtocol)
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
	}
	var wg sync.WaitGroup
	for _, s := range sessions {
		wg.Go(func() {
			client.Disconnect(server.Key())
			if s.Context().Err() == nil {
				t.Error("still open after Disconnect")
			}
		})
	}
	wg.Go(func() { client.Close() })
	wg.Wait()
}
