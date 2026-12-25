package snippets

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
	"github.com/neozmmv/silk/lookup"
)

// table is a lookup shared by the endpoints of one test. It is local, so that
// peers connect directly and no network is needed.
type table map[key.PublicKey]chan lookup.Info

func (t table) Local()       {}
func (t table) Close() error { return nil }
func (t table) Publish(_ context.Context, k key.Key, info lookup.Info) error {
	for i, a := range info.Addrs { // "::" stands for all of our addresses
		info.Addrs[i] = netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), a.Port())
	}
	t[k.Public()] <- info
	return nil
}
func (t table) Resolve(ctx context.Context, pk key.PublicKey) (lookup.Info, error) {
	select {
	case info := <-t[pk]:
		t[pk] <- info
		return info, nil
	case <-ctx.Done():
		return lookup.Info{}, ctx.Err()
	}
}

// Streams must work the way the docs claim: with greet, JSON and HTTP.
func TestStreamsAreConns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	k, err := key.Generate()
	if err != nil {
		t.Fatal(err)
	}
	peers := table{k.Public(): make(chan lookup.Info, 1)}
	server, err := silk.Bind(ctx, silk.Minimal(), silk.WithLookup(peers), silk.WithKey(k))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := silk.Bind(ctx, silk.Minimal(), silk.WithLookup(peers))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	pair := func(protocol string) (*silk.Conn, *silk.Conn) {
		t.Helper()
		ln, err := server.Listen(protocol)
		if err != nil {
			t.Fatal(err)
		}
		out, err := client.Dial(ctx, k.Public(), protocol)
		if err != nil {
			t.Fatal(err)
		}
		in, err := ln.Accept(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return out, in
	}

	out, in := pair("greet/1")
	go func() {
		if s, err := in.AcceptStream(ctx); err == nil {
			greet(s)
		}
	}()
	s, err := out.OpenStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(s, "gopher")
	if reply, err := bufio.NewReader(s).ReadString('\n'); err != nil || reply != "hello, gopher\n" {
		t.Errorf("greet: %q, %v", reply, err)
	}

	out, in = pair("json/1")
	if s, err = out.OpenStream(ctx); err != nil {
		t.Fatal(err)
	}
	if err := useJSON(s); err != nil {
		t.Fatal(err)
	}
	if s, err = in.AcceptStream(ctx); err != nil {
		t.Fatal(err)
	}
	var m struct{ From, Text string }
	if err := json.NewDecoder(s).Decode(&m); err != nil || m.From != "ana" {
		t.Errorf("json: %v, %v", m, err)
	}

	out, in = pair("http/1")
	go func() {
		s, err := in.AcceptStream(ctx)
		if err != nil {
			return
		}
		if req, err := http.ReadRequest(bufio.NewReader(s)); err == nil {
			fmt.Fprintf(s, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(req.URL.Path), req.URL.Path)
		}
	}()
	resp, err := useHTTP(out)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, _ := io.ReadAll(resp.Body); string(body) != "/status" {
		t.Errorf("http: got %q", body)
	}
}
