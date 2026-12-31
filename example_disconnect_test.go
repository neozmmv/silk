package silk_test

import (
	"context"
	"errors"
	"log"
	"sync"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

// friends is a list of peers that can change while the program runs. It is safe
// for several goroutines, as WithAuthorize needs.
type friends struct {
	mu      sync.RWMutex
	allowed map[key.PublicKey]bool
}

func (f *friends) set(peer key.PublicKey, allowed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allowed[peer] = allowed
}

// authorize is for WithAuthorize.
func (f *friends) authorize(peer key.PublicKey, _ string) error {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.allowed[peer] {
		return errors.New("not a friend")
	}
	return nil
}

func ExampleEndpoint_Disconnect() {
	laptop, err := key.ParsePublicKey("ai32te7rx2f4ls3ppnyplvjvsh2lbife4527bzqbbzrvbk6i53pa")
	if err != nil {
		log.Fatal(err)
	}
	list := &friends{allowed: map[key.PublicKey]bool{laptop: true}}
	ep, err := silk.Bind(context.Background(), silk.WithAuthorize(list.authorize))
	if err != nil {
		log.Fatal(err)
	}
	defer ep.Close()

	// Later, to revoke access: first the list, so that the laptop can't come
	// back, and then what is already open.
	list.set(laptop, false)
	ep.Disconnect(laptop)
}
