// Command sendfile sends a file straight to another computer.
//
//	sendfile send photo.jpg            prints a key, and waits
//	sendfile get <key> photo.jpg       on the other computer
//
// Use -relay to choose the relay of the one that sends.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

const protocol = "silk-sendfile/1"

func main() {
	log.SetFlags(0)
	relay := flag.String("relay", "", "https URL of your relay")
	flag.Parse()

	var opts []silk.Option
	if *relay != "" {
		opts = append(opts, silk.WithRelay(*relay))
	}
	var err error
	switch args := flag.Args(); {
	case len(args) == 2 && args[0] == "send":
		err = send(args[1], opts...)
	case len(args) == 3 && args[0] == "get":
		err = get(args[1], args[2])
	default:
		err = errors.New("usage: sendfile send <file> | sendfile get <key> <file>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

// #region send
func send(path string, opts ...silk.Option) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	ln, err := silk.Listen(protocol, opts...)
	if err != nil {
		return err
	}
	defer ln.Close()
	fmt.Println("ready: sendfile get", ln.Key(), filepath.Base(path))

	for {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			if err := sendTo(conn, path); err != nil {
				log.Println("not sent:", err)
			}
		}()
	}
}

func sendTo(conn *silk.Conn, path string) error {
	stream, err := conn.AcceptStream(context.Background())
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := io.Copy(stream, file); err != nil {
		return err
	}
	stream.CloseWrite() // the file is complete

	<-conn.Context().Done() // the receiver closes once it has everything
	return nil
}

// #endregion send

// #region get
func get(sender, path string) error {
	pk, err := key.ParsePublicKey(sender)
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
	// The sender only sees the stream once something is written.
	if _, err := stream.Write([]byte{1}); err != nil {
		return err
	}

	// O_EXCL: never replace a file that is already there.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	size, err := io.Copy(file, stream)
	if err = errors.Join(err, file.Close()); err != nil {
		os.Remove(path) // it is incomplete
		return err
	}
	fmt.Printf("received %d bytes (direct: %v)\n", size, conn.Direct())
	return nil
}

// #endregion get
