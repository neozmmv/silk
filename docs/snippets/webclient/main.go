package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"os"

	"github.com/neozmmv/silk"
)

func main() {
	ep, err := silk.Bind(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	defer ep.Close()

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return ep.DialContext(ctx, os.Args[1], "web/1")
		},
	}}
	resp, err := client.Get("http://peer/")
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(os.Stdout, resp.Body)
}
