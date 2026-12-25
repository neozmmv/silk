package silk

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/quic-go/quic-go"
)

// Hole punching replaces the relay with a direct path. Routers drop packets
// from the internet unless they look like answers to something sent before.
// So both peers send to each other at the same time, and each router takes
// the other side's packets for answers.
//
// The peers use the relayed connection to tell each other their addresses
// and to agree on when to start. The relay can't read any of it.

const (
	// A round is a burst of pings to all of the peer's addresses.
	roundDuration = 5 * time.Second
	roundInterval = 200 * time.Millisecond

	// Failed rounds are repeated, less and less often.
	minRoundRetry = 15 * time.Second
	maxRoundRetry = 5 * time.Minute

	// A path in use is pinged regularly, which also keeps routers from
	// closing it. Without an answer for pathTimeout, the relay takes over.
	pathPing    = 2 * time.Second
	pathTimeout = 5 * time.Second

	maxPunchMessage = 4096
)

// punchMessage is what peers tell each other, as JSON with a length before
// it, on a stream that applications don't see.
type punchMessage struct {
	// ID must be in pings sent to whoever sent this message.
	ID probeID `json:"id"`
	// Addrs is where the sender might be reached.
	Addrs []netip.AddrPort `json:"addrs"`
	// Reply asks for the other side's addresses.
	Reply bool `json:"reply"`
}

// probeEvent is a ping or pong that arrived from the peer.
type probeEvent struct {
	addr netip.AddrPort
	pong bool
	rtt  time.Duration
}

// puncher looks for a direct path for one relayed connection, and keeps
// watch over it once found.
type puncher struct {
	quic   *quic.Conn
	peer   peerAddr
	paths  *udpPaths
	stun   []string
	id     probeID // of pings sent to us
	events chan probeEvent

	// The rest is only used by run.
	remoteID   probeID
	candidates []netip.AddrPort
	path       netip.AddrPort // in use, if valid
	pathRTT    time.Duration
	lastPong   time.Time
	lastPing   time.Time
	roundEnd   time.Time
	nextRound  time.Time
	retry      time.Duration
}

func newPuncher(qc *quic.Conn, paths *udpPaths, stun []string) *puncher {
	p := &puncher{
		quic:   qc,
		peer:   qc.RemoteAddr().(peerAddr),
		paths:  paths,
		stun:   stun,
		events: make(chan probeEvent, 64),
	}
	rand.Read(p.id[:])
	return p
}

// notify never blocks: losing a probe is normal.
func (p *puncher) notify(e probeEvent) {
	select {
	case p.events <- e:
	default:
	}
}

// run works until the connection ends.
func (p *puncher) run() {
	ctx := p.quic.Context()
	p.paths.add(p)
	defer p.paths.remove(p)

	out, err := p.quic.OpenUniStreamSync(ctx)
	if err != nil {
		return
	}
	messages := make(chan punchMessage)
	go p.receive(ctx, messages)

	// Asking STUN servers takes a moment, so it happens in the background.
	public := make(chan []netip.AddrPort, 1)
	asking := false
	announce := func(reply bool) error {
		if !asking {
			asking = true
			go func() { public <- p.paths.publicAddrs(ctx, p.stun) }()
		}
		return p.send(out, p.paths.localAddrs(), reply)
	}

	p.scheduleRetry(true)
	if announce(true) != nil {
		return
	}
	ticker := time.NewTicker(roundInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return

		case addrs := <-public:
			asking = false
			if len(addrs) > 0 && p.send(out, append(addrs, p.paths.localAddrs()...), true) != nil {
				return
			}

		case m := <-messages:
			p.remoteID = m.ID
			p.candidates = usableAddrs(m.Addrs)
			p.roundEnd = time.Now().Add(roundDuration)
			if m.Reply {
				// Include the public address if it is known, but don't wait
				// for it: it is sent on its own when it arrives.
				if p.send(out, append(p.paths.knownPublic(), p.paths.localAddrs()...), false) != nil {
					return
				}
			}

		case e := <-p.events:
			p.handle(e)

		case now := <-ticker.C:
			if p.tick(now) && announce(true) != nil {
				return
			}
		}
	}
}

