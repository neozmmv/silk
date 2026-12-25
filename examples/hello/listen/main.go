package main

import (
	"fmt"
	"io"
	"log"

	"github.com/neozmmv/silk"
)

func main() {
	ln, err := silk.Listen("hello/1")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("my key:", ln.Key())

	conn, err := ln.Accept()
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	text, err := io.ReadAll(conn)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(text))
}
