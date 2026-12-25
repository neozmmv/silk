package silk

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/neozmmv/silk/internal/netaddr"
)

const (
	// maxCandidates is how many addresses of a peer are tried. The peer
	// chooses them, so this also limits what it can make us send.
	maxCandidates = 12

	stunTimeout = 2 * time.Second
	// stunPatience is how long to wait for others after the first answer.
	stunPatience = 200 * time.Millisecond
	// stunMaxAge is how long a public address is reused. Routers forget
	// unused ones after about 30 seconds.
	stunMaxAge = 20 * time.Second

	udpBufferSize = 4 << 20
)

// Probes are the packets that open routers and test paths. A ping carries an
// ID that only the peer was told, through the encrypted connection, so
// strangers can't get an answer. The pong repeats the ping's random number,
// which proves the address really receives what is sent to it.
//
//	magic(8) type(1) id(16) number(8)
const (
	probePing = 1
	probePong = 2
	probeSize = 8 + 1 + 16 + 8
)

// The first byte tells probes from QUIC, whose packets always have bit 0x40.
var probeMagic = [8]byte{0x02, 's', 'i', 'l', 'k', 'p', 'b', 1}

type (
	probeID     [16]byte
	probeNumber [8]byte
)

func encodeProbe(typ byte, id probeID, number probeNumber) []byte {
	b := make([]byte, 0, probeSize)
	b = append(b, probeMagic[:]...)
	b = append(b, typ)
	b = append(b, id[:]...)
	return append(b, number[:]...)
}

func parseProbe(b []byte) (typ byte, id probeID, number probeNumber, ok bool) {
	if len(b) != probeSize || [8]byte(b) != probeMagic {
		return 0, id, number, false
	}
	return b[8], probeID(b[9:]), probeNumber(b[25:]), true
}

// udpPaths is a UDP socket that carries packets of relayed connections once
// a direct path to the peer was found.
//
// It changes nothing for QUIC. Packets for a peerAddr are sent straight to
// the peer instead of its relay, and packets from the peer are handed over as
// if they had come through the relay.
type udpPaths struct {
	conn    *net.UDPConn
	deliver func(packet)

	mu       sync.RWMutex
	punchers map[probeID]*puncher
	pings    map[probeNumber]sentPing
	out      map[peerAddr]map[*puncher]netip.AddrPort
	in       map[netip.AddrPort]*inbound
	stun     map[stunID]chan<- netip.AddrPort

	public   []netip.AddrPort // as seen by STUN servers
	publicAt time.Time

	askMu sync.Mutex // held while asking STUN servers
}

type sentPing struct {
	from *puncher
	to   netip.AddrPort
	at   time.Time
}

// inbound says whose packets come from a UDP address.
type inbound struct {
	peer  peerAddr
	users map[*puncher]bool
}

func newUDPPaths(deliver func(packet)) (*udpPaths, error) {
	conn, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, fmt.Errorf("silk: open UDP socket: %w", err)
	}
	conn.SetReadBuffer(udpBufferSize) // the system may allow less
	conn.SetWriteBuffer(udpBufferSize)
	u := &udpPaths{
		conn:     conn,
		deliver:  deliver,
		punchers: make(map[probeID]*puncher),
		pings:    make(map[probeNumber]sentPing),
		out:      make(map[peerAddr]map[*puncher]netip.AddrPort),
		in:       make(map[netip.AddrPort]*inbound),
		stun:     make(map[stunID]chan<- netip.AddrPort),
	}
	go u.readLoop()
	return u, nil
}

func (u *udpPaths) readLoop() {
	buf := make([]byte, 2048)
	for {
		n, from, err := u.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if isClosed(err) {
				return
			}
			continue // some systems report failures of earlier writes here
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		b := buf[:n]

		if typ, id, number, ok := parseProbe(b); ok {
			u.handleProbe(from, typ, id, number)
			continue
		}
		if id, addr, ok := parseSTUNResponse(b); ok {
			u.mu.Lock()
			answer := u.stun[id]
			delete(u.stun, id)
			u.mu.Unlock()
			if answer != nil {
				answer <- addr
			}
			continue
		}
		u.mu.RLock()
		source := u.in[from]
		u.mu.RUnlock()
		if source != nil {
			u.deliver(packet{source.peer, append([]byte(nil), b...)})
		}
	}
}

func (u *udpPaths) handleProbe(from netip.AddrPort, typ byte, id probeID, number probeNumber) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch typ {
	case probePing:
		p := u.punchers[id]
		if p == nil || !u.accept(from, p) {
			return
		}
		u.conn.WriteToUDPAddrPort(encodeProbe(probePong, id, number), from)
		p.notify(probeEvent{addr: from})
	case probePong:
		ping, ok := u.pings[number]
		if !ok || ping.to != from {
			return
		}
		delete(u.pings, number)
		if u.accept(from, ping.from) {
			ping.from.notify(probeEvent{addr: from, pong: true, rtt: time.Since(ping.at)})
		}
	}
}

// accept starts treating packets from a UDP address as coming from the
// puncher's peer. It reports false if they belong to another one, which
// happens when two computers are connected through two different relays. The
// second connection then stays on its relay. The caller must hold u.mu.
func (u *udpPaths) accept(from netip.AddrPort, p *puncher) bool {
	in := u.in[from]
	if in == nil {
		in = &inbound{peer: p.peer, users: make(map[*puncher]bool)}
		u.in[from] = in
	}
	if in.peer != p.peer {
		return false
	}
	in.users[p] = true
	return true
}

