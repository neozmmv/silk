package lookup

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"

	"github.com/neozmmv/silk/key"
)

const (
	mdnsSuffix = "._silk._udp.local."
	addrPrefix = "addr="

	// mdnsTTL is short, as the standard asks for answers sent directly to
	// whoever asked.
	mdnsTTL = 10

	mdnsMaxPacket = 1400
	mdnsMaxAddrs  = 16

	// mdnsRejoin is how often to look for new network interfaces, for
	// example after switching to another Wi-Fi network.
	mdnsRejoin = 15 * time.Second
)

var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

// mdnsQueryTimes is when a question is repeated, since packets can get lost.
// Resolve gives up a second after the last one.
var mdnsQueryTimes = []time.Duration{0, 200 * time.Millisecond, 500 * time.Millisecond, time.Second}

type mdnsLookup struct {
	ctx    context.Context // ends when closed
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	published map[string]Info // by lower case DNS name
	conn      *net.UDPConn    // open once something is published
}

// MDNS finds peers on the local network with multicast DNS. It needs no
// server and no internet connection.
//
// A published peer doesn't announce itself. It only answers questions that
// name its public key, so others on the network can't list the peers in it.
// They can see which key is being looked for, though.
func MDNS() Local {
	m := &mdnsLookup{published: make(map[string]Info)}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	return m
}

func (*mdnsLookup) Local() {}

func mdnsName(pk key.PublicKey) string { return pk.String() + mdnsSuffix }

// Publish starts answering questions about k, until Close.
func (m *mdnsLookup) Publish(_ context.Context, k key.Key, info Info) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return errClosed
	}
	if m.conn == nil {
		conn, err := listenMDNS()
		if err != nil {
			return fmt.Errorf("lookup: start mDNS: %w", err)
		}
		m.conn = conn
		m.wg.Go(func() { m.joinLoop(conn) })
		m.wg.Go(func() { m.answerLoop(conn) })
	}
	m.published[mdnsName(k.Public())] = info
	return nil
}

// listenMDNS opens the mDNS port on one interface; joinLoop adds the others.
// Letting the system pick one fails on Linux without a default route, which
// is normal in networks with no internet connection.
//
// This also lets other programs, like the system's own mDNS service, keep
// using the same port.
func listenMDNS() (*net.UDPConn, error) {
	err := errors.New("no network interface supports multicast")
	for _, ifi := range multicastInterfaces() {
		var conn *net.UDPConn
		if conn, err = net.ListenMulticastUDP("udp4", &ifi, mdnsGroup); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// joinLoop listens on every network interface, including new ones.
func (m *mdnsLookup) joinLoop(conn *net.UDPConn) {
	p := ipv4.NewPacketConn(conn)
	ticker := time.NewTicker(mdnsRejoin)
	defer ticker.Stop()
	for {
		for _, ifi := range multicastInterfaces() {
			p.JoinGroup(&ifi, mdnsGroup) // fails if already joined
		}
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *mdnsLookup) answerLoop(conn *net.UDPConn) {
	buf := make([]byte, 9000)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if m.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		m.mu.Lock()
		answer := mdnsAnswer(buf[:n], m.published, localAddrs)
		m.mu.Unlock()
		if answer != nil {
			conn.WriteToUDPAddrPort(answer, from)
		}
	}
}

// mdnsAnswer returns the reply to a question about a published peer, or nil
// for anything else, which is most of what arrives on a busy network.
func mdnsAnswer(query []byte, published map[string]Info, local func() []netip.Addr) []byte {
	var p dnsmessage.Parser
	header, err := p.Start(query)
	if err != nil || header.Response {
		return nil
	}
	for {
		q, err := p.Question()
		if err != nil {
			return nil // no more questions, or not valid DNS
		}
		info, ok := published[strings.ToLower(q.Name.String())]
		if !ok || (q.Type != dnsmessage.TypeTXT && q.Type != dnsmessage.TypeALL) {
			continue
		}
		var txt []string
		if info.Relay != "" && len(relayPrefix+info.Relay) <= maxTXTSize {
			txt = append(txt, relayPrefix+info.Relay)
		}
		for _, a := range expandAddrs(info.Addrs, local) {
			txt = append(txt, addrPrefix+a.String())
		}
		if len(txt) == 0 {
			return nil
		}
		msg := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: header.ID, Response: true, Authoritative: true},
			Questions: []dnsmessage.Question{q},
			Answers: []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: mdnsTTL},
				Body:   &dnsmessage.TXTResource{TXT: txt},
			}},
		}
		answer, err := msg.Pack()
		if err != nil || len(answer) > mdnsMaxPacket {
			return nil
		}
		return answer
	}
}

