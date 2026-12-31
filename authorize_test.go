package silk

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/neozmmv/silk/key"
)

// call is one use of the function given to WithAuthorize.
type call struct {
	peer     key.PublicKey
	protocol string
}

// recorder remembers what an authorize function was called with.
type recorder struct {
	mu    sync.Mutex
	calls []call
}

func (r *recorder) wrap(authorize func(key.PublicKey, string) error) func(key.PublicKey, string) error {
	return func(peer key.PublicKey, protocol string) error {
		r.mu.Lock()
		r.calls = append(r.calls, call{peer, protocol})
		r.mu.Unlock()
		return authorize(peer, protocol)
	}
}

func (r *recorder) has(c call) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.calls, c)
}

func allowAll(key.PublicKey, string) error { return nil }

// usesUDP reports whether hole punching has started on an endpoint.
func usesUDP(e *Endpoint) bool {
	e.packets.mu.Lock()
	defer e.packets.mu.Unlock()
	return e.packets.udp != nil
}

// A stranger dials first and a friend second. The first connection to be
// accepted must be the friend's, with every kind of path and connection.
func TestRefusedPeerNeverReachesAccept(t *testing.T) {
	r := startRelay(t)
	paths := map[string]func(t *testing.T) func(...Option) *Endpoint{
		"relay": func(t *testing.T) func(...Option) *Endpoint {
			return func(opts ...Option) *Endpoint { return bind(t, r, opts...) }
		},
		"direct": func(t *testing.T) func(...Option) *Endpoint {
			records := localMemory{newMemory()}
			return func(opts ...Option) *Endpoint { return bindLocal(t, records, opts...) }
		},
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			ctx := testContext(t)
			newEndpoint := path(t)
			stranger, friend := newEndpoint(), newEndpoint()
			var asked recorder
			server := newEndpoint(WithAuthorize(asked.wrap(AllowKeys(friend.Key()))))
			peer := server.Key().String()

			sessions, err := server.ListenSession("sessions/1")
			if err != nil {
				t.Fatal(err)
			}
			conns, err := server.Listen("conns/1")
			if err != nil {
				t.Fatal(err)
			}
			if name == "direct" {
				for _, l := range server.lookups {
					l.(localMemory).waitFor(t, server.Key())
				}
			}

			// Dialing may work, but then the connection must end.
			if s, err := stranger.DialSession(ctx, peer, "sessions/1"); err == nil {
				select {
				case <-s.Context().Done():
				case <-ctx.Done():
					t.Fatal("the stranger's session stayed open")
				}
			}
			if c, err := stranger.DialContext(ctx, peer, "conns/1"); err == nil {
				if _, err := c.Read(make([]byte, 1)); err == nil || err == io.EOF {
					t.Fatalf("the stranger's connection: got %v, want an error", err)
				}
			}

			if _, err := friend.DialSession(ctx, peer, "sessions/1"); err != nil {
				t.Fatal(err)
			}
			s, err := sessions.Accept(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if s.RemoteKey() != friend.Key() {
				t.Error("accepted a session from the stranger")
			}
			if _, err := friend.DialContext(ctx, peer, "conns/1"); err != nil {
				t.Fatal(err)
			}
			c, err := conns.AcceptConn()
			if err != nil {
				t.Fatal(err)
			}
			if c.RemoteKey() != friend.Key() {
				t.Error("accepted a connection from the stranger")
			}

			for _, want := range []call{
				{stranger.Key(), "sessions/1"}, {stranger.Key(), "conns/1"},
				{friend.Key(), "sessions/1"}, {friend.Key(), "conns/1"},
			} {
				if !asked.has(want) {
					t.Errorf("the function never got %v", want)
				}
			}

			// Only incoming connections are checked.
			listenOn(t, stranger)
			if name == "direct" {
				for _, l := range server.lookups {
					l.(localMemory).waitFor(t, stranger.Key())
				}
			}
			out, err := server.DialSession(ctx, stranger.Key().String(), testProtocol)
			if err != nil {
				t.Fatal(err)
			}
			if err := echo(ctx, out, []byte("hello")); err != nil {
				t.Errorf("a connection we dialed: %v", err)
			}
		})
	}
}

