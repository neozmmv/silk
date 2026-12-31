package silk

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/neozmmv/silk/key"
)

func refuseAll(key.PublicKey, string) error { return errors.New("not today") }

// wantUnauthorized checks an error from something that was already open.
func wantUnauthorized(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrUnauthorized) || !errors.Is(err, net.ErrClosed) {
		t.Errorf("%s: got %v, want ErrUnauthorized and net.ErrClosed", what, err)
	}
}

func TestDialReturnsErrUnauthorized(t *testing.T) {
	r := startRelay(t)
	records := localMemory{newMemory()}
	for name, bind := range map[string]func(...Option) *Endpoint{
		"relay":  func(opts ...Option) *Endpoint { return bind(t, r, opts...) },
		"direct": func(opts ...Option) *Endpoint { return bindLocal(t, records, opts...) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := testContext(t)
			server, client := bind(WithAuthorize(refuseAll)), bind()
			if _, err := server.Listen(testProtocol); err != nil {
				t.Fatal(err)
			}
			if name == "direct" {
				records.waitFor(t, server.Key())
			}
			_, err := client.DialContext(ctx, server.Key().String(), testProtocol)
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("got %v, want ErrUnauthorized", err)
			}
			if errors.Is(err, net.ErrClosed) {
				t.Errorf("%v looks like the end of a connection", err)
			}
			eventually(t, ctx, "the connection is forgotten", func() bool { return openConns(client) == 0 })
		})
	}
}

// Dial must not depend on the application calling Accept.
func TestDialDoesNotWaitForAccept(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server, client := bind(t, r, WithAuthorize(allowAll)), bind(t, r)
	if _, err := server.Listen(testProtocol); err != nil {
		t.Fatal(err)
	}
	for i := range maxPrepared + 5 {
		_, err := client.DialContext(ctx, server.Key().String(), testProtocol)
		if i < maxPrepared {
			if err != nil {
				t.Fatalf("connection %d: %v", i+1, err)
			}
			continue
		}
		if err == nil || ctx.Err() != nil {
			t.Fatalf("connection %d: got %v, want an immediate refusal", i+1, err)
		}
		wantCode(t, err, codeRefused)
		if errors.Is(err, ErrUnauthorized) {
			t.Error("a temporary refusal matches ErrUnauthorized")
		}
	}
}

func TestDialWaitsForTheDecision(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client := bind(t, r)
	auth := newSlowAuthorize(t, client.Key())
	server := bind(t, r, WithAuthorize(auth.authorize))
	ln, err := server.Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	dialed := make(chan error, 1)
	go func() {
		_, err := client.DialContext(ctx, server.Key().String(), testProtocol)
		dialed <- err
	}()
	auth.waitEntered(t, ctx, 1)
	select {
	case err := <-dialed:
		t.Fatalf("Dial returned %v before the decision", err)
	case <-time.After(200 * time.Millisecond):
	}
	auth.release()
	if err := <-dialed; err != nil {
		t.Fatal(err)
	}
	if _, err := ln.Accept(); err != nil {
		t.Fatal(err)
	}
}

// A listener can say that it confirms connections and never do it. Dial must
// still end with its context, and leave nothing behind.
func TestDialGivesUpWithoutConfirmation(t *testing.T) {
	r := startRelay(t)
	server := bind(t, r, WithAuthorize(allowAll))
	// Unlike Listen, this only accepts sessions, and nobody confirms anything.
	ln, err := server.listenSession(testProtocol, connPrefix)
	if err != nil {
		t.Fatal(err)
	}

	const limit = 300 * time.Millisecond
	dial := func(dial func(context.Context) error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		start := time.Now()
		if err := dial(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v, want context.DeadlineExceeded", err)
		}
		if d := time.Since(start); d > limit+2*time.Second {
			t.Errorf("Dial took %v", d)
		}
	}
	ctx := testContext(t)
	client := bind(t, r)
	forgotten := func() bool { return openConns(client) == 0 && openConns(server) == 0 }
	// The first connection starts goroutines that stay with the endpoint.
	first, err := client.dialSession(ctx, server.Key().String(), testProtocol, connPrefix)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	eventually(t, ctx, "both sides forget the first connection", forgotten)
	time.Sleep(100 * time.Millisecond)
	before := runtime.NumGoroutine()

	for range 3 {
		dial(func(ctx context.Context) error {
			_, err := client.DialContext(ctx, server.Key().String(), testProtocol)
			return err
		})
	}
	eventually(t, ctx, "both sides forget the connections", forgotten)
	eventually(t, ctx, "their goroutines end", func() bool { return runtime.NumGoroutine() <= before })
	if len(ln.backlog) == 0 {
		t.Error("no connection got to the listener, so this tested nothing")
	}

	// The package-level function must also close its private endpoint.
	dial(func(ctx context.Context) error {
		_, err := DialContext(ctx, server.Key().String(), testProtocol, r.options()...)
		return err
	})
	eventually(t, ctx, "the private endpoint ends", func() bool { return runtime.NumGoroutine() <= before })
}

