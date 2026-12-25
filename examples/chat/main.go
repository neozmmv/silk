// Command chat lets two people talk in the terminal.
//
//	go run ./examples/chat                run this first, it prints a key
//	go run ./examples/chat <key>          on the other computer
//
// Use -relay to choose the relay of the first one. Ctrl+D leaves the chat.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/neozmmv/silk"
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

	conn, err := ln.Accept()
	if err != nil {
		return err
	}
	return chat(conn.(*silk.Conn))
}

// #endregion listen

// #region dial
func join(peer string) error {
	conn, err := silk.Dial(peer, protocol)
	if err != nil {
		return err
	}
	return chat(conn)
}

// #endregion dial

// #region chat
func chat(conn *silk.Conn) error {
	defer conn.Close()
	fmt.Println("connected to", conn.RemoteAddr())

	go func() {
		io.Copy(conn, os.Stdin)
		conn.CloseWrite() // the other side reads io.EOF
	}()

	// Ends when the other person leaves.
	_, err := io.Copy(os.Stdout, conn)
	return err
}

// #endregion chat
