package lookup

import (
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/neozmmv/silk/internal/netaddr"
	"github.com/neozmmv/silk/key"
)

func TestMDNSMessages(t *testing.T) {
	peer := newKey(t).Public()
	lan := netip.MustParseAddr("192.168.1.5")
	v6 := netip.MustParseAddr("2001:db8::5")
	local := func() []netip.Addr { return []netip.Addr{lan, v6} }
	published := map[string]Info{mdnsName(peer): {
		Relays: testInfo.Relays,
		Addrs:  []netip.AddrPort{netip.MustParseAddrPort("[::]:4000"), netip.MustParseAddrPort("10.0.0.1:5000")},
	}}

	query, err := mdnsQuery(7, peer)
	if err != nil {
		t.Fatal(err)
	}
	answer := mdnsAnswer(query, published, local)
	info, ok := parseMDNSAnswer(answer, 7, peer)
	if !ok {
		t.Fatal("the answer was not understood")
	}
	want := []netip.AddrPort{netip.AddrPortFrom(lan, 4000), netip.AddrPortFrom(v6, 4000), netip.MustParseAddrPort("10.0.0.1:5000")}
	if !slices.Equal(info.Relays, testInfo.Relays) || !slices.Equal(info.Addrs, want) {
		t.Fatalf("got %+v", info)
	}

	if _, ok := parseMDNSAnswer(answer, 8, peer); ok {
		t.Error("accepted an answer to another question")
	}
	if _, ok := parseMDNSAnswer(answer, 7, newKey(t).Public()); ok {
		t.Error("accepted an answer about another peer")
	}
	if mdnsAnswer(answer, published, local) != nil {
		t.Error("answered an answer, which could go on forever")
	}
	other, err := mdnsQuery(7, newKey(t).Public())
	if err != nil {
		t.Fatal(err)
	}
	if mdnsAnswer(other, published, local) != nil {
		t.Error("answered a question about someone else")
	}
}

func TestExpandAddrsIPv4Only(t *testing.T) {
	local := func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("192.168.1.5"), netip.MustParseAddr("2001:db8::5")}
	}
	got := expandAddrs([]netip.AddrPort{netip.MustParseAddrPort("0.0.0.0:1")}, local)
	if len(got) != 1 || !got[0].Addr().Is4() {
		t.Fatalf("got %v", got)
	}
}

func FuzzMDNS(f *testing.F) {
	k, err := key.Generate()
	if err != nil {
		f.Fatal(err)
	}
	published := map[string]Info{mdnsName(k.Public()): testInfo}
	query, err := mdnsQuery(1, k.Public())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(query)
	f.Add(mdnsAnswer(query, published, netaddr.Local))
	f.Fuzz(func(t *testing.T, b []byte) { // must not panic
		mdnsAnswer(b, published, func() []netip.Addr { return nil })
		parseMDNSAnswer(b, 1, k.Public())
	})
}

// This one uses real multicast.
func TestMDNS(t *testing.T) {
	if len(multicastInterfaces()) == 0 {
		t.Skip("no network interface supports multicast")
	}
	ctx := testContext(t)
	k := newKey(t)
	publisher, resolver := MDNS(), MDNS()
	defer publisher.Close()
	defer resolver.Close()
	info := Info{Addrs: []netip.AddrPort{netip.MustParseAddrPort("[::]:4000")}}
	if err := publisher.Publish(ctx, k, info); err != nil {
		t.Fatal(err)
	}
	got, err := resolver.Resolve(ctx, k.Public())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Addrs) == 0 || got.Addrs[0].Port() != 4000 || got.Addrs[0].Addr().IsUnspecified() {
		t.Fatalf("got %+v", got)
	}

	start := time.Now()
	if _, err := resolver.Resolve(ctx, newKey(t).Public()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown peer: got %v, want ErrNotFound", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("gave up after %v", d)
	}
}
