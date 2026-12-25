package main

import (
	"context"
	"fmt"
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
	conn, err := silk.Dial(ctx, peer, "hello/1")
	if err != nil {
		log.Fatal(err)
	}
	stream, err := conn.OpenStream(ctx)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Fprint(stream, "hello from silk!")
	stream.CloseWrite()     // that was everything
	<-conn.Context().Done() // wait until it was read
}
