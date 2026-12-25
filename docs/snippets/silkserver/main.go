package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net"

	"github.com/neozmmv/silk"
)

func main() {
	ctx := context.Background()

	ln, err := silk.Listen("greet/1")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("my key:", ln.Key())

	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			stream, err := conn.AcceptStream(ctx)
			if err != nil {
				return
			}
			greet(stream)
		}()
	}
}

func greet(c net.Conn) {
	defer c.Close()
	name, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return
	}
	fmt.Fprintf(c, "hello, %s", name)
}
