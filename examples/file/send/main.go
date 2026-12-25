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
	// #region main
	ctx := context.Background()
	peer := must(key.ParsePublicKey(os.Args[1]))

	conn := must(silk.Dial(ctx, peer, "file/1"))
	stream := must(conn.OpenStream(ctx))
	file := must(os.Open(os.Args[2]))
	must(io.Copy(stream, file))

	stream.CloseWrite()     // that was everything
	<-conn.Context().Done() // wait until it was read
	// #endregion main
}

// must stops the program if something went wrong.
func must[T any](value T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return value
}
