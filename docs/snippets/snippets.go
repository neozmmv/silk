// Package snippets holds the short examples shown in the docs, so that they
// are compiled and can't go out of date unnoticed.
package snippets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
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

func ownRelays(k key.Key) (*silk.Listener, error) {
	// #region relays
	ln, err := silk.Listen("myapp/1",
		silk.WithKey(k),
		silk.WithRelay("https://relay1.example.com", "https://relay2.example.com"))
	// #endregion relays
	return ln, err
}

func endpoint(ctx context.Context, k key.Key, peer key.PublicKey) error {
	// #region endpoint
	ep, err := silk.Bind(ctx, silk.WithKey(k))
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
	conn, err := ep.Dial(ctx, peer, "chat/1")
	// #endregion endpoint
	_, _, _ = chat, files, conn
	return err
}

func presets(ctx context.Context, k key.Key) {
	// #region lan
	silk.Bind(ctx, silk.LAN(), silk.WithKey(k))
	// #endregion lan
	// #region dhtonly
	silk.Bind(ctx, silk.DHTOnly(), silk.WithKey(k),
		silk.WithRelay("https://relay.example.com")) // needed to listen
	// #endregion dhtonly
	// #region relayonly
	silk.Bind(ctx, silk.RelayOnly("https://relay.example.com"), silk.WithKey(k))
	// #endregion relayonly
	// #region minimal
	silk.Bind(ctx, silk.Minimal(), silk.WithKey(k),
		silk.WithLookup(silk.MDNS(), silk.Pkarr("https://pkarr.example.com")),
		silk.WithRelay("https://relay.example.com"),
		silk.WithHolePunching(true))
	// #endregion minimal
	// #region logger
	silk.Bind(ctx, silk.WithLogger(slog.New(slog.DiscardHandler)))
	// #endregion logger
}

func allow(ctx context.Context, ln *silk.Listener, allowed map[key.PublicKey]bool, handle func(*silk.Conn)) error {
	// #region allow
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			return err
		}
		if !allowed[conn.RemoteKey()] {
			conn.Close()
			continue
		}
		go handle(conn)
	}
	// #endregion allow
}

func dialErrors(peer key.PublicKey) error {
	// #region errors
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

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

func closed(ctx context.Context, conn *silk.Conn) error {
	// #region closed
	stream, err := conn.AcceptStream(ctx)
	if errors.Is(err, net.ErrClosed) {
		return nil // the connection was closed, by either side
	}
	// #endregion closed
	_ = stream
	return err
}

func verify(ctx context.Context) error {
	// #region verify
	err := relay.Verify(ctx, "https://relay.example.com")
	// #endregion verify
	return err
}
