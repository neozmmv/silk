package silk

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// These tests run on a single machine, maybe without a network.
	allowLoopback = true
	localCandidates = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("127.0.0.1")} }
	m.Run()
}

func TestSTUNKnownResponses(t *testing.T) {
	// The IPv4 and IPv6 sample responses of RFC 5769, sections 2.2 and 2.3.
	const (
		v4 = "0101003c2112a442b7e7a701bc34d686fa87dfae8022000b7465737420766563746f7220002000080001a147e112a643" +
			"000800142b91f599fd9e90c38c7489f92af9ba53f06be7d780280004c07d4c96"
		v6 = "010100482112a442b7e7a701bc34d686fa87dfae8022000b7465737420766563746f7220002000140002a147" +
			"0113a9faa5d3f179bc25f4b5bed2b9d900080014a382954e4be67bf11784c97c8292c275bfe3ed4180280004c8fb0b4c"
	)
	for in, want := range map[string]string{
		v4: "192.0.2.1:32853",
		v6: "[2001:db8:1234:5678:11:2233:4455:6677]:32853",
	} {
		b, err := hex.DecodeString(in)
		if err != nil {
			t.Fatal(err)
		}
		id, addr, ok := parseSTUNResponse(b)
		if !ok || addr != netip.MustParseAddrPort(want) || !bytes.Equal(id[:], b[8:20]) {
			t.Errorf("got %v, %v, want %v", addr, ok, want)
		}
	}
}

func FuzzUDPPackets(f *testing.F) {
	_, request := newSTUNRequest()
	f.Add(request)
	f.Add(encodeProbe(probePing, probeID{1}, probeNumber{2}))
	f.Fuzz(func(t *testing.T, b []byte) { // must not panic
		parseSTUNResponse(b)
		parseProbe(b)
		readPunchMessage(bytes.NewReader(b))
	})
}

func TestUsableAddrs(t *testing.T) {
	allowLoopback = false
	defer func() { allowLoopback = true }()
	var in []netip.AddrPort
	for _, s := range []string{
		"127.0.0.1:53", "[::1]:53", "0.0.0.0:1", "224.0.0.251:5353", "255.255.255.255:9", "10.0.0.1:0",
		"[::ffff:127.0.0.1]:53", "192.0.2.1:5000", "192.0.2.1:5000", "[2001:db8::1]:5000",
	} {
		in = append(in, netip.MustParseAddrPort(s))
	}
	want := []netip.AddrPort{netip.MustParseAddrPort("192.0.2.1:5000"), netip.MustParseAddrPort("[2001:db8::1]:5000")}
	if got := usableAddrs(in); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	var many []netip.AddrPort
	for i := range 100 {
		many = append(many, netip.AddrPortFrom(netip.MustParseAddr("192.0.2.1"), uint16(i+1)))
	}
	if n := len(usableAddrs(many)); n != maxCandidates {
		t.Errorf("a peer can make us send to %d addresses", n)
	}
}

// startSTUN runs a STUN server on this machine.
func startSTUN(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if n < stunHeaderSize {
				continue
			}
			ip := from.Addr().Unmap().As4()
			b := binary.BigEndian.AppendUint16(nil, stunBindingResponse)
			b = binary.BigEndian.AppendUint16(b, 12)
			b = append(b, buf[4:stunHeaderSize]...)
			b = binary.BigEndian.AppendUint16(b, stunXORMappedAddress)
			b = append(b, 0, 8, 0, 1)
			b = binary.BigEndian.AppendUint16(b, from.Port()^(stunMagicCookie>>16))
			b = binary.BigEndian.AppendUint32(b, binary.BigEndian.Uint32(ip[:])^stunMagicCookie)
			conn.WriteToUDPAddrPort(b, from)
		}
	}()
	return conn.LocalAddr().String()
}

func waitDirect(t *testing.T, conn *Session, want bool, within time.Duration) {
	t.Helper()
	start := time.Now()
	for conn.Direct() != want {
		if time.Since(start) > within {
			t.Fatalf("direct is still %v after %v", !want, within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSTUNGivesPublicAddress(t *testing.T) {
	u, err := newUDPPaths(func(packet) {})
	if err != nil {
		t.Fatal(err)
	}
	defer u.close()
	// One server that doesn't answer must not spoil the result.
	got := u.publicAddrs(testContext(t), []string{startSTUN(t), "127.0.0.1:1"})
	if want := u.localAddrs(); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// The connection starts on the relay, becomes direct, and then no longer
// needs the relay at all.
func TestHolePunching(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	stun := startSTUN(t)
	opts := []Option{WithRelay(r.http.URL), WithHolePunching(true), WithSTUN(stun)}
	server, client := bindMinimal(t, r, opts...), bindMinimal(t, r, opts...)
	listenOn(t, server)

	conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	// Data keeps flowing while the path changes.
	for !conn.Direct() {
		if err := echo(ctx, conn, make([]byte, 100_000)); err != nil {
			t.Fatal(err)
		}
	}
	second, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	waitDirect(t, second, true, 3*time.Second)
	second.Close()
	time.Sleep(300 * time.Millisecond) // both sides, until the path settles

	r.relay.Load().Close()
	r.http.Close()
	if err := echo(ctx, conn, make([]byte, 1<<20)); err != nil {
		t.Fatalf("without the relay: %v", err)
	}
	if !conn.Direct() {
		t.Error("closing another connection ended this one's direct path")
	}
}

func TestReturnsToRelayWhenDirectPathFails(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	opts := []Option{WithRelay(r.http.URL), WithHolePunching(true), WithSTUN()}
	server, client := bindMinimal(t, r, opts...), bindMinimal(t, r, opts...)
	listenOn(t, server)
	conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	waitDirect(t, conn, true, 3*time.Second)

	// As if the network started to block UDP.
	server.packets.udp.close()
	start := time.Now()
	if err := echo(ctx, conn, []byte("still here?")); err != nil {
		t.Fatalf("the connection did not survive: %v", err)
	}
	t.Logf("recovered in %v", time.Since(start))
	if conn.Direct() {
		t.Error("still direct")
	}
}

func TestNoHolePunchingUnlessBothWantIt(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server := bindMinimal(t, r, WithRelay(r.http.URL))
	client := bindMinimal(t, r, WithRelay(r.http.URL), WithHolePunching(true), WithSTUN())
	listenOn(t, server)
	conn, err := client.DialSession(ctx, server.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if err := echo(ctx, conn, []byte("hello")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if conn.Direct() {
		t.Error("found a direct path to a peer that doesn't want one")
	}
	if server.packets.udp != nil {
		t.Error("opened a UDP socket although hole punching is off")
	}
}

// Only the peer knows the ID that pings need, so nobody else gets an answer.
func TestProbesFromStrangersAreIgnored(t *testing.T) {
	u, err := newUDPPaths(func(packet) { t.Error("delivered a stranger's packet") })
	if err != nil {
		t.Fatal(err)
	}
	defer u.close()
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(u.localAddrs()[0]))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write(encodeProbe(probePing, probeID{1}, probeNumber{}))
	conn.Write(encodeProbe(probePong, probeID{1}, probeNumber{}))
	conn.Write([]byte{0x40, 1, 2, 3})
	conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if n, err := conn.Read(make([]byte, 100)); err == nil {
		t.Fatalf("got an answer of %d bytes", n)
	}
}
