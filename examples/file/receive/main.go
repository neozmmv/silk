package main

import (
	"fmt"
	"io"
	"log"
	"os"

	"github.com/neozmmv/silk"
)

func main() {
	ln, err := silk.Listen("file/1")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("my key:", ln.Key())

	conn, err := ln.Accept()
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	file, err := os.Create(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	size, err := io.Copy(file, conn)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("received", size, "bytes")
}
