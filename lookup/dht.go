package lookup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	"github.com/anacrolix/dht/v2/exts/getput"
	"github.com/anacrolix/log"
	"github.com/anacrolix/torrent/bencode"

	"github.com/neozmmv/silk/key"
)

var errClosed = errors.New("lookup: closed")

type dhtLookup struct {
	bootstrap []string     // host:port
	last      atomic.Int64 // timestamp of the last record published

	mu     sync.Mutex
	server *dht.Server // started on first use
	closed bool
}

// DHT finds peers through the BitTorrent Mainline DHT, a network of millions
// of computers that nobody controls. Lookups take a few seconds.
//
// bootstrap lists the host:port of nodes used to join the network. With none,
// it uses well-known public ones.
func DHT(bootstrap ...string) Lookup {
	if len(bootstrap) == 0 {
		bootstrap = dht.DefaultGlobalBootstrapHostPorts
	}
	return &dhtLookup{bootstrap: bootstrap}
}

func (d *dhtLookup) start() (*dht.Server, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errClosed
	}
	if d.server != nil {
		return d.server, nil
	}
	conn, err := net.ListenPacket("udp", ":0")
	if err != nil {
		return nil, fmt.Errorf("lookup: start DHT: %w", err)
	}
	cfg := dht.NewDefaultServerConfig()
	cfg.Conn = conn
	cfg.Passive = true // only ask, don't store or answer for others
	cfg.Logger = quietLogger()
	cfg.StartingNodes = func() ([]dht.Addr, error) { return dht.ResolveHostPorts(d.bootstrap) }
	server, err := dht.NewServer(cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("lookup: start DHT: %w", err)
	}
	d.server = server
	return server, nil
}

// quietLogger drops the library's messages: nodes that don't answer are
// normal in a DHT, and errors that matter are returned.
func quietLogger() log.Logger {
	l := log.NewLogger()
	l.SetHandlers(log.DiscardHandler)
	return l
}

// Publish stores the record at the nodes closest to it, which may drop it
// after two hours. It must be repeated to keep it available.
func (d *dhtLookup) Publish(ctx context.Context, k key.Key, info Info) error {
	server, err := d.start()
	if err != nil {
		return err
	}
	// Built before the search so that signing can't fail halfway through.
	r, err := newRecord(k, info, d.last.Load())
	if err != nil {
		return err
	}
	pk := [32]byte(k.Public())
	target := bep44.MakeMutableTarget(pk, nil)
	_, err = getput.Put(log.ContextWithLogger(ctx, quietLogger()), target, server, nil, func(seq int64) bep44.Put {
		if seq >= r.timestamp { // our clock went backwards
			r.timestamp = seq + 1
			copy(r.signature[:], k.Sign(signable(r.timestamp, r.packet)))
		}
		return bep44.Put{V: r.packet, K: &pk, Sig: r.signature, Seq: r.timestamp}
	})
	if err != nil {
		return fmt.Errorf("lookup: publish to DHT: %w", err)
	}
	d.last.Store(r.timestamp)
	return nil
}

// Resolve returns the newest record the DHT has for peer.
func (d *dhtLookup) Resolve(ctx context.Context, peer key.PublicKey) (Info, error) {
	server, err := d.start()
	if err != nil {
		return Info{}, err
	}
	target := bep44.MakeMutableTarget(peer, nil)
	res, _, err := getput.Get(log.ContextWithLogger(ctx, quietLogger()), target, server, nil, nil)
	if err != nil {
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		// The library has no specific error for this.
		return Info{}, fmt.Errorf("%w in the DHT: %v", ErrNotFound, err)
	}
	r := record{signature: res.Sig, timestamp: res.Seq}
	if err := bencode.Unmarshal(res.V, &r.packet); err != nil {
		return Info{}, fmt.Errorf("%w: %v", errInvalidRecord, err)
	}
	return r.open(peer)
}

func (d *dhtLookup) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.server != nil {
		d.server.Close()
	}
	return nil
}