// dialAndWaitForAddrs behaves like a modified peer that only wants to learn a
// listener's addresses through hole punching.
func dialAndWaitForAddrs(t *testing.T, r *testRelay, server *Endpoint, k key.Key, alpn string) (punchMessage, error) {
	t.Helper()
	ctx := testContext(t)
	// Without hole punching of its own, which would read the message first.
	client := bindMinimal(t, r, WithRelay(r.http.URL), WithKey(k))
	addr := peerAddr{server.Key(), r.http.URL + "/relay"}
	qc, err := client.transport.Dial(ctx, addr, clientTLS(client.cert, server.Key(), alpn), quicConfig)
	if err != nil {
		return punchMessage{}, err
	}
	in, err := qc.AcceptUniStream(ctx)
	if err != nil {
		return punchMessage{}, err
	}
	return readPunchMessage(in)
}

func TestRefusedPeerGetsNoAddresses(t *testing.T) {
	r := startRelay(t)
	friend := newKey(t)
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(),
		WithAuthorize(AllowKeys(friend.Public())))
	listenOn(t, server)

	m, err := dialAndWaitForAddrs(t, r, server, newKey(t), testProtocol)
	wantCode(t, err, codeUnauthorized)
	if len(m.Addrs) > 0 {
		t.Errorf("a refused peer got the addresses %v", m.Addrs)
	}
	if usesUDP(server) {
		t.Error("hole punching started for a refused peer")
	}

	// The same must find the addresses when allowed, or this proves nothing.
	m, err = dialAndWaitForAddrs(t, r, server, friend, testProtocol)
	if err != nil || len(m.Addrs) == 0 {
		t.Errorf("allowed peer: got addresses %v and error %v", m.Addrs, err)
	}
}

// wantCode checks that the other side closed the connection with a code.
func wantCode(t *testing.T, err error, code quic.ApplicationErrorCode) {
	t.Helper()
	app, ok := errors.AsType[*quic.ApplicationError](err)
	if !ok || !app.Remote || app.ErrorCode != code {
		t.Errorf("got %v, want the other side to close with code %d", err, code)
	}
}

// wantRefusedInHandshake checks for the TLS alert, 42, that VerifyConnection
// causes. After the handshake, silk would close with an application error.
func wantRefusedInHandshake(t *testing.T, err error) {
	t.Helper()
	terr, ok := errors.AsType[*quic.TransportError](err)
	if !ok || !terr.Remote || terr.ErrorCode != 0x100+42 {
		t.Errorf("got %v, want a refusal during the handshake", err)
	}
	if ok && terr.ErrorMessage != "" {
		t.Errorf("the peer was told %q", terr.ErrorMessage)
	}
}

// Every listener offers noProtocol, so a modified peer can ask for it.
func TestReservedProtocolIsRefused(t *testing.T) {
	r := startRelay(t)
	var asked recorder
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(),
		WithAuthorize(asked.wrap(allowAll)))
	listenOn(t, server)
	k := newKey(t)
	_, err := dialAndWaitForAddrs(t, r, server, k, noProtocol)
	wantRefusedInHandshake(t, err)
	if asked.has(call{k.Public(), noProtocol}) {
		t.Error("the application was asked about a reserved protocol")
	}
	if usesUDP(server) {
		t.Error("hole punching started")
	}
}

// zeroSigner makes valid signatures for the zero key, which has no secret.
type zeroSigner struct{}

func (zeroSigner) Public() crypto.PublicKey { return make(ed25519.PublicKey, ed25519.PublicKeySize) }

