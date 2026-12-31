// Package snippets holds the short examples shown in the docs, so that they
// are compiled and can't go out of date unnoticed.
package snippets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/relay"
)

func saveKey() error {
	// #region key
	k, err := key.LoadOrGenerate("silk.key")
	if err != nil {
		return err
	}
	fmt.Println("my public key is", k.Public())

	ln, err := silk.Listen("myapp/1", silk.WithKey(k))
	// #endregion key
	if err != nil {
		return err
	}
	return ln.Close()
}

func ownRelays() (*silk.Listener, error) {
	// #region relays
	ln, err := silk.Listen("myapp/1",
		silk.WithRelay("https://relay1.example.com", "https://relay2.example.com"))
	// #endregion relays
	return ln, err
}

func endpoint(peerKey string, k key.Key) error {
	// #region endpoint
	ep, err := silk.Bind(context.Background(), silk.WithKey(k))
	if err != nil {
		return err
	}
	defer ep.Close()

	chat, err := ep.Listen("chat/1") // a net.Listener
	if err != nil {
		return err
	}
	files, err := ep.Listen("files/1")
	if err != nil {
		return err
	}
	conn, err := ep.Dial(peerKey, "chat/1") // a net.Conn
	// #endregion endpoint
	_, _, _ = chat, files, conn
	return err
}

func sessionDial(ctx context.Context, ep *silk.Endpoint, peerKey string) error {
	// #region session-dial
	session, err := ep.DialSession(ctx, peerKey, "myapp/1")
	if err != nil {
		return err
	}
	stream, err := session.OpenStream(ctx) // a net.Conn, open as many as you need
	// #endregion session-dial
	_ = stream
	return err
}

func sessionListen(ctx context.Context, ep *silk.Endpoint) error {
	// #region session-listen
	ln, err := ep.ListenSession("myapp/1")
	if err != nil {
		return err
	}
	session, err := ln.Accept(ctx)
	if err != nil {
		return err
	}
	stream, err := session.AcceptStream(ctx)
	// #endregion session-listen
	_ = stream
	return err
}

func defaultPreset(peerKey string) {
	// #region default
	// One side
	ln, err := silk.Listen("myapp/1", silk.WithRelay("https://relay.example.com"))

	// The other side
	conn, err := silk.Dial(peerKey, "myapp/1")
	// #endregion default
	_, _, _ = ln, conn, err
}

func lanPreset(peerKey string) {
	// #region lan
	// One side
	ln, err := silk.Listen("myapp/1", silk.LAN())

	// The other side
	conn, err := silk.Dial(peerKey, "myapp/1", silk.LAN())
	// #endregion lan
	_, _, _ = ln, conn, err
}

func dhtonlyPreset(peerKey string) {
	// #region dhtonly
	// One side
	ln, err := silk.Listen("myapp/1", silk.DHTOnly(),
		silk.WithRelay("https://relay.example.com"))

	// The other side
	conn, err := silk.Dial(peerKey, "myapp/1", silk.DHTOnly())
	// #endregion dhtonly
	_, _, _ = ln, conn, err
}

func relayonlyPreset(peerKey string) {
	// #region relayonly
	// One side
	ln, err := silk.Listen("myapp/1", silk.RelayOnly("https://relay.example.com"))

	// The other side
	conn, err := silk.Dial(peerKey, "myapp/1", silk.RelayOnly("https://relay.example.com"))
	// #endregion relayonly
	_, _, _ = ln, conn, err
}

func minimalPreset(peerKey string) {
	// #region minimal
	// Only the local network and your own servers, but with direct connections.
	opts := []silk.Option{
		silk.Minimal(),
		silk.WithLookup(silk.MDNS(), silk.Pkarr("https://pkarr.example.com")),
		silk.WithRelay("https://relay.example.com"),
		silk.WithHolePunching(true),
	}

	// One side
	ln, err := silk.Listen("myapp/1", opts...)

	// The other side
	conn, err := silk.Dial(peerKey, "myapp/1", opts...)
	// #endregion minimal
	_, _, _ = ln, conn, err
}

func allow(friendKey string) (*silk.Listener, error) {
	// #region allow
	friend, err := key.ParsePublicKey(friendKey)
	if err != nil {
		return nil, err
	}
	ln, err := silk.Listen("myapp/1", silk.WithAuthorize(silk.AllowKeys(friend)))
	// #endregion allow
	return ln, err
}

func authorize(isFriend, isAdmin func(key.PublicKey) bool) (*silk.Endpoint, error) {
	// #region authorize
	ep, err := silk.Bind(context.Background(),
		silk.WithAuthorize(func(peer key.PublicKey, protocol string) error {
			if protocol == "admin/1" && !isAdmin(peer) {
				return errors.New("not an admin")
			}
			if !isFriend(peer) {
				return errors.New("not a friend")
			}
			return nil
		}))
	// #endregion authorize
	return ep, err
}

// #region friends
// friends can change while the program runs. Several goroutines use it.
type friends struct {
	mu      sync.RWMutex
	allowed map[key.PublicKey]bool
}

func (f *friends) has(peer key.PublicKey) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.allowed[peer]
}

func (f *friends) authorize(peer key.PublicKey, _ string) error {
	if !f.has(peer) {
		return errors.New("not a friend")
	}
	return nil
}

// revoke changes the list first, so that the peer can't come back in between.
func (f *friends) revoke(ep *silk.Endpoint, peer key.PublicKey) {
	f.mu.Lock()
	delete(f.allowed, peer)
	f.mu.Unlock()
	ep.Disconnect(peer)
}

// #endregion friends

func revocable(list *friends) (*silk.Endpoint, error) {
	// #region revocable
	ep, err := silk.Bind(context.Background(), silk.WithAuthorize(list.authorize))
	// #endregion revocable
	return ep, err
}

// #region reconnect
// keepConnected dials a friend again whenever the connection ends.
func keepConnected(ep *silk.Endpoint, list *friends, peer key.PublicKey, handle func(net.Conn)) {
	for list.has(peer) {
		conn, err := ep.Dial(peer.String(), "myapp/1")
		if err == nil {
			// It may have been revoked just before Dial began.
			if list.has(peer) {
				handle(conn) // your own function, until the connection ends
			}
			conn.Close()
		}
		time.Sleep(3 * time.Second)
	}
}

// #endregion reconnect

func dialErrors(peerKey string) error {
	// #region errors
	conn, err := silk.Dial(peerKey, "myapp/1")
	switch {
	case errors.Is(err, silk.ErrPeerNotFound):
		// No record: never started, only just started, or a wrong key.
	case errors.Is(err, silk.ErrPeerOffline):
		// Found, but not connected to its relay right now.
	case errors.Is(err, silk.ErrUnauthorized):
		// Online, but it doesn't allow this peer's key, or just disconnected it.
	case errors.Is(err, silk.ErrProtocolRefused):
		// Online, but not listening for "myapp/1".
	case err != nil:
		// Anything else, such as a timeout or a relay that can't be reached.
	}
	// #endregion errors
	_ = conn
	return err
}

func dialTimeout(peerKey string) (net.Conn, error) {
	// #region timeout
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := silk.DialContext(ctx, peerKey, "myapp/1")
	// #endregion timeout
	return conn, err
}

func verify() error {
	// #region verify
	err := relay.Verify(context.Background(), "https://relay.example.com")
	// #endregion verify
	return err
}

func useJSON(conn net.Conn) error {
	// #region json
	type message struct{ From, Text string }

	// conn comes from silk.Dial or Accept.
	err := json.NewEncoder(conn).Encode(message{"ana", "hi!"})
	// #endregion json
	return err
}
