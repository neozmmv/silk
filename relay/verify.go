package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
)

// Path is where a relay is mounted, and the path ParseURL adds to a URL that
// has none.
const Path = "/relay"

// verifyTimeout bounds Verify when the caller's context has no deadline.
const verifyTimeout = 10 * time.Second

var (
	// ErrInvalidURL is returned for relay URLs that can't be used, including
	// any that are not https.
	ErrInvalidURL = errors.New("relay: invalid URL")

	// ErrNotRelay is returned when a server answers but isn't a silk relay.
	ErrNotRelay = errors.New("relay: not a silk relay")

	// ErrVersion is returned when a silk relay speaks another version of
	// the protocol.
	ErrVersion = errors.New("relay: unsupported protocol version")
)

// ParseURL checks a relay URL and returns its full form. Only https is
// accepted. "https://relay.example.com" becomes
// "https://relay.example.com/relay"; a URL that has a path keeps it.
func ParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	switch {
	case u.Scheme != "https":
		return nil, fmt.Errorf("%w: must start with https://", ErrInvalidURL)
	case u.Hostname() == "":
		return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("%w: only a host, port and path are allowed", ErrInvalidURL)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = Path
	}
	// One spelling per relay, so that URLs can be compared.
	u.Host = strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	return u, nil
}

// Verify checks that rawURL is a silk relay this version can use. It
// connects over https and expects the greeting every relay sends first. It
// does not authenticate, so no identity is revealed.
//
// It returns ErrInvalidURL, ErrNotRelay or ErrVersion for those cases, and
// other errors if the server can't be reached. TLS proves the server owns
// its domain; whether to trust that domain is up to the caller.
func Verify(ctx context.Context, rawURL string) error {
	return verify(ctx, rawURL, http.DefaultTransport)
}

func verify(ctx context.Context, rawURL string, transport http.RoundTripper) error {
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	conn, _, err := greet(ctx, rawURL, transport)
	if err != nil {
		return err
	}
	conn.CloseNow()
	return nil
}

// greet connects to a relay and reads its challenge, which is what proves
// the server is a silk relay. The caller must close the connection.
func greet(ctx context.Context, rawURL string, transport http.RoundTripper) (*websocket.Conn, proto.ServerChallenge, error) {
	var none proto.ServerChallenge
	u, err := ParseURL(rawURL)
	if err != nil {
		return nil, none, err
	}

	client := &http.Client{
		Transport: transport,
		// Following a redirect could lead to another host or to plain http.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	conn, resp, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		switch {
		case resp == nil: // no HTTP answer at all: DNS, network or TLS
			return nil, none, fmt.Errorf("relay: connect to %s: %w", u, err)
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			// A real relay that is full, or a proxy whose relay is down.
			return nil, none, fmt.Errorf("relay: %s is unavailable: %s", u, resp.Status)
		default:
			return nil, none, fmt.Errorf("%w: %s: %v", ErrNotRelay, u, err)
		}
	}
	conn.SetReadLimit(proto.MaxFrameSize)

	frame, _, err := readFrame(ctx, conn)
	if err != nil {
		conn.CloseNow()
		return nil, none, fmt.Errorf("%w: %s: %v", ErrNotRelay, u, err)
	}
	challenge, ok := frame.(proto.ServerChallenge)
	if !ok {
		conn.CloseNow()
		return nil, none, fmt.Errorf("%w: %s: unexpected greeting", ErrNotRelay, u)
	}
	if challenge.Version != proto.Version {
		conn.CloseNow()
		return nil, none, fmt.Errorf("%w: %s uses version %d, want %d", ErrVersion, u, challenge.Version, proto.Version)
	}
	return conn, challenge, nil
}
