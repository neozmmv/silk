package main

import (
	"context"
	"fmt"
	"io"
	"log"

	"github.com/neozmmv/silk"
)

func main() {
	ctx := context.Background()

	ln, err := silk.Listen("hello/1")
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
	text, err := io.ReadAll(stream)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(text))
}
