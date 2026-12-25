// Command echo shows a complete silk connection.
//
//	go run ./examples/echo listen
//	go run ./examples/echo listen https://relay.example.com
//	go run ./examples/echo dial <key> "hello"
//
// Without a relay, the listener uses silk's public ones, which are only meant
// for development. It can be reached from anywhere some seconds after it
// starts, or immediately from the local network.
// The listener keeps its identity in echo.key, so its key stays the same.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const protocol = "silk-echo/1"

func main() {
	log.SetFlags(0)
	var err error
	switch args := os.Args[1:]; {
	case len(args) == 1 && args[0] == "listen":
		err = listen(silk.Default())
	case len(args) == 2 && args[0] == "listen":
		err = listen(silk.Default(), silk.WithRelay(args[1]))
	case len(args) == 3 && args[0] == "dial":
		err = dial(args[1], args[2])
	default:
		log.Fatal("usage: echo listen [relay] | echo dial <key> <message>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

// #region listen
func listen(opts ...silk.Option) error {
	k, err := key.LoadOrGenerate("echo.key")
	if err != nil {
		return err
	}
	ln, err := silk.Listen(protocol, append(opts, silk.WithKey(k))...)
	if err != nil {
		return err
	}
	defer ln.Close()
	fmt.Println("listening, my key is", ln.Key())

	for {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			return err
		}
		go func() {
			if err := handle(conn); err != nil {
				log.Printf("%v: %v", conn.RemoteKey(), err)
			}
		}()
	}
}

// #endregion listen

// #region handle
func handle(conn *silk.Conn) error {
	stream, err := conn.AcceptStream(context.Background())
	if err != nil {
		return err
	}
	n, err := io.Copy(stream, stream)
	if err != nil {
		return err
	}
	fmt.Printf("echoed %d bytes to %v\n", n, conn.RemoteKey())
	stream.Close()

	// The dialer reads last, so it closes the connection, not us.
	<-conn.Context().Done()
	return nil
}

// #endregion handle

// #region dial
func dial(peer, message string) error {
	pk, err := key.ParsePublicKey(peer)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := silk.Dial(ctx, pk, protocol)
	if err != nil {
		return err
	}
	defer conn.Close()

	stream, err := conn.OpenStream(ctx)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(stream, message); err != nil {
		return err
	}
	stream.CloseWrite() // no more data: the other side reads io.EOF

	reply, err := io.ReadAll(stream)
	if err != nil {
		return err
	}
	fmt.Printf("%s (direct: %v)\n", reply, conn.Direct())
	return nil
}

// #endregion dial
