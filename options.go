package silk

import (
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/lookup"
)

type config struct {
	key      *key.Key
	relayURL string
	lookups  []lookup.Lookup
	rootCAs  *x509.CertPool
	logger   *slog.Logger
}

// Option configures an Endpoint. Options apply in order.
//
// Presets are options that choose the relay and the lookups together,
// replacing any chosen before, so they go first. Without one, Default is
// used. The With functions then change one thing each.
type Option func(*config)

// Default is a preset that finds peers on the local network, and elsewhere
// through the DHT and pkarr servers.
//
// It has no relay of its own, since silk doesn't run a public one. That is
// enough to dial, because the peer's record says which relay to use. To be
// reachable from outside the local network, a listener must add WithRelay.
func Default() Option {
	return preset("", func() []lookup.Lookup { return []lookup.Lookup{lookup.MDNS(), lookup.DHT(), lookup.Pkarr()} })
}

// DHTOnly is a preset that finds peers only through the DHT. That depends on
// no particular server, and takes a few seconds. To listen, add WithRelay.
func DHTOnly() Option {
	return preset("", func() []lookup.Lookup { return []lookup.Lookup{lookup.DHT()} })
}

// LAN is a preset that only reaches peers on the local network, directly. It
// needs no servers and no internet connection.
func LAN() Option {
	return preset("", func() []lookup.Lookup { return []lookup.Lookup{lookup.MDNS()} })
}

// RelayOnly is a preset that reaches peers only through the relay at url,
// and publishes nothing. Both peers must use the same relay.
//
// The URL must be https. "https://relay.example.com" is enough: the /relay
// path is added if there is none. Bind fails if it isn't a silk relay.
func RelayOnly(url string) Option {
	return preset(url, func() []lookup.Lookup { return nil })
}

// Minimal is a preset with no relay and no lookups, to build on with
// WithRelay and WithLookup.
func Minimal() Option {
	return preset("", func() []lookup.Lookup { return nil })
}

func preset(relayURL string, lookups func() []lookup.Lookup) Option {
	return func(c *config) {
		c.relayURL = relayURL
		c.lookups = lookups()
	}
}

// WithRelay sets the relay this endpoint stays connected to, where others can
// reach it. The URL follows the same rules as in RelayOnly.
//
// If the endpoint listens and has lookups, the relay's URL is published for
// anyone who knows the endpoint's key.
func WithRelay(url string) Option {
	return func(c *config) { c.relayURL = url }
}

// WithLookup adds ways of finding peers. The endpoint closes them when it
// closes, so they can't be shared between endpoints.
func WithLookup(lookups ...lookup.Lookup) Option {
	return func(c *config) { c.lookups = append(c.lookups, lookups...) }
}

// WithKey sets the endpoint's identity. The default is a new random key. Two
// running endpoints must not share a key: the relay keeps only the newest.
func WithKey(k key.Key) Option {
	return func(c *config) { c.key = &k }
}

// WithRootCAs sets which certificate authorities are trusted when connecting
// to relays, for relays that use a private one. The default is the system's.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *config) { c.rootCAs = pool }
}

// WithLogger sets where problems in the background are logged, such as
// failing to publish. The default is slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(c *config) { c.logger = l }
}

// DHT finds peers through the BitTorrent DHT. See lookup.DHT.
func DHT() lookup.Lookup { return lookup.DHT() }

// MDNS finds peers on the local network, and lets the endpoint connect to
// them directly. See lookup.MDNS.
func MDNS() lookup.Lookup { return lookup.MDNS() }

// Pkarr finds peers through pkarr servers, by default public ones. See
// lookup.Pkarr.
func Pkarr(servers ...string) lookup.Lookup { return lookup.Pkarr(servers...) }

func (c *config) transport() http.RoundTripper {
	if c.rootCAs == nil {
		return http.DefaultTransport
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: c.rootCAs}
	return t
}
