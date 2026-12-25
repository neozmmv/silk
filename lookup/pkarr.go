package lookup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/neozmmv/silk/key"
)

// DefaultPkarrRelays are public servers run by the pkarr project.
var DefaultPkarrRelays = []string{
	"https://pkarr.pubky.app",
	"https://relay.pkarr.org",
}

const pkarrTimeout = 15 * time.Second

type pkarrLookup struct {
	relays []string
	client *http.Client
	last   atomic.Int64 // timestamp of the last record published
}

// Pkarr finds peers through pkarr relays: web servers that read and write the
// same records as DHT. They work on networks that block UDP, and are usually
// faster. With no arguments it uses DefaultPkarrRelays.
//
// Pkarr relays store records. They are unrelated to silk relays, which
// forward traffic.
func Pkarr(relays ...string) Lookup {
	if len(relays) == 0 {
		relays = DefaultPkarrRelays
	}
	return &pkarrLookup{relays: relays, client: &http.Client{Timeout: pkarrTimeout}}
}

// Publish succeeds if at least one relay stored the record.
func (p *pkarrLookup) Publish(ctx context.Context, k key.Key, info Info) error {
	r, err := newRecord(k, info, p.last.Load())
	if err != nil {
		return err
	}
	p.last.Store(r.timestamp)
	body, name := r.marshal(), pkarrName(k.Public())

	results := make(chan error, len(p.relays))
	for _, relay := range p.relays {
		go func() { results <- p.put(ctx, relay, name, body) }()
	}
	var errs []error
	for range p.relays {
		if err := <-results; err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == len(p.relays) {
		return errors.Join(errs...)
	}
	return nil
}

func (p *pkarrLookup) put(ctx context.Context, relay, name string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, recordURL(relay, name), bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("lookup: publish to %s: %s", relay, resp.Status)
	}
	return nil
}

// Resolve asks every relay at once and returns the first valid answer.
func (p *pkarrLookup) Resolve(ctx context.Context, peer key.PublicKey) (Info, error) {
	ctx, cancel := context.WithCancel(ctx) // stops the slower requests
	defer cancel()

	type result struct {
		info Info
		err  error
	}
	results := make(chan result, len(p.relays))
	for _, relay := range p.relays {
		go func() {
			info, err := p.get(ctx, relay, peer)
			results <- result{info, err}
		}()
	}
	var errs []error
	for range p.relays {
		r := <-results
		if r.err == nil {
			return r.info, nil
		}
		errs = append(errs, r.err)
	}
	return Info{}, errors.Join(errs...)
}

func (p *pkarrLookup) get(ctx context.Context, relay string, peer key.PublicKey) (Info, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, recordURL(relay, pkarrName(peer)), nil)
	if err != nil {
		return Info{}, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return Info{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Info{}, ErrNotFound
	default:
		return Info{}, fmt.Errorf("lookup: resolve from %s: %s", relay, resp.Status)
	}
	const maxSize = signatureSize + timestampSize + 1000
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize))
	if err != nil {
		return Info{}, err
	}
	r, err := unmarshalRecord(body)
	if err != nil {
		return Info{}, err
	}
	return r.open(peer)
}

func (p *pkarrLookup) Close() error {
	p.client.CloseIdleConnections()
	return nil
}

func recordURL(relay, name string) string {
	return strings.TrimSuffix(relay, "/") + "/" + name
}
