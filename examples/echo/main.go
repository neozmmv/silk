// Command echo shows a server that handles many connections.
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
	"fmt"
	"io"
	"log"
	"net"
	"os"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const protocol = "silk-echo/1"

func main() {
	log.SetFlags(0)
	var err error
	switch args := os.Args[1:]; {
	case len(args) == 1 && args[0] == "listen":
		err = listen()
	case len(args) == 2 && args[0] == "listen":
		err = listen(silk.WithRelay(args[1]))
	case len(args) == 3 && args[0] == "dial":
		err = dial(args[1], args[2])
	default:
		log.Fatal("usage: echo listen [relay] | echo dial <key> <message>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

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
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go handle(conn)
	}
}

func handle(conn net.Conn) {
	defer conn.Close()
	n, err := io.Copy(conn, conn)
	if err != nil {
		log.Printf("%v: %v", conn.RemoteAddr(), err)
		return
	}
	fmt.Printf("echoed %d bytes to %v\n", n, conn.RemoteAddr())
}

func dial(peer, message string) error {
	conn, err := silk.Dial(peer, protocol)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := io.WriteString(conn, message); err != nil {
		return err
	}
	conn.CloseWrite() // no more data: the other side reads io.EOF

	reply, err := io.ReadAll(conn)
	if err != nil {
		return err
	}
	fmt.Printf("%s (direct: %v)\n", reply, conn.Direct())
	return nil
}