// A signature is valid if S*B = R + h*A, where h is a hash that includes R. A
// is the zero key, a point that multiplied by 4 disappears. So for one in every
// 4 values of R, it is enough to know S for R = S*B, as in any key pair.
func (z zeroSigner) Sign(_ io.Reader, msg []byte, _ crypto.SignerOpts) ([]byte, error) {
	order, _ := new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	for range 1000 {
		seed := make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		h := sha512.Sum512(seed) // how ed25519 makes a secret number from a seed
		s := h[:32]
		s[0] &= 248
		s[31] = s[31]&127 | 64
		slices.Reverse(s) // big.Int is big-endian
		n := new(big.Int).SetBytes(s)
		n.Mod(n, order).FillBytes(s)
		slices.Reverse(s)

		r := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
		sig := append(slices.Clone([]byte(r)), s...)
		if ed25519.Verify(z.Public().(ed25519.PublicKey), msg, sig) {
			return sig, nil
		}
	}
	return nil, errors.New("could not forge a signature")
}

func zeroKeyCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, zeroSigner{}.Public(), zeroSigner{})
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: zeroSigner{}}
}

// Anyone can sign as the zero key, so nobody may use it as an identity, even if
// the application expects it.
func TestZeroKeyIsRefused(t *testing.T) {
	var zero key.PublicKey

	t.Run("dialing us", func(t *testing.T) {
		ctx := testContext(t)
		r := startRelay(t)
		var asked recorder
		server, attacker := bind(t, r, WithAuthorize(asked.wrap(allowAll))), bind(t, r)
		listenOn(t, server)
		attacker.cert = zeroKeyCertificate(t)
		s, err := attacker.DialSession(ctx, server.Key().String(), testProtocol)
		if err == nil {
			_, err = s.AcceptStream(ctx)
		}
		wantRefusedInHandshake(t, err)
		if asked.has(call{zero, testProtocol}) {
			t.Error("the application was asked about the zero key")
		}
	})

	t.Run("dialed by us", func(t *testing.T) {
		ctx := testContext(t)
		records := localMemory{newMemory()}
		attacker, client := bindLocal(t, records), bindLocal(t, records)
		attacker.cert = zeroKeyCertificate(t)
		listenOn(t, attacker)
		records.waitFor(t, attacker.Key())
		info, err := records.Resolve(ctx, attacker.Key())
		if err != nil {
			t.Fatal(err)
		}
		records.setInfo(zero, info)
		if _, err := client.DialSession(ctx, zero.String(), testProtocol); err == nil {
			t.Error("connected to someone using the zero key")
		} else if ctx.Err() != nil {
			t.Errorf("not refused in time: %v", err)
		}
	})
}

// Someone who only copied a public key must not find out if it is allowed, so
// the answer is the same, and the application isn't asked.
func TestPretenderLearnsNothing(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	friend, other := newKey(t), newKey(t)
	var asked recorder
	server := bind(t, r, WithAuthorize(asked.wrap(AllowKeys(friend.Public()))))
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}

	answers := map[string]string{}
	for name, claimed := range map[string]key.Key{"allowed": friend, "not allowed": other} {
		cert, err := newCertificate(claimed) // public, anyone can copy it
		if err != nil {
			t.Fatal(err)
		}
		cert.PrivateKey = signer{newKey(t)}
		attacker := bind(t, r)
		attacker.cert = cert
		s, err := attacker.DialSession(ctx, server.Key().String(), testProtocol)
		if err == nil {
			_, err = s.AcceptStream(ctx)
		}
		terr, ok := errors.AsType[*quic.TransportError](err)
		if !ok || !terr.Remote || terr.ErrorCode != 0x100+51 { // decrypt_error
			t.Errorf("%s: got %v, want a refused signature", name, err)
		}
		answers[name] = fmt.Sprint(err)
		if asked.has(call{claimed.Public(), testProtocol}) {
			t.Errorf("%s: the application was asked about a key that wasn't proved", name)
		}
	}
	if answers["allowed"] != answers["not allowed"] {
		t.Errorf("the answer tells who is allowed: %q", answers)
	}
	if len(ln.backlog) > 0 {
		t.Error("someone without the secret key was accepted")
	}
}

// slowAuthorize allows everyone, but keeps the calls about some peers waiting
// until release is called.
type slowAuthorize struct {
	slow    key.PublicKey
	entered chan struct{} // gets a value when a slow call begins
	leave   chan struct{}
	release func()
}

