package main

import (
	"fmt"
	"log"
	"net/http"

	"github.com/neozmmv/silk"
)

func main() {
	ln, err := silk.Listen("web/1")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("my key:", ln.Key())

	// Any http.Handler works. This one shares the current folder.
	log.Fatal(http.Serve(ln, http.FileServer(http.Dir("."))))
}
