package silk

import (
	"context"
	"crypto/x509"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/lookup"
	"github.com/neozmmv/silk/relay"
)

// memory is a lookup shared by the endpoints of one test.
type memory struct {
	mu      sync.Mutex
	records map[key.PublicKey]lookup.Info
}

func newMemory() *memory { return &memory{records: map[key.PublicKey]lookup.Info{}} }

func (m *memory) Publish(_ context.Context, k key.Key, info lookup.Info) error {
	m.setInfo(k.Public(), info)
	return nil
}

func (m *memory) set(pk key.PublicKey, relay string) {
	m.setInfo(pk, lookup.Info{Relays: []string{relay}})
}

func (m *memory) setInfo(pk key.PublicKey, info lookup.Info) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[pk] = info
}

func (m *memory) Resolve(_ context.Context, pk key.PublicKey) (lookup.Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.records[pk]
	if !ok {
		return info, lookup.ErrNotFound
	}
	return info, nil
}

func (m *memory) Close() error { return nil }

func (m *memory) waitFor(t *testing.T, pk key.PublicKey) {
	t.Helper()
	for range 200 {
		if _, err := m.Resolve(context.Background(), pk); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the listener was never published")
}

// bindMinimal binds without a preset's relay or lookups.
func bindMinimal(t *testing.T, trusted *testRelay, opts ...Option) *Endpoint {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(trusted.http.Certificate())
	ep, err := Bind(testContext(t), append([]Option{Minimal(), WithRootCAs(pool)}, opts...)...)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	t.Cleanup(func() { ep.Close() })
	return ep
}

func TestDialFindsPeerOnAnotherRelay(t *testing.T) {
	ctx := testContext(t)
	serverRelay, clientRelay := startRelay(t), startRelay(t)
	records := newMemory()

	server := bindMinimal(t, serverRelay, WithRelay(serverRelay.http.URL), WithLookup(records))
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	records.waitFor(t, server.Key())

	clients := map[string]*Endpoint{
		"client without a relay":    bindMinimal(t, serverRelay, WithLookup(records)),
		"client on a different one": bindMinimal(t, serverRelay, WithRelay(clientRelay.http.URL), WithLookup(records)),
	}
	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
			if err != nil {
				t.Fatal(err)
			}
			accepted, err := ln.Accept(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// The relay sees a throwaway key, but the peer sees the real one.
			if accepted.RemoteKey() != client.Key() {
				t.Fatal("server sees the wrong key")
			}
			if addr := accepted.quic.RemoteAddr().(peerAddr); addr.key == client.Key() {
				t.Fatal("the client used its real key on someone else's relay")
			}
			go func() {
				if s, err := accepted.AcceptStream(ctx); err == nil {
					buf := make([]byte, 5)
					s.Read(buf)
					s.Write(buf)
					s.CloseWrite()
				}
			}()
			if err := echo(ctx, conn, []byte("hello")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestForeignLinkIsReusedAndReleased(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	records := newMemory()
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithLookup(records))
	if _, err := server.ListenSession(testProtocol); err != nil {
		t.Fatal(err)
	}
	records.waitFor(t, server.Key())
	client := bindMinimal(t, r, WithLookup(records))

	link := func() (count, users int) {
		client.packets.mu.Lock()
		defer client.packets.mu.Unlock()
		for _, l := range client.packets.links {
			users += l.users
		}
		return len(client.packets.links), users
	}
	var conns []*Session
	for range 3 {
		conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	if count, users := link(); count != 1 || users != 3 {
		t.Fatalf("got %d links with %d users, want 1 with 3", count, users)
	}
	for _, conn := range conns {
		conn.Close()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, users := link(); users == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the link is still in use after its connections closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDialLookupErrors(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	records := newMemory()
	client := bindMinimal(t, r, WithLookup(records))

	if _, err := client.DialSession(ctx, newKey(t).Public().String(), testProtocol); !errors.Is(err, ErrPeerNotFound) || !errors.Is(err, lookup.ErrNotFound) {
		t.Errorf("unknown peer: got %v, want ErrPeerNotFound", err)
	}

	offline := newKey(t).Public()
	records.set(offline, r.http.URL)
	if _, err := client.DialSession(ctx, offline.String(), testProtocol); !errors.Is(err, ErrPeerOffline) {
		t.Errorf("offline peer: got %v, want ErrPeerOffline", err)
	}

	bad := newKey(t).Public()
	records.set(bad, "http://insecure.example.com")
	if _, err := client.DialSession(ctx, bad.String(), testProtocol); !errors.Is(err, relay.ErrInvalidURL) {
		t.Errorf("http relay in record: got %v, want ErrInvalidURL", err)
	}

	if _, err := client.ListenSession(testProtocol); !errors.Is(err, ErrNoRelay) {
		t.Errorf("listen without a relay: got %v, want ErrNoRelay", err)
	}
}

// slow is a lookup that only answers when its context ends.
type slow struct{ *memory }

func (slow) Resolve(ctx context.Context, _ key.PublicKey) (lookup.Info, error) {
	<-ctx.Done()
	return lookup.Info{}, ctx.Err()
}

func (slow) Publish(ctx context.Context, _ key.Key, _ lookup.Info) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestSlowLookupDoesNotHoldAnythingUp(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	records := newMemory()
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithLookup(records, slow{records}))
	if _, err := server.ListenSession(testProtocol); err != nil {
		t.Fatal(err)
	}
	records.waitFor(t, server.Key())

	start := time.Now()
	client := bindMinimal(t, r, WithLookup(slow{records}, records))
	if _, err := client.DialSession(ctx, server.Key().String(), testProtocol); err != nil {
		t.Fatal(err)
	}
	client.Close()
	server.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %v", d)
	}

	// Closing the endpoint must end a dial that is still looking.
	waiting := bindMinimal(t, r, WithLookup(slow{records}))
	dialErr := make(chan error, 1)
	go func() {
		_, err := waiting.DialSession(ctx, server.Key().String(), testProtocol)
		dialErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	waiting.Close()
	select {
	case <-dialErr:
	case <-time.After(3 * time.Second):
		t.Fatal("Dial kept waiting after Close")
	}
}

func TestPresets(t *testing.T) {
	apply := func(opts ...Option) config {
		var c config
		for _, opt := range opts {
			opt(&c)
		}
		return c
	}
	const url = "https://relay.example.com"
	tests := []struct {
		name                      string
		cfg                       config
		relays, fallback, lookups int
	}{
		{"Default", apply(Default()), 0, len(DefaultRelays), 3},
		{"Default with relays", apply(Default(), WithRelay(url, url)), 2, len(DefaultRelays), 3},
		{"LAN", apply(LAN()), 0, 0, 1},
		{"DHTOnly", apply(DHTOnly()), 0, 0, 1},
		{"RelayOnly replaces Default", apply(Default(), RelayOnly(url)), 1, 0, 0},
		{"Minimal", apply(Minimal()), 0, 0, 0},
		{"Minimal with lookup", apply(Minimal(), WithLookup(DHT())), 0, 0, 1},
	}
	for _, tt := range tests {
		c := tt.cfg
		if len(c.relays) != tt.relays || len(c.fallbackRelays) != tt.fallback || len(c.lookups) != tt.lookups {
			t.Errorf("%s: got %d relays, %d fallback relays and %d lookups",
				tt.name, len(c.relays), len(c.fallbackRelays), len(c.lookups))
		}
	}
	if _, err := parseRelays(DefaultRelays); err != nil {
		t.Errorf("DefaultRelays: %v", err)
	}
}
