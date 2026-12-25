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
		// Stopping with Ctrl+C closes the endpoint, which tells the others.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err = share(ctx, k, *relay, args[1], args[2:]); ctx.Err() != nil {
			err = nil
		}
	case len(args) == 3 && args[0] == "connect":
		err = connect(k, args[1], args[2])
	default:
		err = errors.New("usage: forward id | share <address> <key>... | connect <key> <address>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

// #region share
func share(ctx context.Context, k key.Key, relay, target string, keys []string) error {
	allowed := make(map[key.PublicKey]bool)
	for _, s := range keys {
		pk, err := key.ParsePublicKey(s)
		if err != nil {
			return fmt.Errorf("%q: %w", s, err)
		}
		allowed[pk] = true
	}

	opts := []silk.Option{silk.Default(), silk.WithKey(k)}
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
		// Anyone who knows our key can connect, so check who it is.
		if !allowed[session.RemoteKey()] {
			log.Println("refused", session.RemoteKey())
			session.Close()
			continue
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
func connect(k key.Key, peer, address string) error {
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
			if err != nil {
				log.Println(err)
				return
			}
			// The other side only sees a stream once something is written,
			// but with some protocols the server is the one to speak first.
			if _, err := stream.Write([]byte{0}); err != nil {
				return
			}
			pipe(stream, tcp.(*net.TCPConn))
		}()
	}
}

// dialer keeps one session open for all streams, so that the peer is only
// looked for once. It dials again if the session was lost.
type dialer struct {
	endpoint *silk.Endpoint
	peer     string

	mu      sync.Mutex
	session *silk.Session
}

func (d *dialer) openStream() (*silk.Stream, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == nil || d.session.Context().Err() != nil {
		session, err := d.endpoint.DialSession(ctx, d.peer, protocol)
		if err != nil {
			return nil, err
		}
		d.session = session
	}
	return d.session.OpenStream(ctx)
}

// #endregion connect

// #region pipe
// pipe copies in both directions until both are finished.
func pipe(stream *silk.Stream, tcp *net.TCPConn) {
	defer stream.Close()
	defer tcp.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		io.Copy(tcp, stream)
		tcp.CloseWrite()
	}()
	io.Copy(stream, tcp)
	stream.CloseWrite()
	<-done
}

// #endregion pipe
