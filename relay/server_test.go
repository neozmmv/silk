package relay

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/key"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// testContext returns a context that is cancelled after a few seconds, so a
// broken test fails instead of hanging forever.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// startRelay runs a relay on a random local port and returns its URL.
// The server is shut down when the test ends.
func startRelay(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(NewServer())
	t.Cleanup(srv.Close)
	return srv.URL
}

// readTestFrame reads one message from the connection and decodes it.
func readTestFrame(t *testing.T, ctx context.Context, conn *websocket.Conn) proto.Frame {
	t.Helper()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	frame, err := proto.Decode(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return frame
}

// writeTestFrame encodes a frame and sends it.
func writeTestFrame(t *testing.T, ctx context.Context, conn *websocket.Conn, f proto.Frame) {
	t.Helper()
	data, err := proto.Encode(f)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, data); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// dial opens a WebSocket to the relay without doing the handshake.
// The connection is closed when the test ends.
func dial(t *testing.T, ctx context.Context, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// t.Cleanup instead of defer: a defer here would close the connection
	// as soon as this helper returns, but the test still needs it.
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

// generateKey creates a new identity or fails the test.
func generateKey(t *testing.T) key.Key {
	t.Helper()
	k, err := key.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return k
}

// readChallenge reads the first frame from the relay and checks that it is
// a ServerChallenge.
func readChallenge(t *testing.T, ctx context.Context, conn *websocket.Conn) proto.ServerChallenge {
	t.Helper()
	frame := readTestFrame(t, ctx, conn)
	challenge, ok := frame.(proto.ServerChallenge)
	if !ok {
		t.Fatalf("expected ServerChallenge, got %v", frame.Type())
	}
	return challenge
}

// connectPeer dials the relay and completes the handshake, returning the
// authenticated connection and the identity it used.
func connectPeer(t *testing.T, ctx context.Context, url string) (*websocket.Conn, key.Key) {
	t.Helper()
	conn := dial(t, ctx, url)
	k := generateKey(t)

	// Sign the challenge the same way a real client would.
	challenge := readChallenge(t, ctx, conn)
	sig := k.Sign(proto.AuthMessage(challenge.Nonce))
	writeTestFrame(t, ctx, conn, proto.ClientAuth{
		Key:       k.Public(),
		Signature: [64]byte(sig),
	})

	frame := readTestFrame(t, ctx, conn)
	if _, ok := frame.(proto.ServerAuthOK); !ok {
		t.Fatalf("expected ServerAuthOK, got %v", frame.Type())
	}
	return conn, k
}

// pingPong sends a Ping and checks that a Pong with the same data comes back.
//
// Besides testing ping itself, a successful round trip proves the relay has
// entered its serve loop for this peer, which only happens after the peer
// was registered. Tests use it to wait until a peer is reachable.
func pingPong(t *testing.T, ctx context.Context, conn *websocket.Conn) {
	t.Helper()
	ping := proto.Ping{Data: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}}
	writeTestFrame(t, ctx, conn, ping)

	frame := readTestFrame(t, ctx, conn)
	pong, ok := frame.(proto.Pong)
	if !ok {
		t.Fatalf("expected Pong, got %v", frame.Type())
	}
	if pong.Data != ping.Data {
		t.Fatalf("pong data: got %v, want %v", pong.Data, ping.Data)
	}
}

// ---------------------------------------------------------------------------
// Handshake
// ---------------------------------------------------------------------------

func TestHandshakeOK(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	// connectPeer already fails the test if the handshake doesn't succeed.
	conn, _ := connectPeer(t, ctx, url)

	// The connection must stay open after auth and answer pings.
	pingPong(t, ctx, conn)
}

func TestHandshakeBadSignature(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	conn := dial(t, ctx, url)
	k := generateKey(t)
	challenge := readChallenge(t, ctx, conn)

	// Sign the raw nonce instead of proto.AuthMessage(nonce): the signature
	// is valid ed25519, but over the wrong bytes.
	sig := k.Sign(challenge.Nonce[:])
	writeTestFrame(t, ctx, conn, proto.ClientAuth{
		Key:       k.Public(),
		Signature: [64]byte(sig),
	})

	// Instead of ServerAuthOK, the relay must close the connection.
	_, _, err := conn.Read(ctx)
	if err == nil {
		t.Fatal("expected the relay to close the connection, got a message")
	}
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected StatusPolicyViolation, got %v", err)
	}
}

