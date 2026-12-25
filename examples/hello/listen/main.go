package main

import (
	"context"
	"fmt"
	"io"
	"log"

	"github.com/neozmmv/silk"
)

func main() {
	// #region main
	ctx := context.Background()

	ln := must(silk.Listen("hello/1"))
	defer ln.Close()
	fmt.Println("my key:", ln.Key())

	conn := must(ln.Accept(ctx))
	stream := must(conn.AcceptStream(ctx))
	text := must(io.ReadAll(stream))
	fmt.Println(string(text))
	// #endregion main
}

// must stops the program if something went wrong.
func must[T any](value T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return value
}
