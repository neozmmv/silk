// Package snippets holds the short examples shown in the docs, so that they
// are compiled and can't go out of date unnoticed.
package snippets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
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

func endpoint(peer key.PublicKey) error {
	// #region endpoint
	ctx := context.Background()

	ep, err := silk.Bind(ctx)
	if err != nil {
		return err
	}
	defer ep.Close()

	chat, err := ep.Listen("chat/1")
	if err != nil {
		return err
	}
	files, err := ep.Listen("files/1")
	if err != nil {
		return err
	}

	// peer is the public key of someone else.
	conn, err := ep.Dial(ctx, peer, "chat/1")
	// #endregion endpoint
	_, _, _ = chat, files, conn
	return err
}

func lanPreset() (*silk.Listener, error) {
	// #region lan
	ln, err := silk.Listen("myapp/1", silk.LAN())
	// #endregion lan
	return ln, err
}

func dhtonlyPreset() (*silk.Listener, error) {
	// #region dhtonly
	ln, err := silk.Listen("myapp/1", silk.DHTOnly(),
		silk.WithRelay("https://relay.example.com")) // only needed to listen
	// #endregion dhtonly
	return ln, err
}

func relayonlyPreset() (*silk.Listener, error) {
	// #region relayonly
	ln, err := silk.Listen("myapp/1", silk.RelayOnly("https://relay.example.com"))
	// #endregion relayonly
	return ln, err
}

func minimalPreset() (*silk.Listener, error) {
	// #region minimal
	ln, err := silk.Listen("myapp/1", silk.Minimal(),
		silk.WithLookup(silk.MDNS(), silk.Pkarr("https://pkarr.example.com")),
		silk.WithRelay("https://relay.example.com"),
		silk.WithHolePunching(true))
	// #endregion minimal
	return ln, err
}

func allow(friend key.PublicKey, handle func(*silk.Conn)) error {
	// #region allow
	ctx := context.Background()
	allowed := map[key.PublicKey]bool{
		friend: true, // the public key of someone you know
	}

	ln, err := silk.Listen("myapp/1")
	if err != nil {
		return err
	}
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			return err
		}
		if !allowed[conn.RemoteKey()] {
			conn.Close()
			continue
		}
		go handle(conn) // your own function
	}
	// #endregion allow
}

func dialErrors(peer key.PublicKey) error {
	// #region errors
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// peer is the public key you want to reach.
	conn, err := silk.Dial(ctx, peer, "myapp/1")
	switch {
	case errors.Is(err, silk.ErrPeerNotFound):
		// No record: never started, only just started, or a wrong key.
	case errors.Is(err, silk.ErrPeerOffline):
		// Found, but not connected to its relay right now.
	case errors.Is(err, silk.ErrProtocolRefused):
		// Online, but not listening for "myapp/1".
	case err != nil:
		// Anything else, such as a timeout or a relay that can't be reached.
	}
	// #endregion errors
	_ = conn
	return err
}

func closed(conn *silk.Conn) error {
	// #region closed
	// conn is a connection from Dial or Accept.
	stream, err := conn.AcceptStream(context.Background())
	if errors.Is(err, net.ErrClosed) {
		return nil // the connection was closed, by either side
	}
	// #endregion closed
	_ = stream
	return err
}

func verify() error {
	// #region verify
	err := relay.Verify(context.Background(), "https://relay.example.com")
	// #endregion verify
	return err
}

func useJSON(stream *silk.Stream) error {
	// #region json
	type message struct{ From, Text string }

	// stream comes from OpenStream, as above.
	err := json.NewEncoder(stream).Encode(message{"ana", "hi!"})
	// #endregion json
	return err
}

func useHTTP(conn *silk.Conn) (*http.Response, error) {
	// #region http
	// conn comes from silk.Dial, as above.
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return conn.OpenStream(ctx)
		},
	}}
	resp, err := client.Get("http://peer/status")
	// #endregion http
	return resp, err
}
