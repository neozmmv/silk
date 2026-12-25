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
	ctx := context.Background()

	ln, err := silk.Listen("file/1")
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	fmt.Println("my key:", ln.Key())

	conn, err := ln.Accept(ctx)
	if err != nil {
		log.Fatal(err)
	}
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		log.Fatal(err)
	}
	file, err := os.Create(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	size, err := io.Copy(file, stream)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("received", size, "bytes")
}
