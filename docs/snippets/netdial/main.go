package main

import (
	"fmt"
	"log"
	"net"
)

func main() {
	conn, err := net.Dial("tcp", "203.0.113.7:9000")
	if err != nil {
		log.Fatal(err)
	}

	fmt.Fprint(conn, "hello from net!")
	conn.Close()
}