func (u *udpPaths) add(p *puncher) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.punchers[p.id] = p
}

// remove forgets everything a puncher did.
func (u *udpPaths) remove(p *puncher) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.punchers, p.id)
	u.clearPath(p)
	for addr, in := range u.in {
		delete(in.users, p)
		if len(in.users) == 0 {
			delete(u.in, addr)
		}
	}
	for number, ping := range u.pings {
		if ping.from == p {
			delete(u.pings, number)
		}
	}
}

func (u *udpPaths) setPath(p *puncher, to netip.AddrPort) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.out[p.peer] == nil {
		u.out[p.peer] = make(map[*puncher]netip.AddrPort)
	}
	u.out[p.peer][p] = to
}

func (u *udpPaths) dropPath(p *puncher) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.clearPath(p)
}

// clearPath needs u.mu to be held.
func (u *udpPaths) clearPath(p *puncher) {
	delete(u.out[p.peer], p)
	if len(u.out[p.peer]) == 0 {
		delete(u.out, p.peer)
	}
}

// path returns the direct path to a peer, if there is one.
func (u *udpPaths) path(to peerAddr) (netip.AddrPort, bool) {
	u.mu.RLock()
	defer u.mu.RUnlock()
	// Several connections to the same peer each find a path. Any will do.
	for _, addr := range u.out[to] {
		return addr, true
	}
	return netip.AddrPort{}, false
}

// send reports false if there is no direct path, or it just failed.
func (u *udpPaths) send(b []byte, to peerAddr) bool {
	addr, ok := u.path(to)
	if !ok {
		return false
	}
	_, err := u.conn.WriteToUDPAddrPort(b, addr)
	return err == nil
}

func (u *udpPaths) ping(p *puncher, id probeID, to netip.AddrPort) {
	var number probeNumber
	rand.Read(number[:])
	now := time.Now()
	u.mu.Lock()
	for n, old := range u.pings {
		if now.Sub(old.at) > pathTimeout {
			delete(u.pings, n) // it won't be answered anymore
		}
	}
	u.pings[number] = sentPing{p, to, now}
	u.mu.Unlock()
	u.conn.WriteToUDPAddrPort(encodeProbe(probePing, id, number), to)
}

// localCandidates are the addresses for peers on the same network. It is a
// variable so that tests can run without one.
var localCandidates = netaddr.Local

func (u *udpPaths) localAddrs() []netip.AddrPort {
	port := u.conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	var out []netip.AddrPort
	for _, ip := range localCandidates() {
		out = append(out, netip.AddrPortFrom(ip, port))
	}
	return out
}

// publicAddrs asks STUN servers how the internet sees this socket. Different
// answers from different servers mean the router uses a new port for each
// destination, and hole punching will probably not work.
func (u *udpPaths) publicAddrs(ctx context.Context, servers []string) []netip.AddrPort {
	u.askMu.Lock()
	defer u.askMu.Unlock()
	if known := u.knownPublic(); len(known) > 0 {
		return known
	}
	ctx, cancel := context.WithTimeout(ctx, stunTimeout)
	defer cancel()

	answers := make(chan netip.AddrPort, len(servers))
	var asking sync.WaitGroup
	for _, server := range servers {
		asking.Go(func() {
			if addr, ok := u.askSTUN(ctx, server); ok {
				answers <- addr
				// Don't wait long for servers that may be down.
				time.AfterFunc(stunPatience, cancel)
			}
		})
	}
	asking.Wait()
	close(answers)

	seen := make(map[netip.AddrPort]bool)
	var public []netip.AddrPort
	for addr := range answers {
		if !seen[addr] {
			seen[addr] = true
			public = append(public, addr)
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.public, u.publicAt = public, time.Now()
	return slices.Clone(public)
}

// knownPublic returns the last answer of publicAddrs, if it is recent.
func (u *udpPaths) knownPublic() []netip.AddrPort {
	u.mu.RLock()
	defer u.mu.RUnlock()
	if time.Since(u.publicAt) > stunMaxAge {
		return nil
	}
	return slices.Clone(u.public) // callers append to it
}

func (u *udpPaths) askSTUN(ctx context.Context, server string) (netip.AddrPort, bool) {
	host, port, err := net.SplitHostPort(server)
	if err != nil {
		return netip.AddrPort{}, false
	}
	// IPv4 is where routers rewrite addresses. IPv6 ones are used as they
	// are, and are already among the local addresses.
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	portNumber, portErr := net.DefaultResolver.LookupPort(ctx, "udp", port)
	if err != nil || portErr != nil || len(ips) == 0 {
		return netip.AddrPort{}, false
	}
	to := netip.AddrPortFrom(ips[0].Unmap(), uint16(portNumber))

	id, request := newSTUNRequest()
	answer := make(chan netip.AddrPort, 1)
	u.mu.Lock()
	u.stun[id] = answer
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		delete(u.stun, id)
		u.mu.Unlock()
	}()
	for {
		u.conn.WriteToUDPAddrPort(request, to)
		select {
		case addr := <-answer:
			return addr, true
		case <-ctx.Done():
			return netip.AddrPort{}, false
		case <-time.After(400 * time.Millisecond): // it may have been lost
		}
	}
}

func (u *udpPaths) close() { u.conn.Close() }
