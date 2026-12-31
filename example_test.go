package silk_test

import (
	"fmt"
	"log"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

func ExampleAllowKeys() {
	// The text that the other peer's Key method prints.
	laptop, err := key.ParsePublicKey("ai32te7rx2f4ls3ppnyplvjvsh2lbife4527bzqbbzrvbk6i53pa")
	if err != nil {
		log.Fatal(err)
	}
	ln, err := silk.Listen("myapp/1", silk.WithAuthorize(silk.AllowKeys(laptop)))
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	conn, err := ln.AcceptConn() // only from the laptop
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
}

// A function can decide by protocol, or look for the peer in a list that
// changes while the program runs.
func ExampleWithAuthorize() {
	admins := map[key.PublicKey]bool{}
	authorize := func(peer key.PublicKey, protocol string) error {
		if protocol == "admin/1" && !admins[peer] {
			return fmt.Errorf("%v is not an admin", peer)
		}
		return nil
	}
	ln, err := silk.Listen("admin/1", silk.WithAuthorize(authorize))
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
}
