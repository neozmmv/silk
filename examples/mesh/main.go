// Command mesh connects a group of peers to each other. What you type is sent
// to all of them.
//
//	mesh -key a.key id              print the key saved in a.key
//	mesh -key a.key <key>...        join the group with these members
//
// Everyone must list everyone else. Use -relay to choose your own relay.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const (
	protocol   = "silk-mesh/1"
	maxMessage = 64 << 10
)

func main() {
	log.SetFlags(0)
	path := flag.String("key", "mesh.key", "file with this peer's identity")
	relay := flag.String("relay", "", "https URL of your relay")
	flag.Parse()

	k, err := key.LoadOrGenerate(*path)
	if err != nil {
		log.Fatal(err)
	}
	if flag.NArg() == 0 || flag.Arg(0) == "id" {
		fmt.Println(k.Public())
		return
	}
	// Stopping with Ctrl+C closes the endpoint, which tells the others right
	// away. They need up to a minute to notice a peer that just disappears.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, k, *relay, flag.Args()); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

// #region run
func run(ctx context.Context, k key.Key, relay string, keys []string) error {
	opts := []silk.Option{silk.Default(), silk.WithKey(k)}
	if relay != "" {
		opts = append(opts, silk.WithRelay(relay))
	}
	// One endpoint both accepts and dials, with the same key.
	ep, err := silk.Bind(ctx, opts...)
	if err != nil {
		return err
	}
	defer ep.Close()
	ln, err := ep.Listen(protocol)
	if err != nil {
		return err
	}

	m := &mesh{conns: make(map[key.PublicKey]*silk.Conn)}
	members := make(map[key.PublicKey]bool)
	for _, s := range keys {
		pk, err := key.ParsePublicKey(s)
		if err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
		if pk == ep.Key() || members[pk] {
			continue
		}
		members[pk] = true
		// Of each pair, only the one with the smaller key dials. Otherwise
		// both would, and end up with two connections.
		if ep.Key().String() < pk.String() {
			go m.keepConnected(ctx, ep, pk)
		}
	}

	go func() {
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
			m.broadcast(ctx, lines.Text())
		}
	}()

	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			return err
		}
		if !members[conn.RemoteKey()] {
			conn.Close()
			continue
		}
		go m.handle(ctx, conn)
	}
}

// #endregion run

// #region mesh
type mesh struct {
	mu    sync.Mutex
	conns map[key.PublicKey]*silk.Conn
}

// keepConnected dials a member, and again whenever the connection is lost.
func (m *mesh) keepConnected(ctx context.Context, ep *silk.Endpoint, peer key.PublicKey) {
	for {
		dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		conn, err := ep.Dial(dialCtx, peer, protocol)
		cancel()
		if err == nil {
			m.handle(ctx, conn) // until it ends
		}
		time.Sleep(3 * time.Second)
	}
}

// handle prints what a member sends, until the connection ends.
func (m *mesh) handle(ctx context.Context, conn *silk.Conn) {
	peer := conn.RemoteKey()
	m.mu.Lock()
	m.conns[peer] = conn
	m.mu.Unlock()
	fmt.Println("+", peer)

	for {
		stream, err := conn.AcceptStream(ctx)
		if err != nil {
			break
		}
		go func() {
			defer stream.Close()
			text, err := io.ReadAll(io.LimitReader(stream, maxMessage))
			if err == nil {
				fmt.Printf("%.8s: %s\n", peer, text)
			}
		}()
	}

	m.mu.Lock()
	if m.conns[peer] == conn { // it may have reconnected already
		delete(m.conns, peer)
	}
	m.mu.Unlock()
	fmt.Println("-", peer)
}

// broadcast sends a message to every member, each on its own stream, so that
// a slow one doesn't delay the others.
func (m *mesh) broadcast(ctx context.Context, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, conn := range m.conns {
		go func() {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			stream, err := conn.OpenStream(ctx)
			if err != nil {
				return
			}
			defer stream.Close()
			io.Copy(stream, strings.NewReader(text))
		}()
	}
}

// #endregion mesh