func TestHandshakeWrongFrame(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	conn := dial(t, ctx, url)
	readChallenge(t, ctx, conn)

	// Answer the challenge with a Ping instead of ClientAuth.
	writeTestFrame(t, ctx, conn, proto.Ping{})

	_, _, err := conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected StatusPolicyViolation, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Forwarding
// ---------------------------------------------------------------------------

func TestForward(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	connA, keyA := connectPeer(t, ctx, url)
	connB, keyB := connectPeer(t, ctx, url)

	// Make sure B is registered before A sends anything (see pingPong).
	pingPong(t, ctx, connB)

	payload := []byte("hello from A")
	writeTestFrame(t, ctx, connA, proto.SendPacket{
		Dst:     keyB.Public(),
		Payload: payload,
	})

	frame := readTestFrame(t, ctx, connB)
	recv, ok := frame.(proto.RecvPacket)
	if !ok {
		t.Fatalf("expected RecvPacket, got %v", frame.Type())
	}
	// The relay must stamp the sender's authenticated key as the source.
	if recv.Src != keyA.Public() {
		t.Fatalf("src: got %v, want %v", recv.Src, keyA.Public())
	}
	// == doesn't work on slices; bytes.Equal compares the contents.
	if !bytes.Equal(recv.Payload, payload) {
		t.Fatalf("payload: got %q, want %q", recv.Payload, payload)
	}
}

func TestForwardBothWays(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	connA, keyA := connectPeer(t, ctx, url)
	connB, keyB := connectPeer(t, ctx, url)
	pingPong(t, ctx, connA)
	pingPong(t, ctx, connB)

	// A -> B
	writeTestFrame(t, ctx, connA, proto.SendPacket{Dst: keyB.Public(), Payload: []byte("ping")})
	if recv, ok := readTestFrame(t, ctx, connB).(proto.RecvPacket); !ok || string(recv.Payload) != "ping" {
		t.Fatalf("B did not receive A's packet: %+v", recv)
	}

	// B answers A, using the source it was given.
	writeTestFrame(t, ctx, connB, proto.SendPacket{Dst: keyA.Public(), Payload: []byte("pong")})
	recv, ok := readTestFrame(t, ctx, connA).(proto.RecvPacket)
	if !ok || string(recv.Payload) != "pong" || recv.Src != keyB.Public() {
		t.Fatalf("A did not receive B's reply: %+v", recv)
	}
}

func TestPeerGone(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	connA, _ := connectPeer(t, ctx, url)

	// A key that never connected to this relay.
	nobody := generateKey(t).Public()

	writeTestFrame(t, ctx, connA, proto.SendPacket{
		Dst:     nobody,
		Payload: []byte("anyone there?"),
	})

	frame := readTestFrame(t, ctx, connA)
	gone, ok := frame.(proto.PeerGone)
	if !ok {
		t.Fatalf("expected PeerGone, got %v", frame.Type())
	}
	if gone.Key != nobody {
		t.Fatalf("PeerGone key: got %v, want %v", gone.Key, nobody)
	}
}

func TestPeerGoneAfterDisconnect(t *testing.T) {
	ctx := testContext(t)
	url := startRelay(t)

	connA, _ := connectPeer(t, ctx, url)
	connB, keyB := connectPeer(t, ctx, url)
	pingPong(t, ctx, connB)

	// B leaves.
	connB.Close(websocket.StatusNormalClosure, "bye")

	// The relay notices B's disconnect asynchronously, in B's own goroutine,
	// so A retries for a short while until it starts getting PeerGone.
	//
	// While B is still registered, the relay tries to deliver and A gets no
	// answer at all, so reading would block. To avoid that, every attempt is
	// followed by a Ping: the relay handles A's frames in order, so A gets
	// either "PeerGone, then Pong" (B is gone) or just "Pong" (not yet).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		writeTestFrame(t, ctx, connA, proto.SendPacket{Dst: keyB.Public(), Payload: []byte("still there?")})
		writeTestFrame(t, ctx, connA, proto.Ping{})

		switch frame := readTestFrame(t, ctx, connA).(type) {
		case proto.PeerGone:
			return // B was unregistered, as expected
		case proto.Pong:
			time.Sleep(20 * time.Millisecond) // not yet, try again
		default:
			t.Fatalf("unexpected frame %v", frame.Type())
		}
	}
	t.Fatal("relay kept B registered after it disconnected")
}
