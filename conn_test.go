package silk

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/nettest"
)

// connPair returns both ends of a new connection.
func connPair(t *testing.T, r *testRelay) (dialed, accepted *Conn) {
	t.Helper()
	ln, err := bind(t, r).Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	dialed, err = bind(t, r).DialContext(testContext(t), ln.Key().String(), testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err = ln.AcceptConn()
	if err != nil {
		t.Fatal(err)
	}
	return dialed, accepted
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func TestDialListen(t *testing.T) {
	r := startRelay(t)
	serverKey, clientKey := newKey(t), newKey(t)
	ln, err := Listen(testProtocol, r.options(WithKey(serverKey))...)
	if err != nil {
		t.Fatal(err)
	}
	if ln.Addr().String() != serverKey.Public().String() {
		t.Errorf("listener address: got %v", ln.Addr())
	}
	conn, err := Dial(ln.Key().String(), testProtocol, r.options(WithKey(clientKey))...)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if conn.RemoteKey() != serverKey.Public() || accepted.RemoteAddr().String() != clientKey.Public().String() {
		t.Fatal("a peer has the wrong remote key")
	}

	// As with TCP, closing the listener doesn't end its connections.
	ln.Close()
	if _, err := ln.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept: got %v, want net.ErrClosed", err)
	}
	go func() {
		fmt.Fprint(conn, "still here")
		conn.CloseWrite()
	}()
	if got, err := io.ReadAll(accepted); err != nil || string(got) != "still here" {
		t.Fatalf("got %q, %v", got, err)
	}

	// Once nothing uses them, the private endpoints must be gone.
	for _, c := range []*Conn{conn, accepted.(*Conn)} {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if _, err := c.owner.endpoint.Listen("x"); !errors.Is(err, net.ErrClosed) {
			t.Errorf("a private endpoint is still open: %v", err)
		}
	}
}

// The checks that Go has for every net.Conn.
func TestConnConformance(t *testing.T) {
	t.Parallel()
	r := startRelay(t)
	ln, err := bind(t, r).Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	client := bind(t, r)
	nettest.TestConn(t, func() (c1, c2 net.Conn, stop func(), err error) {
		if c1, err = client.Dial(ln.Key().String(), testProtocol); err != nil {
			return
		}
		if c2, err = ln.Accept(); err != nil {
			return
		}
		return c1, c2, func() {
			go c1.Close() // each waits for the other
			c2.Close()
		}, nil
	})
}

// The whole point of Close waiting: nothing gets lost, although the endpoint
// disappears immediately afterwards, as when a program exits.
func TestCloseDeliversEverything(t *testing.T) {
	r := startRelay(t)
	data := randomBytes(5 << 20)
	ln, err := Listen(testProtocol, r.options()...)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	sent := make(chan error, 1)
	go func() {
		conn, err := Dial(ln.Key().String(), testProtocol, r.options()...)
		if err == nil {
			_, err = conn.Write(data)
			err = errors.Join(err, conn.Close())
		}
		sent <- err
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // busy with something else
	got, err := io.ReadAll(conn)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("got %d of %d bytes, %v", len(got), len(data), err)
	}
	if err := <-sent; err != nil {
		t.Errorf("sender: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Errorf("receiver: %v", err)
	}
}

// A program that reads what it needs, but never sees the end, must not keep
// the other side waiting.
func TestCloseNeedsNoEOF(t *testing.T) {
	a, b := connPair(t, startRelay(t))
	go func() {
		fmt.Fprintln(a, "one line")
	}()
	if _, err := bufio.NewReader(b).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Close took %v", d)
	}
	if n, err := b.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("after the other side closed: got %d, %v, want EOF", n, err)
	}
}

// Losing data must be an error, on both sides.
func TestCloseReportsUndeliveredData(t *testing.T) {
	t.Parallel()
	a, b := connPair(t, startRelay(t))
	if _, err := a.Write(randomBytes(1000)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := a.Close(); !errors.Is(err, errUnread) {
		t.Errorf("got %v, want errUnread", err)
	}
	if d := time.Since(start); d < closePatience || d > closePatience+3*time.Second {
		t.Errorf("Close took %v", d)
	}
	// The data may still be read if that happens before the end arrives.
	if got, err := io.ReadAll(b); err == nil && len(got) != 1000 {
		t.Errorf("the reader took %d of 1000 bytes for complete", len(got))
	}
}

// If the other side closes without reading, it doesn't want the data.
func TestCloseWhenPeerClosed(t *testing.T) {
	a, b := connPair(t, startRelay(t))
	if _, err := a.Write(randomBytes(1000)); err != nil {
		t.Fatal(err)
	}
	b.Close()
	start := time.Now()
	if err := a.Close(); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Close took %v", d)
	}
	if err := a.Close(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("second Close: got %v", err)
	}
}

