package silk

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/lookup"
)

// localMemory stands in for mDNS, so these tests don't depend on multicast.
// Addresses point to this machine.
type localMemory struct{ *memory }

func (localMemory) Local() {}

func (m localMemory) Publish(_ context.Context, k key.Key, info lookup.Info) error {
	for i, a := range info.Addrs {
		info.Addrs[i] = netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), a.Port())
	}
	m.setInfo(k.Public(), info)
	return nil
}

func listenOn(t *testing.T, ep *Endpoint) *SessionListener {
	t.Helper()
	ln, err := ep.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	go serveEcho(ln)
	return ln
}

func TestDirectWithoutRelay(t *testing.T) {
	ctx := testContext(t)
	records := localMemory{newMemory()}
	server, client := bindLocal(t, records), bindLocal(t, records)
	listenOn(t, server)
	records.waitFor(t, server.Key())

	conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if !conn.Direct() {
		t.Error("the connection is not direct")
	}
	if err := echo(ctx, conn, make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DialSession(ctx, server.Key().String(), "other/1"); !errors.Is(err, ErrProtocolRefused) {
		t.Errorf("got %v, want ErrProtocolRefused", err)
	}
}

func bindLocal(t *testing.T, records lookup.Lookup, opts ...Option) *Endpoint {
	t.Helper()
	ep, err := Bind(testContext(t), append([]Option{Minimal(), WithLookup(records)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ep.Close() })
	return ep
}

func TestDirectIsPreferredOverRelay(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	records := localMemory{newMemory()}
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithLookup(records))
	client := bindMinimal(t, r, WithRelay(r.http.URL), WithLookup(records))
	listenOn(t, server)
	records.waitFor(t, server.Key())
	for range 5 {
		conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
		if err != nil {
			t.Fatal(err)
		}
		if !conn.Direct() {
			t.Fatal("used the relay although a direct path works")
		}
	}
}

func TestRelayIsUsedWhenDirectFails(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	records := localMemory{newMemory()}
	server := bindMinimal(t, r, WithRelay(r.http.URL), WithLookup(newMemory()))
	listenOn(t, server)

	// A socket that never answers, like an address that is out of reach.
	silent, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	records.setInfo(server.Key(), lookup.Info{
		Relays: []string{r.http.URL},
		Addrs:  []netip.AddrPort{silent.LocalAddr().(*net.UDPAddr).AddrPort()},
	})

	client := bindMinimal(t, r, WithLookup(records))
	start := time.Now()
	conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if conn.Direct() {
		t.Error("connected directly to a silent address")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the dead address held up the relay for %v", d)
	}
	if err := echo(ctx, conn, []byte("hello")); err != nil {
		t.Fatal(err)
	}
}

// Someone on the network may answer in another peer's name.
func TestDirectRejectsImpostor(t *testing.T) {
	ctx := testContext(t)
	records := localMemory{newMemory()}
	impostor, client := bindLocal(t, records), bindLocal(t, records)
	ln, err := impostor.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	records.waitFor(t, impostor.Key())
	info, _ := records.Resolve(ctx, impostor.Key())
	victim := newKey(t).Public()
	records.setInfo(victim, info)

	if _, err := client.DialSession(ctx, victim.String(), testProtocol); err == nil {
		t.Fatal("connected to an impostor")
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := ln.Accept(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the impostor got a connection (%v)", err)
	}
}

// A peer with several working addresses must get one connection per dial.
func TestSeveralAddressesOneConnection(t *testing.T) {
	ctx := testContext(t)
	records := localMemory{newMemory()}
	server, client := bindLocal(t, records), bindLocal(t, records)
	ln, err := server.ListenSession(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	records.waitFor(t, server.Key())
	info, _ := records.Resolve(ctx, server.Key())
	info.Addrs = append(info.Addrs, netip.AddrPortFrom(netip.IPv6Loopback(), info.Addrs[0].Port()))
	records.setInfo(server.Key(), info)

	if _, err := client.DialSession(ctx, server.Key().String(), testProtocol); err != nil {
		t.Fatal(err)
	}
	if _, err := ln.Accept(ctx); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := ln.Accept(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got a second connection (%v)", err)
	}
}

// The whole LAN preset, with real multicast.
func TestLANPreset(t *testing.T) {
	probe, err := net.InterfaceAddrs()
	if err != nil || !hasLANAddr(probe) {
		t.Skip("this machine is not on a network")
	}
	ctx := testContext(t)
	ln, err := Listen(testProtocol, LAN())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := DialContext(ctx, ln.Key().String(), testProtocol, LAN())
	if err != nil {
		t.Fatal(err)
	}
	if !conn.Direct() {
		t.Error("the connection is not direct")
	}
	go func() {
		conn.Write([]byte("hello"))
		conn.Close()
	}()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	if got, err := io.ReadAll(accepted); err != nil || string(got) != "hello" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func hasLANAddr(addrs []net.Addr) bool {
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			return true
		}
	}
	return false
}
