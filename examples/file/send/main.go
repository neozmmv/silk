package main

import (
	"context"
	"io"
	"log"
	"os"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

func main() {
	ctx := context.Background()

	// The key that the other program printed.
	peer, err := key.ParsePublicKey(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	conn, err := silk.Dial(ctx, peer, "file/1")
	if err != nil {
		log.Fatal(err)
	}
	stream, err := conn.OpenStream(ctx)
	if err != nil {
		log.Fatal(err)
	}
	file, err := os.Open(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}

	if _, err := io.Copy(stream, file); err != nil {
		log.Fatal(err)
	}
	stream.CloseWrite()     // that was everything
	<-conn.Context().Done() // wait until it was read
}
