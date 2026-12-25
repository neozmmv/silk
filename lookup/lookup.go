// Package lookup finds out how to reach a peer when all that is known is its
// public key.
//
// Peers publish a small record signed with their key, saying which relay
// they are connected to. The signature is checked on arrival, so whoever
// stores or delivers a record can't change it.
//
// Records use the pkarr format (https://pkarr.org), so DHT and Pkarr read
// and write the same ones, by different routes.
package lookup

import (
	"context"
	"errors"

	"github.com/neozmmv/silk/key"
)

// ErrNotFound is returned by Resolve when no record exists for a key.
var ErrNotFound = errors.New("lookup: no record found")

// Info is what a peer publishes about itself. Anyone who knows the peer's
// public key can read it.
type Info struct {
	// Relay is the https URL of the relay the peer is connected to.
	Relay string
}

// Lookup publishes and finds peers. Implementations must be safe to call from
// several goroutines, and must only return an Info that was signed by the
// peer or comes from somewhere equally trustworthy.
type Lookup interface {
	// Publish makes info available to anyone who knows k's public key.
	Publish(ctx context.Context, k key.Key, info Info) error

	// Resolve returns what the owner of peer published, or ErrNotFound.
	Resolve(ctx context.Context, peer key.PublicKey) (Info, error)

	// Close releases resources. The Lookup can't be used afterwards.
	Close() error
}
