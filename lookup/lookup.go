// Package lookup finds out how to reach a peer when all that is known is its
// public key.
//
// DHT and Pkarr work across the internet. A peer publishes a small record
// signed with its key, saying which relays it is connected to. Whoever stores
// or delivers the record can't change it. Both use the pkarr format
// (https://pkarr.org), so they read and write the same records by different
// routes.
//
// MDNS works within a local network, without any server.
package lookup

import (
	"context"
	"errors"
	"net/netip"

	"github.com/neozmmv/silk/key"
)

// ErrNotFound is returned by Resolve when no record exists for a key.
var ErrNotFound = errors.New("lookup: no record found")

// MaxRelays is how many relays a peer can publish.
const MaxRelays = 4

// Info is what a peer publishes about itself. Anyone who knows the peer's
// public key can read it.
type Info struct {
	// Relays are the https URLs of the relays the peer uses, at most
	// MaxRelays, in the order others should try them.
	Relays []string

	// Addrs are UDP addresses where the peer can be reached directly. When
	// publishing, an unspecified IP such as 0.0.0.0 stands for all of this
	// machine's addresses.
	//
	// Only lookups that are Local publish these. The others leave them out,
	// so that IP addresses don't end up in public places.
	Addrs []netip.AddrPort
}

// Lookup publishes and finds peers. Implementations must be safe to call from
// several goroutines.
//
// A wrong Info can keep a peer from being reached, but can't make silk connect
// to someone else, because connections verify the peer's key.
type Lookup interface {
	// Publish makes info available to anyone who knows k's public key.
	Publish(ctx context.Context, k key.Key, info Info) error

	// Resolve returns what the owner of peer published, or ErrNotFound.
	Resolve(ctx context.Context, peer key.PublicKey) (Info, error)

	// Close releases resources. The Lookup can't be used afterwards.
	Close() error
}

// Local marks lookups that stay within the local network, where peers can
// connect to each other directly.
type Local interface {
	Lookup

	// Local does nothing. Having it is what marks a lookup as local.
	Local()
}
