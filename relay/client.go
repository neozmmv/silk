package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/key"
)

const (
	clientPingInterval = 20 * time.Second
	clientPingTimeout  = 10 * time.Second
	clientSendTimeout  = 10 * time.Second
)

// ErrReplaced is returned by Recv when the relay dropped this connection
// because another one authenticated with the same key.
var ErrReplaced = errors.New("relay: replaced by another connection using the same key")

// Client is one authenticated connection to a relay. It does not reconnect:
// once Recv fails, the client is finished.
type Client struct {
	conn     *websocket.Conn
	stopPing context.CancelFunc
}

// Message is something the relay delivered.
type Message struct {
	// Peer is who sent Payload or, if Gone is set, who can't be reached.
	Peer key.PublicKey

	// Payload is the data that Peer sent. It is nil if Gone is set.
	Payload []byte

	// Gone means a packet sent to Peer was not delivered, because Peer is
	// not connected to this relay.
	Gone bool
}

// Connect connects to the relay at rawURL and proves ownership of k. Like
// Verify, it only accepts https and fails if the server isn't a silk relay.
// ctx only limits connecting. A nil transport means http.DefaultTransport.
func Connect(ctx context.Context, rawURL string, k key.Key, transport http.RoundTripper) (*Client, error) {
	if transport == nil {
		transport = http.DefaultTransport
	}
	conn, challenge, err := greet(ctx, rawURL, transport)
	if err != nil {
		return nil, err
	}

	auth := proto.ClientAuth{Key: k.Public()}
	copy(auth.Signature[:], k.Sign(proto.AuthMessage(challenge.Nonce)))
	if err := writeFrame(ctx, conn, auth); err != nil {
		conn.CloseNow()
		return nil, fmt.Errorf("relay: authenticate: %w", err)
	}
	frame, _, err := readFrame(ctx, conn)
	if err != nil {
		conn.CloseNow()
		return nil, fmt.Errorf("relay: authenticate: %w", err)
	}
	if _, ok := frame.(proto.ServerAuthOK); !ok {
		conn.CloseNow()
		return nil, fmt.Errorf("relay: authenticate: unexpected frame type 0x%02x", byte(frame.Type()))
	}

	pingCtx, stopPing := context.WithCancel(context.Background())
	c := &Client{conn: conn, stopPing: stopPing}
	go c.keepAlive(pingCtx)
	return c, nil
}

// keepAlive closes the connection if the relay stops answering, which makes
// Recv fail. Pongs are only processed while something is calling Recv.
func (c *Client) keepAlive(ctx context.Context) {
	ticker := time.NewTicker(clientPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pingCtx, cancel := context.WithTimeout(ctx, clientPingTimeout)
		err := c.conn.Ping(pingCtx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				c.conn.CloseNow()
			}
			return
		}
	}
}

// Send asks the relay to deliver payload to dst. Success only means it was
// sent to the relay. It is safe to call from several goroutines.
func (c *Client) Send(dst key.PublicKey, payload []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), clientSendTimeout)
	defer cancel()
	return writeFrame(ctx, c.conn, proto.SendPacket{Dst: dst, Payload: payload})
}

// Recv waits for the next message. Only one goroutine may call it at a time,
// and something should always be calling it, or the connection looks dead.
func (c *Client) Recv() (Message, error) {
	for {
		frame, _, err := readFrame(context.Background(), c.conn)
		if err != nil {
			c.stopPing()
			if websocket.CloseStatus(err) == StatusReplaced {
				return Message{}, ErrReplaced
			}
			return Message{}, err
		}
		switch f := frame.(type) {
		case proto.RecvPacket:
			return Message{Peer: f.Src, Payload: f.Payload}, nil
		case proto.PeerGone:
			return Message{Peer: f.Key, Gone: true}, nil
		}
		// Ignore anything else, so relays can add frames later.
	}
}

// Close disconnects from the relay.
func (c *Client) Close() error {
	c.stopPing()
	return c.conn.Close(websocket.StatusNormalClosure, "")
}
