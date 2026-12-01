package relay

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/key"
)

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

func TestHandshakeOK(t *testing.T) {
	// A test should never hang forever either.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Start the relay on a random local port.
	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	// Connect as a client.
	conn, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	// The client's identity.
	k, err := key.Generate()
	if err != nil {
		t.Fatal(err)
	}

	// this is the server challenge
	frame := readTestFrame(t, ctx, conn)
	challenge, ok := frame.(proto.ServerChallenge)
	if !ok {
		t.Fatalf("expected ServerChallenge, got %v", frame.Type())
	}

	// gets the signed nonce
	signed := k.Sign(proto.AuthMessage(challenge.Nonce))

	// builds a ClientAuth frame with the signed nonce

	auth := proto.ClientAuth{
		Key:       k.Public(),
		Signature: [64]byte(signed),
	}

	writeTestFrame(t, ctx, conn, auth)

	frame = readTestFrame(t, ctx, conn)
	if _, ok := frame.(proto.ServerAuthOK); !ok {
		t.Fatalf("expected ServerAuthOK, got %v", frame.Type())
	}

	// ping test
	ping := proto.Ping{Data: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}}
	writeTestFrame(t, ctx, conn, ping)

	frame = readTestFrame(t, ctx, conn)
	if frame.Type() != proto.TypePong {
		// not pong
		t.Fatalf("type: expected pong, got: %v", frame.Type())
	}
	if frame.(proto.Pong).Data != ping.Data {
		t.Fatalf("different response data: %v", ping.Data)
	}
	fmt.Printf("frame content: %v\n", frame.(proto.Pong).Data)
}

func TestBadHandshake(t *testing.T) {
	// A test should never hang forever either.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Start the relay on a random local port.
	srv := httptest.NewServer(NewServer())
	defer srv.Close()

	// Connect as a client.
	conn, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	// The client's identity.
	k, err := key.Generate()
	if err != nil {
		t.Fatal(err)
	}

	// this is the server challenge
	frame := readTestFrame(t, ctx, conn)
	challenge, ok := frame.(proto.ServerChallenge)
	if !ok {
		t.Fatalf("expected ServerChallenge, got %v", frame.Type())
	}

	// signs badly
	signed := k.Sign(challenge.Nonce[:])

	auth := proto.ClientAuth{
		Key:       k.Public(),
		Signature: [64]byte(signed),
	}

	writeTestFrame(t, ctx, conn, auth)

	_, _, err = conn.Read(ctx)
	if err == nil {
		t.Fatal("expected the server to close the connection, got a message")
	}

	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected StatusPolicyViolation, got %v", err)
	}
}
