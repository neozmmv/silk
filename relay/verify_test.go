package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
)

func TestParseURL(t *testing.T) {
	valid := map[string]string{
		"https://relay.example.com":        "https://relay.example.com/relay",
		"https://relay.example.com/":       "https://relay.example.com/relay",
		"https://relay.example.com:8443":   "https://relay.example.com:8443/relay",
		"https://Relay.Example.com:443":    "https://relay.example.com/relay",
		"https://example.com/custom/relay": "https://example.com/custom/relay",
	}
	for in, want := range valid {
		u, err := ParseURL(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
		} else if u.String() != want {
			t.Errorf("%q: got %q, want %q", in, u, want)
		}
	}

	for _, in := range []string{
		"", "relay.example.com", "http://relay.example.com", "ws://relay.example.com",
		"wss://relay.example.com", "https://", "https://:443", "https://user:pw@example.com",
		"https://example.com?a=b", "https://example.com#x",
	} {
		if _, err := ParseURL(in); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("%q: got %v, want ErrInvalidURL", in, err)
		}
	}
}

// greetServer returns a WebSocket server that sends one message and hangs up.
func greetServer(typ websocket.MessageType, msg []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conn.Write(r.Context(), typ, msg)
		conn.Close(websocket.StatusNormalClosure, "")
	}
}

func TestVerify(t *testing.T) {
	future, err := proto.Encode(proto.ServerChallenge{Version: proto.Version + 1})
	if err != nil {
		t.Fatal(err)
	}
	pong, err := proto.Encode(proto.Pong{})
	if err != nil {
		t.Fatal(err)
	}
	relaySrv := httptest.NewTLSServer(NewServer())
	defer relaySrv.Close()

	tests := []struct {
		name    string
		handler http.Handler
		want    error // nil means Verify must succeed
	}{
		{"silk relay", NewServer(), nil},
		{"normal website", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hi")) }), ErrNotRelay},
		{"not found", http.NotFoundHandler(), ErrNotRelay},
		{"redirect to a real relay", http.RedirectHandler(relaySrv.URL+Path, http.StatusFound), ErrNotRelay},
		{"other websocket server", greetServer(websocket.MessageText, []byte("welcome")), ErrNotRelay},
		{"wrong first frame", greetServer(websocket.MessageBinary, pong), ErrNotRelay},
		{"other version", greetServer(websocket.MessageBinary, future), ErrVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(tt.handler)
			defer srv.Close()
			err := verify(testContext(t), srv.URL, srv.Client().Transport)
			if !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

// A full relay is still a relay, so it must not be reported as ErrNotRelay.
func TestVerifyUnavailable(t *testing.T) {
	s := NewServer()
	s.Close()
	srv := httptest.NewTLSServer(s)
	defer srv.Close()
	err := verify(testContext(t), srv.URL, srv.Client().Transport)
	if err == nil || errors.Is(err, ErrNotRelay) {
		t.Fatalf("got %v, want an unavailable error", err)
	}
}

func TestVerifyRejectsUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(NewServer())
	defer srv.Close()
	// The default transport does not trust the test server's certificate.
	if err := Verify(testContext(t), srv.URL); err == nil {
		t.Fatal("an untrusted certificate was accepted")
	}
}
