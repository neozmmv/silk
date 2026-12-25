// Command silksend sends a file straight to another computer.
//
//	silksend send photo.jpg            prints a key, and waits
//	silksend get <key> photo.jpg       on the other computer
//
// Use -relay to choose the relay of the one that sends.
package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"

	"github.com/neozmmv/silk"
)

const protocol = "silksend/1"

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
		err = errors.New("usage: silksend send <file> | silksend get <key> <file>")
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
	fmt.Println("ready: silksend get", ln.Key(), filepath.Base(path))

	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			if err := sendTo(conn, path); err != nil {
				log.Println("not sent:", err)
				return
			}
			fmt.Println("sent to", conn.RemoteAddr())
		}()
	}
}

func sendTo(conn net.Conn, path string) error {
	file, err := os.Open(path)
	if err != nil {
		conn.Close()
		return err
	}
	defer file.Close()

	// The size goes first, so that the receiver can tell if it got everything.
	info, err := file.Stat()
	if err == nil {
		err = binary.Write(conn, binary.BigEndian, info.Size())
	}
	if err == nil {
		_, err = io.Copy(conn, file)
	}
	// Close waits until everything was received, and says if it wasn't.
	return errors.Join(err, conn.Close())
}

// #endregion send

// #region get
func get(sender, path string) error {
	conn, err := silk.Dial(sender, protocol)
	if err != nil {
		return err
	}
	defer conn.Close()
	var size int64
	if err := binary.Read(conn, binary.BigEndian, &size); err != nil {
		return err
	}

	// O_EXCL: never replace a file that is already there.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, conn, size)
	if err = errors.Join(err, file.Close()); err != nil {
		os.Remove(path) // it is incomplete
		return err
	}
	fmt.Printf("received %d bytes (direct: %v)\n", size, conn.Direct())
	return nil
}

// #endregion get
