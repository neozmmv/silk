// Package silk connects peers by public key instead of by address. It works
// like the net package:
//
//	// One peer listens and shares its public key...
//	ln, err := silk.Listen("myapp/1")
//	fmt.Println(ln.Key())
//	conn, err := ln.Accept()
//
//	// ...and another connects, knowing only that key.
//	conn, err := silk.Dial(peerKey, "myapp/1")
//
// Both get a net.Conn, and the listener is a net.Listener, so they work with
// net/http, bufio, encoding/json and everything else that uses those.
//
// # How peers find each other
//
// The listener publishes which relay it is on, signed with its key, and the
// dialer finds that through the BitTorrent DHT or pkarr servers. Peers on the
// same local network find each other without any of that, and connect
// directly. Others start on a relay and move to a direct path if their routers
// allow it. Presets such as LAN and RelayOnly change how peers are found, and
// the With functions change single things.
//
// Connections are QUIC: encrypted end to end and authenticated by the peers'
// keys. A relay only sees who talks to whom and how much.
//
// # Who can connect
//
// Knowing a listener's key is enough to connect to it. Use [WithAuthorize],
// usually with [AllowKeys], to accept only some peers.
//
// # More control
//
// Dial and Listen each create an Endpoint, and close it when nothing uses it
// anymore. A program that opens many connections, or both dials and listens
// with the same key, should create a single Endpoint with Bind instead. It
// can also open a Session, which carries many streams.
package silk

import (
	"context"
	"time"
)

const (
	// dialTimeout bounds Dial when the application gives no context. Finding
	// a peer in the DHT alone can take several seconds.
	dialTimeout = 30 * time.Second

	// listenTimeout bounds how long Listen takes to reach the relay.
	listenTimeout = 30 * time.Second
)

// Dial connects to the peer with the given public key, in the text form that
// Listener.Key prints. protocol names what the application speaks, like
// "myapp/1", and the peer must be listening for the same name.
//
// If the peer uses [WithAuthorize], Dial waits for its decision, but not for it
// to call Accept. The error matches [ErrUnauthorized] if it refuses.
//
// It gives up after 30 seconds. Use DialContext for another limit.
func Dial(peer, protocol string, opts ...Option) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	return DialContext(ctx, peer, protocol, opts...)
}

// DialContext is like Dial, but gives up when ctx ends. Once connected, ctx
// no longer matters.
func DialContext(ctx context.Context, peer, protocol string, opts ...Option) (*Conn, error) {
	// Before Bind, which may need the network.
	if _, err := parsePeer(peer); err != nil {
		return nil, err
	}
	ep, err := Bind(ctx, opts...)
	if err != nil {
		return nil, err
	}
	conn, err := ep.DialContext(ctx, peer, protocol)
	if err != nil {
		ep.Close()
		return nil, err
	}
	newOwner(ep, nil).add(conn)
	return conn, nil
}

// Listen accepts connections for one protocol. Use WithKey to keep the same
// public key between runs; without it, every call uses a new random key.
//
// It can be reached from the local network immediately, and from elsewhere some
// seconds later, through a relay. The default relays are only for development:
// use WithRelay with your own for anything else.
func Listen(protocol string, opts ...Option) (*Listener, error) {
	ctx, cancel := context.WithTimeout(context.Background(), listenTimeout)
	defer cancel()
	ep, err := Bind(ctx, opts...)
	if err != nil {
		return nil, err
	}
	ln, err := ep.Listen(protocol)
	if err != nil {
		ep.Close()
		return nil, err
	}
	ln.owner = newOwner(ep, ln)
	return ln, nil
}
