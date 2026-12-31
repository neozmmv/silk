// Command mesh connects a group of peers to each other. What you type is sent
// to all of them.
//
//	mesh -key a.key id              print the key saved in a.key
//	mesh -key a.key <key>...        join the group with these members
//
// Everyone must list everyone else. Of each pair, only the one with the smaller
// key dials, and only that one is told if the other doesn't list it. The other
// one just waits. Use -relay to choose your own relay.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const protocol = "silk-mesh/1"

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
	members, err := parseKeys(flag.Args())
	if err != nil {
		log.Fatal(err)
	}
	// Stopping with Ctrl+C closes the endpoint, which tells the others right
	// away. They need up to a minute to notice a peer that just disappears.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, k, *relay, members); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

// parseKeys reads the keys given in the command line, without repeated ones.
func parseKeys(args []string) ([]key.PublicKey, error) {
	var keys []key.PublicKey
	for _, s := range args {
		pk, err := key.ParsePublicKey(s)
		if err != nil {
			return nil, fmt.Errorf("invalid key %q: %w", s, err)
		}
		if !slices.Contains(keys, pk) {
			keys = append(keys, pk)
		}
	}
	return keys, nil
}

// #region run
func run(ctx context.Context, k key.Key, relay string, members []key.PublicKey) error {
	opts := []silk.Option{
		silk.Default(),
		silk.WithKey(k),
		silk.WithAuthorize(silk.AllowKeys(members...)), // nobody else can connect
	}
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
	for _, pk := range members {
		// Of each pair, only the one with the smaller key dials. Otherwise
		// both would, and end up with two connections. This skips our own key too.
		if ep.Key().String() < pk.String() {
			go m.keepConnected(ctx, ep, pk)
		}
	}

	go func() {
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
			m.broadcast(lines.Text())
		}
	}()

	context.AfterFunc(ctx, func() { ln.Close() }) // ends AcceptConn
	for {
		conn, err := ln.AcceptConn()
		if err != nil {
			return err
		}
		go m.handle(conn)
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
	for ctx.Err() == nil {
		wait := 3 * time.Second
		conn, err := ep.Dial(peer.String(), protocol)
		if err == nil {
			m.handle(conn) // until it ends
		} else if errors.Is(err, silk.ErrUnauthorized) {
			log.Printf("%v doesn't list this peer. Add its key there:\n%v", peer, ep.Key())
			wait = time.Minute // someone has to change that first
		}
		time.Sleep(wait)
	}
}

// handle prints what a member sends, until the connection ends.
func (m *mesh) handle(conn *silk.Conn) {
	defer conn.Close()
	peer := conn.RemoteKey()
	m.mu.Lock()
	m.conns[peer] = conn
	m.mu.Unlock()
	fmt.Println("+", peer)

	lines := bufio.NewScanner(conn)
	for lines.Scan() {
		fmt.Printf("%.8s: %s\n", peer, lines.Text())
	}

	m.mu.Lock()
	if m.conns[peer] == conn { // it may have reconnected already
		delete(m.conns, peer)
	}
	m.mu.Unlock()
	fmt.Println("-", peer)
}

// broadcast sends a line to every member. Each gets its own goroutine, so
// that a slow one doesn't delay the others.
func (m *mesh) broadcast(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, conn := range m.conns {
		go func() {
			conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprintln(conn, text)
		}()
	}
}

// #endregion mesh