// A listener can close a connection right after accepting it. Closing discards
// the report that confirms it, if the dialer hasn't read it yet.
func TestDialWorksIfTheListenerClosesAtOnce(t *testing.T) {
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
					c, err := ln.Accept()
					if err != nil {
						return
					}
					c.Close()
				}
			}()
			const attempts = 200
			failed := 0
			var last error
			check := func(c *Conn, err error) {
				if err == nil {
					_, err = c.Read(make([]byte, 1))
					c.Close()
				}
				if err != io.EOF {
					failed++
					last = err
				}
			}
			for range attempts {
				check(client.DialContext(ctx, server.Key().String(), testProtocol))
			}
			// Its private endpoint may close before Dial returns.
			check(DialContext(ctx, server.Key().String(), testProtocol, r.options()...))
			if failed > 0 {
				t.Errorf("%d of %d failed, the last with: %v", failed, attempts+1, last)
			}
		})
	}
}

func TestDialEndsWhenItsEndpointCloses(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client := bind(t, r)
	auth := newSlowAuthorize(t, client.Key())
	server := bind(t, r, WithAuthorize(auth.authorize))
	if _, err := server.Listen(testProtocol); err != nil {
		t.Fatal(err)
	}
	dialed := make(chan error, 1)
	go func() {
		_, err := client.DialContext(ctx, server.Key().String(), testProtocol)
		dialed <- err
	}()
	auth.waitEntered(t, ctx, 1)
	client.Close()
	if err := <-dialed; !errors.Is(err, net.ErrClosed) || errors.Is(err, ErrUnauthorized) || ctx.Err() != nil {
		t.Errorf("got %v, want net.ErrClosed", err)
	}
}

// Listeners before v0.3.0 never confirm, so Dial must not wait for them.
func TestDialDoesNotWaitForOldListeners(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server, client := bind(t, r), bind(t, r)
	// Nobody accepts from it, so nobody confirms anything.
	if _, err := server.listenSession(testProtocol, connPrefix); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DialContext(ctx, server.Key().String(), testProtocol); err != nil {
		t.Fatal(err)
	}
}

// Every other relay leads to the same peer, which has already decided.
func TestRefusalIsFinal(t *testing.T) {
	ctx := testContext(t)
	a, b := startRelay(t), startRelay(t)
	pool := x509.NewCertPool()
	pool.AddCert(a.http.Certificate())
	pool.AddCert(b.http.Certificate())
	opts := []Option{WithRootCAs(pool), WithRelay(a.http.URL, b.http.URL)}
	calls := make(chan struct{}, 100)
	server := bindMinimal(t, a, append(opts, WithAuthorize(func(key.PublicKey, string) error {
		calls <- struct{}{}
		// Longer than Dial takes to try the next relay, if it still would.
		time.Sleep(relayPatience + 500*time.Millisecond)
		return errors.New("no")
	}))...)
	client := bindMinimal(t, a, opts...)
	if _, err := server.Listen(testProtocol); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DialContext(ctx, server.Key().String(), testProtocol); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("got %v, want ErrUnauthorized", err)
	}
	if n := len(calls); n != 1 {
		t.Errorf("the peer had to decide %d times", n)
	}
}

