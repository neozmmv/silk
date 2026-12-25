// Command chat lets two people talk in the terminal.
//
//	go run ./examples/chat                run this first, it prints a key
//	go run ./examples/chat <key>          on the other computer
//
// Use -relay to choose the relay of the first one. Ctrl+D leaves the chat.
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
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const protocol = "silk-chat/1"

func main() {
	log.SetFlags(0)
	relay := flag.String("relay", "", "https URL of your relay")
	flag.Parse()

	var err error
	if flag.NArg() == 0 {
		err = wait(*relay)
	} else {
		err = join(flag.Arg(0))
	}
	if err != nil {
		log.Fatal(err)
	}
}

// #region listen
func wait(relay string) error {
	opts := []silk.Option{silk.Default()}
	if relay != "" {
		opts = append(opts, silk.WithRelay(relay))
	}
	ln, err := silk.Listen(protocol, opts...)
	if err != nil {
		return err
	}
	defer ln.Close()
	fmt.Println("waiting, my key is", ln.Key())

	conn, err := ln.Accept(context.Background())
	if err != nil {
		return err
	}
	stream, err := conn.AcceptStream(context.Background())
	if err != nil {
		return err
	}
	return chat(conn, stream)
}

// #endregion listen

// #region dial
func join(peer string) error {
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
	stream, err := conn.OpenStream(ctx)
	if err != nil {
		return err
	}
	// The other side only sees the stream once something is written.
	if _, err := io.WriteString(stream, "(joined)\n"); err != nil {
		return err
	}
	return chat(conn, stream)
}

// #endregion dial

// #region chat
func chat(conn *silk.Conn, stream *silk.Stream) error {
	defer conn.Close()
	fmt.Println("connected to", conn.RemoteKey())

	go func() {
		io.Copy(stream, os.Stdin)
		stream.CloseWrite() // the other side reads io.EOF
	}()

	// Ends when the other person leaves. Whoever reads the end closes the
	// connection, so nothing that was sent before is lost.
	_, err := io.Copy(os.Stdout, stream)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// #endregion chat
