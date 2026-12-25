package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/neozmmv/silk"
)

func main() {
	// #region main
	ctx := context.Background()

	ln := must(silk.Listen("file/1"))
	defer ln.Close()
	fmt.Println("my key:", ln.Key())

	conn := must(ln.Accept(ctx))
	stream := must(conn.AcceptStream(ctx))
	file := must(os.Create(os.Args[1]))
	size := must(io.Copy(file, stream))
	fmt.Println("received", size, "bytes")
	// #endregion main
}

// must stops the program if something went wrong.
func must[T any](value T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return value
}
