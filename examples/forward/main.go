// Command forward makes a TCP port of one computer available on another, for
// example to reach SSH at home from anywhere.
//
//	forward id                                 print this computer's key
//	forward share 127.0.0.1:22 <key>...        share a port with these keys
//	forward connect <key> 127.0.0.1:2222       use a port shared by <key>
//
// Each computer keeps its identity in forward.key. Use -relay to choose the
// relay of the one that shares.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const protocol = "silk-forward/1"

func main() {
	log.SetFlags(0)
	relay := flag.String("relay", "", "https URL of your relay")
	flag.Parse()

	k, err := key.LoadOrGenerate("forward.key")
	if err != nil {
		log.Fatal(err)
	}
	switch args := flag.Args(); {
	case len(args) == 1 && args[0] == "id":
		fmt.Println(k.Public())
	case len(args) >= 3 && args[0] == "share":
		var allowed []key.PublicKey
		if allowed, err = parseKeys(args[2:]); err != nil {
			break
		}
		// Stopping with Ctrl+C closes the endpoint, which tells the others.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err = share(ctx, k, *relay, args[1], allowed); ctx.Err() != nil {
			err = nil
		}
	case len(args) == 3 && args[0] == "connect":
		var peer []key.PublicKey
		if peer, err = parseKeys(args[1:2]); err == nil {
			err = connect(k, peer[0], args[2])
		}
	default:
		err = errors.New("usage: forward id | share <address> <key>... | connect <key> <address>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

// parseKeys reads the keys given in the command line.
func parseKeys(args []string) ([]key.PublicKey, error) {
	var keys []key.PublicKey
	for _, s := range args {
		pk, err := key.ParsePublicKey(s)
		if err != nil {
			return nil, fmt.Errorf("invalid key %q: %w", s, err)
		}
		keys = append(keys, pk)
	}
	return keys, nil
}

// #region share
func share(ctx context.Context, k key.Key, relay, target string, allowed []key.PublicKey) error {
	opts := []silk.Option{
		silk.Default(),
		silk.WithKey(k),
		// Without this, anyone who knows our key could connect.
		silk.WithAuthorize(silk.AllowKeys(allowed...)),
	}
	if relay != "" {
		opts = append(opts, silk.WithRelay(relay))
	}
	ep, err := silk.Bind(ctx, opts...)
	if err != nil {
		return err
	}
	defer ep.Close()
	ln, err := ep.ListenSession(protocol)
	if err != nil {
		return err
	}
	fmt.Println("sharing", target, "as", ln.Key())

	for {
		session, err := ln.Accept(ctx)
		if err != nil {
			return err
		}
		go serve(session, target)
	}
}

// serve connects each stream to the shared port.
func serve(session *silk.Session, target string) {
	for {
		stream, err := session.AcceptStream(context.Background())
		if err != nil {
			return // the session ended
		}
		go func() {
			defer stream.Close()
			if _, err := io.ReadFull(stream, make([]byte, 1)); err != nil {
				return // see connect for what this byte is
			}
			tcp, err := net.Dial("tcp", target)
			if err != nil {
				log.Println(err)
				return
			}
			pipe(stream, tcp.(*net.TCPConn))
		}()
	}
}

// #endregion share

// #region connect
func connect(k key.Key, peer key.PublicKey, address string) error {
	ep, err := silk.Bind(context.Background(), silk.Default(), silk.WithKey(k))
	if err != nil {
		return err
	}
	defer ep.Close()
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	fmt.Println("open on", ln.Addr())

	d := &dialer{endpoint: ep, peer: peer}
	for {
		tcp, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer tcp.Close()
			stream, err := d.openStream()
			if err == nil {
				// The other side only sees a stream once something is written,
				// but with some protocols the server is the one to speak first.
				stream.Write([]byte{0}) // if it fails, so does pipe
				err = pipe(stream, tcp.(*net.TCPConn))
			}
			// DialSession doesn't wait to be authorized, so a refusal usually
			// comes from pipe.
			if errors.Is(err, silk.ErrUnauthorized) {
				log.Printf("%v doesn't allow this computer. Add its key there:\n%v", peer, k.Public())
			} else if stream == nil {
				log.Println(err)
			}
		}()
	}
}

// dialer keeps one session open for all streams, so that the peer is only
// looked for once. It dials again if the session was lost.
type dialer struct {
	endpoint *silk.Endpoint
	peer     key.PublicKey

	mu      sync.Mutex
	session *silk.Session
}

func (d *dialer) openStream() (*silk.Stream, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == nil || d.session.Context().Err() != nil {
		session, err := d.endpoint.DialSession(ctx, d.peer.String(), protocol)
		if err != nil {
			return nil, err
		}
		d.session = session
	}
	return d.session.OpenStream(ctx)
}

// #endregion connect

// #region pipe
// pipe copies in both directions until both are finished. It returns the error
// that ended the copy from stream, if any.
func pipe(stream *silk.Stream, tcp *net.TCPConn) error {
	defer stream.Close()
	defer tcp.Close()
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(tcp, stream)
		if err != nil {
			tcp.Close() // also ends the other copy
		} else {
			tcp.CloseWrite()
		}
		done <- err
	}()
	io.Copy(stream, tcp)
	stream.CloseWrite()
	return <-done
}

// #endregion pipe
