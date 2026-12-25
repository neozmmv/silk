package main

import (
	"fmt"
	"log"
	"os"

	"github.com/neozmmv/silk"
)

func main() {
	conn, err := silk.Dial(os.Args[1], "hello/1")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	fmt.Fprint(conn, "hello from silk!")
}
