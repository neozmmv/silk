package lookup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
	"golang.org/x/time/rate"

	"github.com/neozmmv/silk/key"
)

var testInfo = Info{Relays: []string{"https://a.example.com/relay", "https://b.example.com/relay"}}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func newKey(t *testing.T) key.Key {
	t.Helper()
	k, err := key.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestPkarrName(t *testing.T) {
	// Both ends of the alphabet, and pkarr's 52-character length.
	var zero, ones key.PublicKey
	for i := range ones {
		ones[i] = 0xff
	}
	if got := pkarrName(zero); got != strings.Repeat("y", 52) {
		t.Errorf("zero key: got %q", got)
	}
	if got := pkarrName(ones); got != strings.Repeat("9", 51)+"o" {
		t.Errorf("0xff key: got %q", got)
	}
}

func TestRecordRoundTrip(t *testing.T) {
	k := newKey(t)
	r, err := newRecord(k, testInfo, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err = unmarshalRecord(r.marshal())
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.open(k.Public())
	if err != nil || !slices.Equal(got.Relays, testInfo.Relays) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := r.open(newKey(t).Public()); !errors.Is(err, errInvalidRecord) {
		t.Fatalf("another peer's record: got %v, want errInvalidRecord", err)
	}
}

func TestRecordRejectsAnyChange(t *testing.T) {
	k := newKey(t)
	r, err := newRecord(k, testInfo, 0)
	if err != nil {
		t.Fatal(err)
	}
	data := r.marshal()
	for i := range data {
		changed := bytes.Clone(data)
		changed[i] ^= 1
		r, err := unmarshalRecord(changed)
		if err != nil {
			continue
		}
		if _, err := r.open(k.Public()); err == nil {
			t.Fatalf("a change to byte %d was accepted", i)
		}
	}
}

func TestRecordTimestampAlwaysGrows(t *testing.T) {
	future := time.Now().Add(time.Hour).UnixMicro()
	r, err := newRecord(newKey(t), testInfo, future)
	if err != nil {
		t.Fatal(err)
	}
	if r.timestamp <= future {
		t.Fatal("timestamp is not newer than the last one")
	}
}

func TestRecordInvalidRelays(t *testing.T) {
	const url = "https://relay.example.com/relay"
	for name, relays := range map[string][]string{
		"none":     nil,
		"empty":    {""},
		"too long": {"https://" + strings.Repeat("a", 300)},
		"too many": {url, url, url, url, url},
	} {
		if _, err := newRecord(newKey(t), Info{Relays: relays}, 0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The longest allowed relays must still fit in one DHT item.
func TestLargestRecordFits(t *testing.T) {
	url := "https://" + strings.Repeat("a", 200)
	if _, err := newRecord(newKey(t), Info{Relays: []string{url, url, url, url}}, 0); err != nil {
		t.Fatal(err)
	}
}

func FuzzDecodePacket(f *testing.F) {
	k, err := key.Generate()
	if err != nil {
		f.Fatal(err)
	}
	r, err := newRecord(k, testInfo, 0)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(r.packet)
	f.Fuzz(func(t *testing.T, packet []byte) {
		decodePacket(k.Public(), packet) // must not panic
	})
}

// startPkarr runs an in-memory pkarr relay.
func startPkarr(t *testing.T) string {
	t.Helper()
	var mu sync.Mutex
	records := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			records[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if data, ok := records[r.URL.Path]; ok {
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestPkarr(t *testing.T) {
	ctx := testContext(t)
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "broken", http.StatusInternalServerError)
	}))
	defer broken.Close()

	// One broken relay must not matter while another one works.
	p := Pkarr(broken.URL, startPkarr(t))
	defer p.Close()
	k := newKey(t)
	if err := p.Publish(ctx, k, testInfo); err != nil {
		t.Fatal(err)
	}
	if got, err := p.Resolve(ctx, k.Public()); err != nil || !slices.Equal(got.Relays, testInfo.Relays) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := p.Resolve(ctx, newKey(t).Public()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: got %v, want ErrNotFound", err)
	}

	allBroken := Pkarr(broken.URL)
	defer allBroken.Close()
	if err := allBroken.Publish(ctx, k, testInfo); err == nil {
		t.Fatal("publish succeeded without storing anything")
	}
}

func TestPkarrRejectsForgedRecord(t *testing.T) {
	r, err := newRecord(newKey(t), testInfo, 0) // signed by someone else
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(r.marshal())
	}))
	defer srv.Close()
	p := Pkarr(srv.URL)
	defer p.Close()
	if _, err := p.Resolve(testContext(t), newKey(t).Public()); err == nil {
		t.Fatal("a forged record was accepted")
	}
}

// startDHT runs a small DHT on this machine and returns its addresses.
func startDHT(t *testing.T, nodes int) []string {
	t.Helper()
	var addrs []string
	for range nodes {
		conn, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		cfg := dht.NewDefaultServerConfig()
		cfg.Conn = conn
		cfg.Logger = quietLogger()
		// The default limit is shared by the whole process, and nodes over
		// it silently skip replies.
		cfg.SendLimiter = rate.NewLimiter(rate.Inf, 0)
		known := append([]string(nil), addrs...)
		cfg.StartingNodes = func() ([]dht.Addr, error) {
			if len(known) == 0 {
				return nil, nil
			}
			return dht.ResolveHostPorts(known)
		}
		s, err := dht.NewServer(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		addrs = append(addrs, conn.LocalAddr().String())
	}
	return addrs
}

func TestDHT(t *testing.T) {
	ctx := testContext(t)
	nodes := startDHT(t, 5)
	k := newKey(t)

	publisher := DHT(nodes...)
	defer publisher.Close()
	if err := publisher.Publish(ctx, k, testInfo); err != nil {
		t.Fatal(err)
	}
	// A separate instance, so nothing can come from local memory.
	resolver := DHT(nodes...)
	defer resolver.Close()
	if got, err := resolver.Resolve(ctx, k.Public()); err != nil || !slices.Equal(got.Relays, testInfo.Relays) {
		t.Fatalf("got %+v, %v", got, err)
	}

	updated := Info{Relays: []string{"https://other.example.com/relay"}}
	if err := publisher.Publish(ctx, k, updated); err != nil {
		t.Fatal(err)
	}
	if got, err := resolver.Resolve(ctx, k.Public()); err != nil || !slices.Equal(got.Relays, updated.Relays) {
		t.Fatalf("after update: got %+v, %v", got, err)
	}

	if _, err := resolver.Resolve(ctx, newKey(t).Public()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: got %v, want ErrNotFound", err)
	}
}

// Anyone can send packets to a DHT node. Decoding deeply nested ones must not
// cost much, nor stop it from working.
func TestDHTSurvivesNestedPackets(t *testing.T) {
	const depth = 4000 // the most that fits in the UDP packets that macOS sends
	lists := strings.Repeat("l", depth) + strings.Repeat("e", depth)
	id := "2:id20:" + strings.Repeat("x", 20)
	packets := map[string]string{
		"only lists":  lists,
		"never ends":  strings.Repeat("l", 2*depth),
		"stored item": "d1:rd" + id + "1:v" + lists + "e1:t1:a1:y1:re",
		"query":       "d1:ad" + id + "1:v" + lists + "e1:q3:put1:t1:a1:y1:qe",
	}
	for name, p := range packets {
		var msg krpc.Msg
		if err := bencode.Unmarshal([]byte(p), &msg); err == nil {
			t.Errorf("%s: decoded %d nested lists, want an error", name, depth)
		}
	}

	ctx := testContext(t)
	nodes := startDHT(t, 5)
	d := DHT(nodes...).(*dhtLookup)
	defer d.Close()
	k := newKey(t)
	if err := d.Publish(ctx, k, testInfo); err != nil {
		t.Fatal(err)
	}

	_, port, err := net.SplitHostPort(d.server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Both our own node and those that it asks.
	for _, addr := range append([]string{net.JoinHostPort("127.0.0.1", port)}, nodes...) {
		conn, err := net.Dial("udp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for range 20 {
			for name, p := range packets {
				if _, err := conn.Write([]byte(p)); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
		}
	}

	if got, err := d.Resolve(ctx, k.Public()); err != nil || !slices.Equal(got.Relays, testInfo.Relays) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := d.Publish(ctx, newKey(t), testInfo); err != nil {
		t.Fatal(err)
	}
}

func TestDHTClosed(t *testing.T) {
	d := DHT("127.0.0.1:1")
	d.Close()
	if _, err := d.Resolve(testContext(t), newKey(t).Public()); !errors.Is(err, errClosed) {
		t.Fatalf("got %v, want errClosed", err)
	}
}