func newSlowAuthorize(t *testing.T, slow key.PublicKey) *slowAuthorize {
	s := &slowAuthorize{slow: slow, entered: make(chan struct{}, 1000), leave: make(chan struct{})}
	s.release = sync.OnceFunc(func() { close(s.leave) })
	t.Cleanup(s.release)
	return s
}

func (s *slowAuthorize) authorize(peer key.PublicKey, _ string) error {
	if peer == s.slow {
		s.entered <- struct{}{}
		<-s.leave
	}
	return nil
}

// waitEntered waits for n slow calls to begin.
func (s *slowAuthorize) waitEntered(t *testing.T, ctx context.Context, n int) {
	t.Helper()
	for i := range n {
		select {
		case <-s.entered:
		case <-ctx.Done():
			t.Fatalf("only %d of %d calls began", i, n)
		}
	}
}

// eventually waits for something that happens in the background.
func eventually(t *testing.T, ctx context.Context, what string, done func() bool) {
	t.Helper()
	for !done() {
		if ctx.Err() != nil {
			t.Fatalf("never happened: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func openConns(e *Endpoint) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.conns)
}

func TestSlowAuthorizeDoesNotHoldOthersUp(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	slow, friend := bind(t, r), bind(t, r)
	auth := newSlowAuthorize(t, slow.Key())
	server := bind(t, r, WithAuthorize(auth.authorize))
	listenOn(t, server)
	peer := server.Key().String()

	dialFriend := func() error {
		s, err := friend.DialSession(ctx, peer, testProtocol)
		if err != nil {
			return err
		}
		defer s.Close()
		return echo(ctx, s, []byte("hello"))
	}

	var stuck []*Session
	for i := range maxAuthorizing {
		s, err := slow.DialSession(ctx, peer, testProtocol)
		if err != nil {
			t.Fatal(err)
		}
		stuck = append(stuck, s)
		auth.waitEntered(t, ctx, 1)
		if i == 0 {
			if err := dialFriend(); err != nil {
				t.Fatalf("while a call is waiting: %v", err)
			}
			eventually(t, ctx, "the friend's call ends", func() bool { return len(server.authorizing) == 1 })
		}
	}

	// No more calls are allowed now, and waiting for one could take forever.
	start := time.Now()
	wantCode(t, dialFriend(), codeRefused)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("it took %v to refuse", d)
	}

	auth.release()
	for _, s := range stuck {
		if err := echo(ctx, s, []byte("hello")); err != nil {
			t.Fatalf("after the calls ended: %v", err)
		}
	}
	eventually(t, ctx, "all calls end", func() bool { return len(server.authorizing) == 0 })
	if err := dialFriend(); err != nil {
		t.Errorf("after the calls ended: %v", err)
	}
}

func TestPeerLeavesDuringAuthorize(t *testing.T) {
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
	s.Close()
	eventually(t, ctx, "the server notices", func() bool { return openConns(server) == 0 })
	if n := len(server.authorizing); n != 1 {
		t.Errorf("%d calls counted while one is running", n)
	}

	auth.release()
	eventually(t, ctx, "the call ends", func() bool { return len(server.authorizing) == 0 })
	if len(ln.backlog) > 0 {
		t.Error("delivered a connection that had ended")
	}
	if usesUDP(server) {
		t.Error("hole punching started for a connection that had ended")
	}
}

func TestCloseDuringAuthorize(t *testing.T) {
	r := startRelay(t)
	// start leaves one call waiting.
	start := func(t *testing.T) (context.Context, *slowAuthorize, *Endpoint, *SessionListener, *Session) {
		ctx := testContext(t)
		client := bind(t, r)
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
		return ctx, auth, server, ln, s
	}
	finish := func(t *testing.T, ctx context.Context, auth *slowAuthorize, server *Endpoint, listeners ...*SessionListener) {
		t.Helper()
		auth.release()
		eventually(t, ctx, "the call ends", func() bool { return len(server.authorizing) == 0 })
		for _, ln := range listeners {
			if len(ln.backlog) > 0 {
				t.Error("delivered a connection after closing")
			}
		}
		if usesUDP(server) {
			t.Error("hole punching started after closing")
		}
	}

	t.Run("endpoint", func(t *testing.T) {
		ctx, auth, server, ln, s := start(t)
		closed := make(chan struct{})
		go func() {
			server.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("Close waits for the function")
		}
		_, err := s.AcceptStream(ctx)
		wantCode(t, err, codeOK) // told now, not after a timeout
		finish(t, ctx, auth, server, ln)
	})

	t.Run("listener", func(t *testing.T) {
		ctx, auth, server, ln, s := start(t)
		ln.Close()
		// A new one must not get what was meant for the old one.
		ln2, err := server.ListenSession(testProtocol)
		if err != nil {
			t.Fatal(err)
		}
		finish(t, ctx, auth, server, ln, ln2)
		_, err = s.AcceptStream(ctx)
		wantCode(t, err, codeRefused)
	})

	t.Run("by the function", func(t *testing.T) {
		ctx := testContext(t)
		var server *Endpoint
		returned := make(chan struct{})
		server = bind(t, r, WithAuthorize(func(key.PublicKey, string) error {
			defer close(returned)
			return server.Close()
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
		wantCode(t, err, codeOK)
		select {
		case <-returned:
		case <-ctx.Done():
			t.Fatal("closing the endpoint from the function never returned")
		}
		if len(ln.backlog) > 0 {
			t.Error("delivered a connection after closing")
		}
	})
}

func TestFullBacklogRevealsNoAddresses(t *testing.T) {
	r := startRelay(t)
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN())
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	ln.backlog = make(chan *Session) // always full
	server.mu.Unlock()
	_, err = dialAndWaitForAddrs(t, r, server, newKey(t), testProtocol)
	wantCode(t, err, codeRefused)
	if usesUDP(server) {
		t.Error("hole punching started for a connection that was refused")
	}
}

// Accepted connections wait to be authorized, but dialed ones don't.
func TestDialedConnectionsArePunchedAtOnce(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN())
	auth := newSlowAuthorize(t, client.Key())
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(), WithAuthorize(auth.authorize))
	listenOn(t, server)
	s, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if openConns(client) != 1 {
		t.Error("the dialed connection isn't tracked")
	}
	if !usesUDP(client) {
		t.Error("the dialer didn't start hole punching")
	}
	auth.waitEntered(t, ctx, 1)
	if usesUDP(server) {
		t.Error("the listener started before authorizing")
	}
	auth.release()
	waitDirect(t, s, true, 5*time.Second) // needs both sides
}

func TestAllowKeys(t *testing.T) {
	a, b, c := newKey(t).Public(), newKey(t).Public(), newKey(t).Public()
	list := []key.PublicKey{a, b, {}}
	authorize := AllowKeys(list...)
	list[0] = c // must change nothing

	for name, tt := range map[string]struct {
		authorize func(key.PublicKey, string) error
		peer      key.PublicKey
		allowed   bool
	}{
		"first":      {authorize, a, true},
		"second":     {authorize, b, true},
		"not listed": {authorize, c, false},
		"zero key":   {authorize, key.PublicKey{}, false},
		"empty list": {AllowKeys(), a, false},
	} {
		if err := tt.authorize(tt.peer, testProtocol); (err == nil) != tt.allowed {
			t.Errorf("%s: got %v, want allowed = %v", name, err, tt.allowed)
		}
	}
}

func TestWithAuthorizeNilIsAnError(t *testing.T) {
	r := startRelay(t)
	if ep, err := Bind(testContext(t), r.options(WithAuthorize(nil))...); err == nil {
		ep.Close()
		t.Error("nil would accept everyone")
	}
}

func TestLastWithAuthorizeCounts(t *testing.T) {
	r := startRelay(t)
	var first, last recorder
	server := bind(t, r, WithAuthorize(first.wrap(AllowKeys())), WithAuthorize(last.wrap(allowAll)))
	listenOn(t, server)
	client := bind(t, r)
	s, err := client.DialSession(context.Background(), server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := echo(testContext(t), s, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	c := call{client.Key(), testProtocol}
	if first.has(c) || !last.has(c) {
		t.Errorf("first was called: %v, last was called: %v", first.has(c), last.has(c))
	}
}
