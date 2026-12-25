package silk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/relay"
)

const testProtocol = "test/1"

// testRelay is an https relay that can be restarted at the same address.
type testRelay struct {
	http  *httptest.Server
	relay atomic.Pointer[relay.Server]
}

func startRelay(t *testing.T) *testRelay {
	t.Helper()
	r := &testRelay{}
	r.relay.Store(relay.NewServer(relay.WithRateLimit(1 << 30)))
	r.http = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.relay.Load().ServeHTTP(w, req)
	}))
	t.Cleanup(func() {
		r.relay.Load().Close()
		r.http.Close()
	})
	return r
}

// options returns the preset for this relay, trusting its test certificate.
func (r *testRelay) options(extra ...Option) []Option {
	pool := x509.NewCertPool()
	pool.AddCert(r.http.Certificate())
	return append([]Option{RelayOnly(r.http.URL), WithRootCAs(pool)}, extra...)
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func bind(t *testing.T, r *testRelay, extra ...Option) *Endpoint {
	t.Helper()
	ep, err := Bind(testContext(t), r.options(extra...)...)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	t.Cleanup(func() { ep.Close() })
	return ep
}

func newKey(t *testing.T) key.Key {
	t.Helper()
	k, err := key.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// serveEcho sends back whatever arrives on every stream.
func serveEcho(ln *Listener) {
	for {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		go func() {
			for {
				s, err := conn.AcceptStream(context.Background())
				if err != nil {
					return
				}
				go func() {
					defer s.Close()
					io.Copy(s, s)
				}()
			}
		}()
	}
}

// echo sends data on a new stream and checks that it comes back.
func echo(ctx context.Context, conn *Conn, data []byte) error {
	s, err := conn.OpenStream(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	go func() {
		s.Write(data)
		s.CloseWrite()
	}()
	got, err := io.ReadAll(s)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, data) {
		return fmt.Errorf("got %d bytes back, want the same %d", len(got), len(data))
	}
	return nil
}

func TestDialListen(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	serverKey, clientKey := newKey(t), newKey(t)

	ln, err := Listen(testProtocol, r.options(WithKey(serverKey))...)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ln.Key() != serverKey.Public() {
		t.Fatal("listener has the wrong key")
	}

	conn, err := Dial(ctx, ln.Key(), testProtocol, r.options(WithKey(clientKey))...)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := ln.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if conn.RemoteKey() != serverKey.Public() || accepted.RemoteKey() != clientKey.Public() {
		t.Fatal("a peer has the wrong remote key")
	}
	if accepted.Protocol() != testProtocol {
		t.Fatalf("protocol: got %q", accepted.Protocol())
	}

	// Closing one side must end the other promptly, with a clear error.
	conn.Close()
	if _, err := accepted.AcceptStream(ctx); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("after remote close: got %v, want net.ErrClosed", err)
	}
	// Dial's hidden endpoint must be gone too.
	if _, err := conn.owned.Listen("x"); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("dial's endpoint is still open: %v", err)
	}
}

func TestStreams(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	ln, err := bind(t, r).Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	go serveEcho(ln)
	conn, err := bind(t, r).Dial(ctx, ln.Key(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			data := make([]byte, i*20_000)
			rand.Read(data)
			if err := echo(ctx, conn, data); err != nil {
				t.Errorf("stream %d: %v", i, err)
			}
		})
	}
	wg.Wait()
}

func TestSeveralProtocols(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server, client := bind(t, r), bind(t, r)

	listeners := map[string]*Listener{}
	for _, p := range []string{"a/1", "b/1"} {
		ln, err := server.Listen(p)
		if err != nil {
			t.Fatal(err)
		}
		listeners[p] = ln
	}
	if _, err := server.Listen("a/1"); !errors.Is(err, ErrProtocolInUse) {
		t.Fatalf("got %v, want ErrProtocolInUse", err)
	}

	for p, ln := range listeners {
		if _, err := client.Dial(ctx, server.Key(), p); err != nil {
			t.Fatal(err)
		}
		if conn, err := ln.Accept(ctx); err != nil || conn.Protocol() != p {
			t.Fatalf("listener %q: got %v, %v", p, conn, err)
		}
	}

	if _, err := client.Dial(ctx, server.Key(), "other/1"); !errors.Is(err, ErrProtocolRefused) {
		t.Fatalf("got %v, want ErrProtocolRefused", err)
	}
	// With every listener closed, nothing may be accepted.
	for _, ln := range listeners {
		ln.Close()
	}
	if _, err := client.Dial(ctx, server.Key(), "a/1"); !errors.Is(err, ErrProtocolRefused) {
		t.Fatalf("got %v, want ErrProtocolRefused", err)
	}
}

