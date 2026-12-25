package main

import (
	"io"
	"log"
	"os"

	"github.com/neozmmv/silk"
)

func main() {
	conn, err := silk.Dial(os.Args[1], "file/1")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	file, err := os.Open(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	_, err = io.Copy(conn, file)
	if err != nil {
		log.Fatal(err)
	}
}