func TestSessionMethodsReturnErrUnauthorized(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	client := bind(t, r)
	leave := make(chan struct{})
	server := bind(t, r, WithAuthorize(func(key.PublicKey, string) error {
		<-leave
		return errors.New("no")
	}))
	if _, err := server.ListenSession(testProtocol); err != nil {
		t.Fatal(err)
	}
	s, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	// Both work before the decision, so success proves nothing.
	stream, err := s.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}

	// Some are already waiting when the refusal arrives, others start later.
	reading, accepting := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := stream.Read(make([]byte, 1))
		reading <- err
	}()
	go func() {
		_, err := s.AcceptStream(ctx)
		accepting <- err
	}()
	close(leave)
	wantUnauthorized(t, "waiting Read", <-reading)
	wantUnauthorized(t, "waiting AcceptStream", <-accepting)
	<-s.Context().Done()

	_, err = s.OpenStream(ctx)
	wantUnauthorized(t, "OpenStream", err)
	_, err = s.AcceptStream(ctx)
	wantUnauthorized(t, "AcceptStream", err)
	_, err = stream.Read(make([]byte, 1))
	wantUnauthorized(t, "Read", err)
	_, err = stream.Write([]byte("hello"))
	wantUnauthorized(t, "Write", err)
	wantUnauthorized(t, "SetDeadline", stream.SetDeadline(time.Time{}))
	wantUnauthorized(t, "SetReadDeadline", stream.SetReadDeadline(time.Time{}))
	wantUnauthorized(t, "SetWriteDeadline", stream.SetWriteDeadline(time.Time{}))
	wantUnauthorized(t, "CloseWrite", stream.CloseWrite())
	_, err = stream.Write([]byte("hello"))
	wantUnauthorized(t, "Write after CloseWrite", err)
	wantUnauthorized(t, "Close", stream.Close())
	if err := s.Close(); err != nil {
		t.Errorf("Session.Close: %v", err)
	}
}

func TestConnMethodsReturnErrUnauthorized(t *testing.T) {
	a, b := connPair(t, startRelay(t))
	b.session.quic.CloseWithError(codeUnauthorized, "")
	<-a.session.Context().Done()
	_, err := a.Read(make([]byte, 1))
	wantUnauthorized(t, "Read", err)
	_, err = a.Write([]byte("hello"))
	wantUnauthorized(t, "Write", err)
	wantUnauthorized(t, "SetDeadline", a.SetDeadline(time.Time{}))
	wantUnauthorized(t, "CloseWrite", a.CloseWrite())
	wantUnauthorized(t, "Close", a.Close())
}

// Only code 4 is a decision about the peer.
func TestOtherCodesAreNotErrUnauthorized(t *testing.T) {
	a, b := connPair(t, startRelay(t))
	b.session.refuse()
	<-a.session.Context().Done()
	_, err := a.Read(make([]byte, 1))
	if err == nil || err == io.EOF || errors.Is(err, ErrUnauthorized) {
		t.Errorf("Read: got %v", err)
	}
	if err := a.CloseWrite(); errors.Is(err, ErrUnauthorized) {
		t.Errorf("CloseWrite: got %v", err)
	}
}

func TestOnlyConfirmingListenersSaySo(t *testing.T) {
	r := startRelay(t)
	extensions := func(der [][]byte) int {
		t.Helper()
		cert, err := x509.ParseCertificate(der[0])
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range cert.Extensions {
			if e.Id.Equal(confirmsOID) {
				n++
				if e.Critical {
					t.Error("older versions would refuse the certificate")
				}
			}
		}
		return n
	}
	plain, confirming := bind(t, r), bind(t, r, WithAuthorize(allowAll))
	if extensions(plain.acceptCert.Certificate) != 0 || extensions(plain.cert.Certificate) != 0 {
		t.Error("an endpoint that doesn't confirm says it does")
	}
	if extensions(confirming.acceptCert.Certificate) != 1 {
		t.Error("the listener doesn't say that it confirms")
	}
	if extensions(confirming.cert.Certificate) != 0 {
		t.Error("the certificate to dial with says it too")
	}
	// Older versions, made with Go too, can't read larger numbers.
	for _, n := range confirmsOID {
		if n > math.MaxInt32 {
			t.Errorf("%d in the identifier is too large", n)
		}
	}
}
