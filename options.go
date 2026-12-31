package silk

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net/http"

	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/lookup"
)

// DefaultRelays are public relays run by the silk project, used by listeners
// with the Default preset that don't choose their own with WithRelay.
//
// They are meant for trying silk out and for development. They have limits,
// and may be slow or unavailable at any time. For anything others depend on,
// run your own: see https://neozmmv.github.io/silk/relay.
var DefaultRelays = []string{
	"https://silk1.neozmmv.dev",
}

// DefaultSTUNServers tell an endpoint its public address, which is needed for
// hole punching. They see that address, but not who it wants to talk to.
var DefaultSTUNServers = []string{
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
}

type config struct {
	key     *key.Key
	relays  []string
	lookups []lookup.Lookup
	rootCAs *x509.CertPool

	// fallbackRelays are only used to listen, and only if relays is empty.
	fallbackRelays []string

	punch bool
	stun  []string

	// authorize is nil without WithAuthorize, and also if it was given nil,
	// which newEndpoint refuses.
	authorize    func(peer key.PublicKey, protocol string) error
	hasAuthorize bool

	logger *slog.Logger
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
// Listeners use DefaultRelays, which are only meant for development, unless
// WithRelay chooses others. Endpoints that only dial need no relay, because
// the peer's record says which ones it uses.
func Default() Option {
	p := preset(nil, func() []lookup.Lookup { return []lookup.Lookup{lookup.MDNS(), lookup.DHT(), lookup.Pkarr()} })
	return func(c *config) {
		p(c)
		c.fallbackRelays = DefaultRelays
		c.punch = true
	}
}

// DHTOnly is a preset that finds peers only through the DHT. That depends on
// no particular server, and takes a few seconds. To listen, add WithRelay.
func DHTOnly() Option {
	p := preset(nil, func() []lookup.Lookup { return []lookup.Lookup{lookup.DHT()} })
	return func(c *config) {
		p(c)
		c.punch = true
	}
}

// LAN is a preset that only reaches peers on the local network, directly. It
// needs no servers and no internet connection.
func LAN() Option {
	return preset(nil, func() []lookup.Lookup { return []lookup.Lookup{lookup.MDNS()} })
}

// RelayOnly is a preset that reaches peers only through the given relays,
// never directly, and publishes nothing. Both peers must have at least one relay in common. The
// URLs follow the same rules as in WithRelay.
func RelayOnly(urls ...string) Option {
	return preset(urls, func() []lookup.Lookup { return nil })
}

// Minimal is a preset with no relay and no lookups, to build on with
// WithRelay and WithLookup.
func Minimal() Option {
	return preset(nil, func() []lookup.Lookup { return nil })
}

func preset(relays []string, lookups func() []lookup.Lookup) Option {
	return func(c *config) {
		c.relays = relays
		c.fallbackRelays = nil
		c.punch = false
		c.lookups = lookups()
	}
}

// WithRelay sets the relays where others can reach this endpoint, replacing
// any set before. The endpoint stays connected to all of them, up to four, so
// it can still be reached while some are down. Dialers try them in order.
//
// URLs must be https. "https://relay.example.com" is enough: the /relay path
// is added if there is none. Bind fails if none of them is a working silk
// relay.
//
// If the endpoint listens and has lookups, the URLs are published for anyone
// who knows the endpoint's key.
func WithRelay(urls ...string) Option {
	return func(c *config) { c.relays = urls }
}

// WithHolePunching sets whether connections that start on a relay look for a
// direct path. The Default and DHTOnly presets turn it on.
//
// Both peers must have it on. They then learn each other's IP addresses, and
// a listener's can be learned by anyone who dials it, except those refused by
// [WithAuthorize]. Turn it off to hide them behind the relay.
func WithHolePunching(on bool) Option {
	return func(c *config) { c.punch = on }
}

// WithSTUN sets the servers, as host:port, that tell the endpoint its public
// address, instead of DefaultSTUNServers. With none, hole punching only works
// if one of the peers doesn't need it, or both are on the same network.
func WithSTUN(servers ...string) Option {
	return func(c *config) { c.stun = servers }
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

// WithAuthorize sets a function that decides who may connect. It is called for
// every incoming connection, after the peer has proved that it owns its key. If
// it returns an error, the connection never reaches Accept, and hole punching
// doesn't tell the peer any IP address. Without this option, anyone who knows
// the endpoint's key can connect.
//
// protocol is the name given to Listen or ListenSession. Connections that this
// endpoint dials aren't checked. For a fixed list of peers, use [AllowKeys].
//
// The error is logged at debug level and never sent to the peer, which is only
// told that it isn't authorized. Its Dial waits for this decision, which takes
// one more round trip, and fails with [ErrUnauthorized]. With DialSession, or
// with silk before v0.3.0, dialing usually works and the connection then fails
// when used.
//
// Calls can happen at the same time, and a single Dial can cause several. A slow
// function only delays the connection it is deciding about. But up to 64 calls
// can run at once in an endpoint, and more connections are refused until one
// ends. There is no time limit, so a function that never returns takes one of
// those places forever.
//
// Closing the endpoint or the listener doesn't wait for the function, and what
// it decides afterwards has no effect. It isn't called again for connections
// already open, so refusing a peer later doesn't end them. Use
// [Endpoint.Disconnect] for that.
//
// A refused peer can still find out that the endpoint is online and which
// protocols it listens for. On the local network, mDNS also gives the
// endpoint's IP address to whoever asks for its exact key.
//
// If it is used more than once, the last one counts, as with other options.
// With a nil function, Bind returns an error instead of accepting everyone.
func WithAuthorize(authorize func(peer key.PublicKey, protocol string) error) Option {
	return func(c *config) { c.authorize, c.hasAuthorize = authorize, true }
}

var errNotAllowed = errors.New("silk: peer is not in the list of allowed keys")

// AllowKeys returns a function for [WithAuthorize] that accepts only the given
// peers, for any protocol. With no keys, it refuses everyone. The list can't be
// changed, and changing the slice afterwards has no effect. For one that changes
// while the program runs, see the example of [Endpoint.Disconnect].
//
// The zero PublicKey is ignored, because anyone could pretend to own it.
func AllowKeys(keys ...key.PublicKey) func(peer key.PublicKey, protocol string) error {
	allowed := make(map[key.PublicKey]bool, len(keys))
	for _, k := range keys {
		if k != (key.PublicKey{}) {
			allowed[k] = true
		}
	}
	return func(peer key.PublicKey, _ string) error {
		if !allowed[peer] {
			return errNotAllowed
		}
		return nil
	}
}

// WithRootCAs sets which certificate authorities are trusted when connecting
// to relays, for relays that use a private one. The default is the system's.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *config) { c.rootCAs = pool }
}

// WithLogger sets where problems in the background are logged, such as
// failing to publish. Peers refused by [WithAuthorize] are logged at debug
// level. The default is slog.Default().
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
