// Package silk connects peers by public key instead of by address.
//
//	// One peer listens and shares its public key...
//	ln, err := silk.Listen("myapp/1", silk.WithRelay("https://relay.example.com"), silk.WithKey(k))
//	conn, err := ln.Accept(ctx)
//
//	// ...and another connects, knowing only that key.
//	conn, err := silk.Dial(ctx, peerKey, "myapp/1")
//
// The listener publishes which relay it is on, signed with its key, and the
// dialer finds that through the BitTorrent DHT or pkarr servers. Peers on the
// same local network find each other without any of that, and connect
// directly. Others start on a relay and move to a direct path if their routers
// allow it. Presets such as LAN and RelayOnly change how peers are found.
//
// Connections are QUIC: encrypted end to end, authenticated by the peers'
// keys, and able to carry many independent streams. A relay only sees who
// talks to whom and how much.
//
// Dial and Listen each create an Endpoint and close it when they are done
// with it. A program that opens many connections, or both dials and listens
// with the same key, must create a single Endpoint with Bind instead.
package silk

import (
	"context"
	"time"

	"github.com/neozmmv/silk/key"
)

// listenTimeout bounds how long Listen takes to reach the relay.
const listenTimeout = 30 * time.Second

// Dial connects to the peer that owns the given public key. protocol names
// what the application speaks, like "myapp/1", and the peer must be
// listening for the same name.
//
// Closing the connection also closes the endpoint created for it.
func Dial(ctx context.Context, peer key.PublicKey, protocol string, opts ...Option) (*Conn, error) {
	ep, err := Bind(ctx, opts...)
	if err != nil {
		return nil, err
	}
	conn, err := ep.Dial(ctx, peer, protocol)
	if err != nil {
		ep.Close()
		return nil, err
	}
	conn.owned = ep
	// Also clean up if the other side is the one that ends the connection.
	context.AfterFunc(conn.quic.Context(), func() { ep.Close() })
	return conn, nil
}

// Listen accepts connections for one protocol. Use WithKey to keep the same
// public key between runs; without it, every call uses a new random key.
//
// It can be reached from the local network immediately, and from elsewhere some
// seconds later, through a relay. The default relays are only for development:
// use WithRelay with your own for anything else.
//
// Closing the listener also closes the endpoint created for it, including
// the connections it accepted.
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
	ln.owned = true
	return ln, nil
}
