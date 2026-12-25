package silk

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"

	"github.com/neozmmv/silk/key"
)

type config struct {
	key      *key.Key
	relayURL string
	rootCAs  *x509.CertPool
}

// Option configures an Endpoint. Presets are options too. Options apply in
// order, so later ones override earlier ones.
type Option func(*config)

// RelayOnly is a preset that reaches peers only through the relay at url.
// Both peers must use the same relay.
//
// The URL must be https. "https://relay.example.com" is enough: the /relay
// path is added if there is none. Bind fails if it isn't a silk relay.
func RelayOnly(url string) Option {
	return func(c *config) { c.relayURL = url }
}

// WithKey sets the endpoint's identity. The default is a new random key. Two
// running endpoints must not share a key: the relay keeps only the newest.
func WithKey(k key.Key) Option {
	return func(c *config) { c.key = &k }
}

// WithRootCAs sets which certificate authorities are trusted when connecting
// to a relay, for relays that use a private one. The default is the system's.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *config) { c.rootCAs = pool }
}

func (c *config) transport() http.RoundTripper {
	if c.rootCAs == nil {
		return http.DefaultTransport
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: c.rootCAs}
	return t
}
