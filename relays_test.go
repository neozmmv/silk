package silk

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neozmmv/silk/relay"
)

// deadRelay returns the URL of a relay that is down.
func deadRelay(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

func TestBindNeedsOneWorkingRelay(t *testing.T) {
	r := startRelay(t)
	start := time.Now()
	ep := bindMinimal(t, r, WithRelay(deadRelay(t), r.http.URL))
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the dead relay held up Bind for %v", d)
	}
	if _, err := ep.ListenSession(testProtocol); err != nil {
		t.Fatal(err)
	}
	if _, err := Bind(testContext(t), Minimal(), WithRelay(deadRelay(t), deadRelay(t))); err == nil {
		t.Fatal("bound without any working relay")
	}
	url := r.http.URL
	if _, err := Bind(testContext(t), Minimal(), WithRelay(url+"/1", url+"/2", url+"/3", url+"/4", url+"/5")); err == nil {
		t.Fatal("accepted too many relays")
	}
}

func TestListenerStaysReachableWhenARelayFails(t *testing.T) {
	ctx := testContext(t)
	first, second := startRelay(t), startRelay(t)
	records := newMemory()
	server := bindMinimal(t, first, WithRelay(first.http.URL, second.http.URL), WithLookup(records))
	listenOn(t, server)
	records.waitFor(t, server.Key())

	dial := func(when string) string {
		t.Helper()
		client := bindMinimal(t, first, WithLookup(records))
		start := time.Now()
		conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: dialing took %v", when, d)
		}
		if err := echo(ctx, conn, []byte("hello")); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		return conn.quic.RemoteAddr().(peerAddr).relay
	}
	firstUsed := dial("both relays up")
	if want, _ := relay.ParseURL(first.http.URL); firstUsed != want.String() {
		t.Errorf("used %s, want the first relay", firstUsed)
	}

	// The record still lists both, so nothing has to be published again.
	first.relay.Load().Close()
	if dial("first relay down") == firstUsed {
		t.Error("still used the relay that is down")
	}
}

func TestDefaultRelaysAreOnlyUsedToListen(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	records := newMemory()
	fallback := func(url string) Option {
		return func(c *config) { c.fallbackRelays = []string{url} }
	}

	// Not an error if they are down, because the endpoint may not need them.
	down := bindLocal(t, localMemory{newMemory()}, fallback(deadRelay(t)))
	start := time.Now()
	if _, err := down.ListenSession(testProtocol); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Listen waited %v for a relay that is down", d)
	}

	server := bindMinimal(t, r, fallback(r.http.URL), WithLookup(records))
	if n := len(server.packets.links); n != 0 {
		t.Fatalf("connected to %d relays before listening", n)
	}
	listenOn(t, server)
	records.waitFor(t, server.Key())
	conn, err := bindMinimal(t, r, WithLookup(records)).DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := echo(ctx, conn, []byte("hello")); err != nil {
		t.Fatal(err)
	}
}

func TestHomeRelayThatStartsLater(t *testing.T) {
	r := startRelay(t)
	up := r.relay.Load()
	closed := relay.NewServer()
	closed.Close() // answers "503 Service Unavailable"
	r.relay.Store(closed)

	records := newMemory()
	server := bindMinimal(t, r, func(c *config) { c.fallbackRelays = []string{r.http.URL} }, WithLookup(records))
	listenOn(t, server)
	time.Sleep(100 * time.Millisecond)
	if _, err := records.Resolve(testContext(t), server.Key()); err == nil {
		t.Fatal("published although no relay works")
	}
	r.relay.Store(up)
	records.waitFor(t, server.Key())
}
