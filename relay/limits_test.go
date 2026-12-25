package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/key"
)

// startServer is like startRelay, but for tests that need the Server itself.
func startServer(t *testing.T, s *Server) string {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv.URL
}

// authenticate completes the handshake using an existing identity.
func authenticate(t *testing.T, ctx context.Context, conn *websocket.Conn, k key.Key) {
	t.Helper()
	challenge := readChallenge(t, ctx, conn)
	writeTestFrame(t, ctx, conn, proto.ClientAuth{
		Key:       k.Public(),
		Signature: [64]byte(k.Sign(proto.AuthMessage(challenge.Nonce))),
	})
	if f, ok := readTestFrame(t, ctx, conn).(proto.ServerAuthOK); !ok {
		t.Fatalf("expected ServerAuthOK, got %v", f)
	}
}

// waitUntil retries cond for a short while.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A peer that never reads must not slow down whoever sends to it.
func TestSlowReceiverDoesNotBlockSender(t *testing.T) {
	ctx := testContext(t)
	url := startServer(t, NewServer(WithRateLimit(1<<30)))
	sender, _ := connectPeer(t, ctx, url)
	_, slow := connectPeer(t, ctx, url) // its connection is never read again

	// Far more than the queue and the socket buffers can hold.
	payload := make([]byte, proto.MaxPayloadSize)
	start := time.Now()
	for range 400 {
		writeTestFrame(t, ctx, sender, proto.SendPacket{Dst: slow.Public(), Payload: payload})
	}
	pingPong(t, ctx, sender)
	if d := time.Since(start); d > writeTimeout/2 {
		t.Fatalf("sender was held up for %v", d)
	}
}

func TestQueueIsBounded(t *testing.T) {
	p := newPeer(nil, nil)
	f := proto.RecvPacket{Payload: make([]byte, proto.MaxPayloadSize)}
	for i := 0; ; i++ {
		ok, err := p.enqueue(f)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if i > maxQueuedFrames {
			t.Fatal("queue never filled up")
		}
	}
	if n := p.queuedBytes.Load(); n > maxQueuedBytes {
		t.Fatalf("%d bytes queued, limit is %d", n, maxQueuedBytes)
	}
}

func TestReconnectReplacesOldConnection(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)
	k := generateKey(t)

	first := dial(t, ctx, url)
	authenticate(t, ctx, first, k)
	second := dial(t, ctx, url)
	authenticate(t, ctx, second, k)

	if _, _, err := first.Read(ctx); websocket.CloseStatus(err) != StatusReplaced {
		t.Fatalf("old connection: got %v, want StatusReplaced", err)
	}

	// The old connection's cleanup must leave the new one reachable.
	sender, _ := connectPeer(t, ctx, url)
	writeTestFrame(t, ctx, sender, proto.SendPacket{Dst: k.Public(), Payload: []byte("hi")})
	if f, ok := readTestFrame(t, ctx, second).(proto.RecvPacket); !ok || string(f.Payload) != "hi" {
		t.Fatalf("new connection did not get the packet: %+v", f)
	}
}

func TestDeadPeerIsRemoved(t *testing.T) {
	ctx := testContext(t)
	s := NewServer()
	s.keepAliveInterval = 20 * time.Millisecond
	s.keepAliveTimeout = 50 * time.Millisecond
	url := startServer(t, s)

	// The client library only answers pings while something is reading, so
	// a connection nobody reads looks dead to the relay.
	_, k := connectPeer(t, ctx, url)
	waitUntil(t, "dead peer to be removed", func() bool {
		_, ok := s.lookup(k.Public())
		return !ok
	})
}

func TestIdlePeerIsKept(t *testing.T) {
	ctx := testContext(t)
	s := NewServer()
	s.keepAliveInterval = 20 * time.Millisecond
	s.keepAliveTimeout = time.Second
	url := startServer(t, s)

	conn, k := connectPeer(t, ctx, url)
	conn.CloseRead(ctx) // reads in the background, which answers pings
	time.Sleep(300 * time.Millisecond)
	if _, ok := s.lookup(k.Public()); !ok {
		t.Fatal("an idle but healthy peer was disconnected")
	}
}

func TestMaxConns(t *testing.T) {
	ctx := testContext(t)
	url := startServer(t, NewServer(WithMaxConns(1)))
	first, _ := connectPeer(t, ctx, url)

	_, resp, err := websocket.Dial(ctx, url, nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second connection: got %v, want 503", err)
	}

	// Leaving frees the slot.
	first.Close(websocket.StatusNormalClosure, "")
	waitUntil(t, "slot to be freed", func() bool {
		conn, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			return false
		}
		conn.CloseNow()
		return true
	})
}

func TestRateLimitSlowsSender(t *testing.T) {
	ctx := testContext(t)
	const limit = 200_000
	url := startServer(t, NewServer(WithRateLimit(limit)))
	conn, _ := connectPeer(t, ctx, url)

	// Send one second's burst plus half a second more.
	payload := make([]byte, 30_000)
	start := time.Now()
	for range 10 {
		writeTestFrame(t, ctx, conn, proto.SendPacket{Payload: payload})
	}
	for range 10 { // nobody has the zero key, so each one gets a PeerGone
		readTestFrame(t, ctx, conn)
	}
	if d := time.Since(start); d < 400*time.Millisecond {
		t.Fatalf("300 kB passed in %v with a limit of 200 kB/s", d)
	}
}

func TestClose(t *testing.T) {
	ctx := testContext(t)
	s := NewServer()
	url := startServer(t, s)
	conn, _ := connectPeer(t, ctx, url)
	dial(t, ctx, url) // still authenticating; must not keep Close waiting

	readErr := make(chan error, 1)
	go func() {
		_, _, err := conn.Read(ctx)
		readErr <- err
	}()

	start := time.Now()
	s.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Close took %v", d)
	}
	if err := <-readErr; websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("peer got %v, want StatusGoingAway", err)
	}
	if _, resp, err := websocket.Dial(ctx, url, nil); err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("after Close: got %v, want 503", err)
	}
}