// expandAddrs replaces unspecified IPs with this machine's addresses.
func expandAddrs(addrs []netip.AddrPort, local func() []netip.Addr) []netip.AddrPort {
	var out []netip.AddrPort
	for _, a := range addrs {
		if !a.Addr().IsUnspecified() {
			out = append(out, a)
			continue
		}
		for _, ip := range local() {
			if a.Addr().Is4() && !ip.Is4() {
				continue // an IPv4 socket can't receive IPv6
			}
			out = append(out, netip.AddrPortFrom(ip, a.Port()))
		}
	}
	return out[:min(len(out), mdnsMaxAddrs)]
}

// localAddrs returns this machine's addresses that others could reach, IPv4
// first, since the question arrived over IPv4.
func localAddrs() []netip.Addr {
	var v4, v6 []netip.Addr
	for _, ifi := range upInterfaces() {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := prefix.Addr().Unmap()
			switch {
			case ip.IsLoopback() || ip.Is6() && ip.IsLinkLocalUnicast():
				// Loopback is another machine for whoever asks, and IPv6
				// link-local addresses need a zone only they would know.
			case ip.Is4():
				v4 = append(v4, ip)
			default:
				v6 = append(v6, ip)
			}
		}
	}
	return append(v4, v6...)
}

func upInterfaces() []net.Interface {
	all, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var up []net.Interface
	for _, ifi := range all {
		if ifi.Flags&net.FlagUp != 0 {
			up = append(up, ifi)
		}
	}
	return up
}

// multicastInterfaces returns the interfaces that mDNS can use.
func multicastInterfaces() []net.Interface {
	var usable []net.Interface
	for _, ifi := range upInterfaces() {
		if ifi.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				usable = append(usable, ifi)
				break
			}
		}
	}
	return usable
}

// Resolve asks the local network about peer, for up to two seconds.
func (m *mdnsLookup) Resolve(ctx context.Context, peer key.PublicKey) (Info, error) {
	if m.ctx.Err() != nil {
		return Info{}, errClosed
	}
	// Asking from a port other than 5353 makes peers answer to that port
	// directly, instead of to the whole network.
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return Info{}, fmt.Errorf("lookup: mDNS: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	defer context.AfterFunc(m.ctx, func() { conn.Close() })()

	id := uint16(rand.Uint32())
	query, err := mdnsQuery(id, peer)
	if err != nil {
		return Info{}, err
	}
	done := make(chan struct{})
	defer close(done)
	go sendQueries(conn, query, done)

	last := mdnsQueryTimes[len(mdnsQueryTimes)-1]
	conn.SetReadDeadline(time.Now().Add(last + time.Second))
	buf := make([]byte, 9000)
	for {
		n, _, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return Info{}, ctx.Err()
			}
			return Info{}, fmt.Errorf("%w on the local network", ErrNotFound)
		}
		if info, ok := parseMDNSAnswer(buf[:n], id, peer); ok {
			return info, nil
		}
	}
}

// sendQueries sends the question on every interface, several times.
func sendQueries(conn *net.UDPConn, query []byte, done <-chan struct{}) {
	p := ipv4.NewPacketConn(conn)
	p.SetMulticastTTL(255)
	p.SetMulticastLoopback(true) // the peer may be on this same machine
	start := time.Now()
	for _, at := range mdnsQueryTimes {
		select {
		case <-done:
			return
		case <-time.After(time.Until(start.Add(at))):
		}
		for _, ifi := range multicastInterfaces() {
			if p.SetMulticastInterface(&ifi) == nil {
				p.WriteTo(query, nil, mdnsGroup)
			}
		}
	}
}

func mdnsQuery(id uint16, peer key.PublicKey) ([]byte, error) {
	name, err := dnsmessage.NewName(mdnsName(peer))
	if err != nil {
		return nil, err
	}
	msg := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: id},
		Questions: []dnsmessage.Question{{Name: name, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET}},
	}
	return msg.Pack()
}

func parseMDNSAnswer(b []byte, id uint16, peer key.PublicKey) (Info, bool) {
	var msg dnsmessage.Message
	if msg.Unpack(b) != nil || !msg.Response || msg.ID != id {
		return Info{}, false
	}
	var info Info
	for _, answer := range msg.Answers {
		txt, ok := answer.Body.(*dnsmessage.TXTResource)
		if !ok || !strings.EqualFold(answer.Header.Name.String(), mdnsName(peer)) {
			continue
		}
		for _, s := range txt.TXT {
			if url, ok := strings.CutPrefix(s, relayPrefix); ok {
				info.Relay = url
			} else if a, ok := strings.CutPrefix(s, addrPrefix); ok {
				addr, err := netip.ParseAddrPort(a)
				if err == nil && addr.Port() != 0 && len(info.Addrs) < mdnsMaxAddrs {
					info.Addrs = append(info.Addrs, addr)
				}
			}
		}
	}
	return info, info.Relay != "" || len(info.Addrs) > 0
}

func (m *mdnsLookup) Close() error {
	m.cancel()
	m.mu.Lock()
	if m.conn != nil {
		m.conn.Close()
	}
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}