func TestDialOfflinePeerFailsFast(t *testing.T) {
	r := startRelay(t)
	start := time.Now()
	_, err := bind(t, r).Dial(testContext(t), newKey(t).Public(), testProtocol)
	if !errors.Is(err, ErrPeerOffline) {
		t.Fatalf("got %v, want ErrPeerOffline", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestSurvivesRelayRestart(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	ln, err := bind(t, r).Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	go serveEcho(ln)
	conn, err := bind(t, r).Dial(ctx, ln.Key(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := echo(ctx, conn, []byte("before")); err != nil {
		t.Fatal(err)
	}

	old := r.relay.Swap(relay.NewServer())
	old.Close()

	if err := echo(ctx, conn, []byte("after")); err != nil {
		t.Fatalf("connection did not survive: %v", err)
	}
}

func TestDuplicateKeyClosesOlderEndpoint(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	k := newKey(t)
	ln, err := bind(t, r, WithKey(k)).Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	bind(t, r, WithKey(k))
	if _, err := ln.Accept(ctx); !errors.Is(err, relay.ErrReplaced) {
		t.Fatalf("got %v, want relay.ErrReplaced", err)
	}
}

func TestBindErrors(t *testing.T) {
	ctx := testContext(t)
	website := httptest.NewTLSServer(http.NotFoundHandler())
	defer website.Close()
	pool := x509.NewCertPool()
	pool.AddCert(website.Certificate())
	r := startRelay(t)

	tests := []struct {
		name string
		opts []Option
		want error
	}{
		{"no relay or lookup", []Option{Minimal()}, ErrNoRelay},
		{"http relay", []Option{RelayOnly("http://relay.example.com")}, relay.ErrInvalidURL},
		{"not a relay", []Option{RelayOnly(website.URL), WithRootCAs(pool)}, relay.ErrNotRelay},
		{"empty key", r.options(WithKey(key.Key{})), key.ErrEmptyKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Bind(ctx, tt.opts...); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

// A malicious relay can route packets anywhere, but it doesn't have the
// peer's secret key, so TLS must refuse whoever it connects us to.
func TestTLSRejectsWrongPeer(t *testing.T) {
	handshake := func(server, expected key.Key) error {
		serverCert, err := newCertificate(server)
		if err != nil {
			t.Fatal(err)
		}
		clientCert, err := newCertificate(newKey(t))
		if err != nil {
			t.Fatal(err)
		}
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		go tls.Server(b, serverTLS(serverCert, func() []string { return []string{testProtocol} })).Handshake()
		return tls.Client(a, clientTLS(clientCert, expected.Public(), testProtocol)).HandshakeContext(testContext(t))
	}

	k := newKey(t)
	if err := handshake(k, k); err != nil {
		t.Fatalf("right peer: %v", err)
	}
	if err := handshake(newKey(t), k); err == nil {
		t.Fatal("connected to an impostor")
	}
}

func TestEndpointClose(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	ep := bind(t, r)
	ln, err := ep.Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	acceptErr := make(chan error, 1)
	go func() {
		_, err := ln.Accept(ctx)
		acceptErr <- err
	}()
	start := time.Now()
	ep.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Close took %v", d)
	}
	if err := <-acceptErr; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept: got %v, want net.ErrClosed", err)
	}
	if _, err := ep.Dial(ctx, newKey(t).Public(), testProtocol); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Dial: got %v, want net.ErrClosed", err)
	}
}