func TestCloseInterruptsReadAndWrite(t *testing.T) {
	a, b := connPair(t, startRelay(t))
	results := make(chan error, 2)
	go func() {
		_, err := a.Read(make([]byte, 1))
		results <- err
	}()
	go func() {
		_, err := a.Write(make([]byte, 50<<20)) // more than fits on the way
		results <- err
	}()
	time.Sleep(200 * time.Millisecond)
	go a.Close()
	for range 2 {
		select {
		case err := <-results:
			if !errors.Is(err, net.ErrClosed) {
				t.Errorf("got %v, want net.ErrClosed", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("still blocked")
		}
	}
	b.Close()
}

// What the comments of the deadline methods promise, beyond what
// TestConnConformance checks.
func TestDeadlines(t *testing.T) {
	r := startRelay(t)
	conn, connPeer := connPair(t, r)
	outer, outerPeer := connPair(t, r)
	for _, test := range []struct {
		name    string
		c, peer net.Conn
	}{
		{"Conn", conn, connPeer},
		{"Stream", outer.data, outerPeer.data},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, buf := test.c, make([]byte, 2)
			expired := func(what string, err error) {
				t.Helper()
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("%s: got %v, want os.ErrDeadlineExceeded", what, err)
				}
			}

			// A Read that is already waiting is interrupted.
			waiting := make(chan error, 1)
			go func() {
				_, err := c.Read(buf)
				waiting <- err
			}()
			time.Sleep(100 * time.Millisecond)
			c.SetReadDeadline(time.Now())
			select {
			case err := <-waiting:
				expired("waiting Read", err)
			case <-time.After(3 * time.Second):
				t.Fatal("Read is still blocked")
			}

			// Without the limit it works again.
			c.SetReadDeadline(time.Time{})
			if _, err := test.peer.Write([]byte("hi")); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hi" {
				t.Fatalf("got %q, %v", buf, err)
			}

			// SetDeadline covers both. Nobody reads, so only a part is sent.
			c.SetDeadline(time.Now().Add(300 * time.Millisecond))
			data := make([]byte, 50<<20) // more than fits on the way
			n, err := c.Write(data)
			expired("Write", err)
			if n == 0 || n == len(data) {
				t.Errorf("Write sent %d of %d bytes, want a part", n, len(data))
			}
			_, err = c.Read(buf)
			expired("Read", err)

			// Writing works again too, once the other side reads.
			c.SetDeadline(time.Time{})
			go io.Copy(io.Discard, test.peer)
			if _, err := c.Write([]byte("more")); err != nil {
				t.Errorf("Write without a limit: %v", err)
			}
		})
	}

	conn.Close()
	for name, set := range map[string]func(time.Time) error{
		"SetDeadline":      conn.SetDeadline,
		"SetReadDeadline":  conn.SetReadDeadline,
		"SetWriteDeadline": conn.SetWriteDeadline,
	} {
		if err := set(time.Now()); !errors.Is(err, net.ErrClosed) {
			t.Errorf("%s after Close: got %v, want net.ErrClosed", name, err)
		}
	}
}

func TestHTTPOverSilk(t *testing.T) {
	r := startRelay(t)
	ln, err := bind(t, r).Listen("web/1")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.Copy(w, io.MultiReader(strings.NewReader(req.RemoteAddr+" "), req.Body))
	})}
	go srv.Serve(ln)

	ep := bind(t, r)
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return ep.DialContext(ctx, ln.Key().String(), "web/1")
		},
	}}
	for range 3 {
		resp, err := client.Post("http://peer/", "text/plain", strings.NewReader("hi"))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if want := ep.Key().String() + " hi"; string(body) != want {
			t.Errorf("got %q, want %q", body, want)
		}
	}
	start := time.Now()
	if err := srv.Shutdown(testContext(t)); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("Shutdown took %v", d)
	}
}

// With QUIC alone, the server would not notice a client that waits for it to
// speak first.
func TestServerSpeaksFirst(t *testing.T) {
	a, b := connPair(t, startRelay(t))
	go func() {
		fmt.Fprint(b, "welcome")
		b.Close()
	}()
	if got, err := io.ReadAll(a); err != nil || string(got) != "welcome" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestMixingConnsAndSessionsFailsClearly(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	server, client := bind(t, r), bind(t, r)
	if _, err := server.Listen("a/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ListenSession("b/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DialSession(ctx, server.Key().String(), "a/1"); !errors.Is(err, ErrProtocolRefused) {
		t.Errorf("session to a conn listener: %v", err)
	}
	if _, err := client.DialContext(ctx, server.Key().String(), "b/1"); !errors.Is(err, ErrProtocolRefused) {
		t.Errorf("conn to a session listener: %v", err)
	}
	if _, err := server.Listen("conn:x"); err == nil {
		t.Error("accepted a reserved name")
	}
}

// A peer that connects and then does nothing must not keep others out.
func TestSilentPeerDoesNotBlockAccept(t *testing.T) {
	ctx := testContext(t)
	r := startRelay(t)
	ln, err := bind(t, r).Listen(testProtocol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bind(t, r).dialSession(ctx, ln.Key().String(), testProtocol, connPrefix); err != nil {
		t.Fatal(err)
	}
	good := bind(t, r)
	if _, err := good.DialContext(ctx, ln.Key().String(), testProtocol); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.AcceptConn()
	if err != nil || conn.RemoteKey() != good.Key() {
		t.Fatalf("got %v, %v", conn, err)
	}
}

func TestDialBadKey(t *testing.T) {
	for _, s := range []string{"", "hello", newKey(t).Public().String() + "a"} {
		if _, err := Dial(s, testProtocol, Minimal()); err == nil || errors.Is(err, ErrNoRelay) {
			t.Errorf("%q: got %v", s, err)
		}
	}
}