// handle reacts to a probe from the peer.
func (p *puncher) handle(e probeEvent) {
	now := time.Now()
	if !e.pong {
		// The peer may come from an address it doesn't know itself. Answer
		// with our own ping to test the way back.
		if !slices.Contains(p.candidates, e.addr) && len(p.candidates) < maxCandidates {
			p.candidates = append(p.candidates, e.addr)
			p.ping(e.addr)
		}
		return
	}
	if e.addr == p.path {
		p.lastPong, p.pathRTT = now, e.rtt
		return
	}
	// Change paths only for a clearly better one, or if this one is failing.
	if !p.path.IsValid() || e.rtt < p.pathRTT*7/10 || now.Sub(p.lastPong) > pathTimeout/2 {
		p.path, p.pathRTT, p.lastPong = e.addr, e.rtt, now
		p.paths.setPath(p, e.addr)
		p.scheduleRetry(true)
	}
}

// tick sends the pings that are due. It reports true when it's time to start
// over, by announcing our addresses again.
func (p *puncher) tick(now time.Time) bool {
	if p.path.IsValid() && now.Sub(p.lastPong) > pathTimeout {
		p.path = netip.AddrPort{}
		p.paths.dropPath(p) // back to the relay
		p.scheduleRetry(true)
		return true
	}
	if now.Before(p.roundEnd) {
		for _, addr := range p.candidates {
			p.ping(addr)
		}
		p.lastPing = now
	} else if p.path.IsValid() && now.Sub(p.lastPing) >= pathPing {
		p.ping(p.path)
		p.lastPing = now
	}
	if !p.path.IsValid() && now.After(p.nextRound) {
		p.scheduleRetry(false)
		return true
	}
	return false
}

func (p *puncher) scheduleRetry(reset bool) {
	if reset {
		p.retry = minRoundRetry
	} else {
		p.retry = min(p.retry*2, maxRoundRetry)
	}
	p.nextRound = time.Now().Add(p.retry)
}

func (p *puncher) ping(addr netip.AddrPort) {
	if p.remoteID != (probeID{}) {
		p.paths.ping(p, p.remoteID, addr)
	}
}

func (p *puncher) send(w io.Writer, addrs []netip.AddrPort, reply bool) error {
	body, err := json.Marshal(punchMessage{p.id, addrs[:min(len(addrs), maxCandidates)], reply})
	if err != nil {
		return err
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...))
	return err
}

// receive reads the peer's messages. A peer that doesn't do hole punching
// never sends any, and the connection stays on the relay.
func (p *puncher) receive(ctx context.Context, messages chan<- punchMessage) {
	in, err := p.quic.AcceptUniStream(ctx)
	if err != nil {
		return
	}
	for {
		m, err := readPunchMessage(in)
		if err != nil {
			return
		}
		select {
		case messages <- m:
		case <-ctx.Done():
			return
		}
	}
}

func readPunchMessage(r io.Reader) (punchMessage, error) {
	var m punchMessage
	var size [2]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return m, err
	}
	n := binary.BigEndian.Uint16(size[:])
	if n > maxPunchMessage {
		return m, fmt.Errorf("silk: hole punching message of %d bytes is too large", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return m, err
	}
	return m, json.Unmarshal(body, &m)
}

// allowLoopback is only set by tests.
var allowLoopback = false

// usableAddrs drops addresses that make no sense for another computer. The
// peer chooses them, and must not make us send to our own programs.
func usableAddrs(addrs []netip.AddrPort) []netip.AddrPort {
	var out []netip.AddrPort
	for _, a := range addrs {
		ip := a.Addr().Unmap()
		if !ip.IsValid() || a.Port() == 0 || ip.IsUnspecified() || ip.IsMulticast() ||
			ip.IsLoopback() && !allowLoopback || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
			continue
		}
		a = netip.AddrPortFrom(ip, a.Port())
		if !slices.Contains(out, a) && len(out) < maxCandidates {
			out = append(out, a)
		}
	}
	return out
}

func isClosed(err error) bool { return errors.Is(err, net.ErrClosed) }
