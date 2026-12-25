package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func startTLSRelay(t *testing.T) (string, http.RoundTripper) {
	t.Helper()
	srv := httptest.NewTLSServer(NewServer())
	t.Cleanup(srv.Close)
	return srv.URL, srv.Client().Transport
}

func TestClientSendRecv(t *testing.T) {
	ctx := testContext(t)
	url, transport := startTLSRelay(t)
	keyA, keyB := generateKey(t), generateKey(t)
	a, err := Connect(ctx, url, keyA, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Connect(ctx, url, keyB, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if err := a.Send(keyB.Public(), []byte("hello")); err != nil {
		t.Fatal(err)
	}
	m, err := b.Recv()
	if err != nil || m.Peer != keyA.Public() || string(m.Payload) != "hello" || m.Gone {
		t.Fatalf("got %+v, %v", m, err)
	}

	nobody := generateKey(t).Public()
	if err := a.Send(nobody, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	m, err = a.Recv()
	if err != nil || m.Peer != nobody || !m.Gone {
		t.Fatalf("got %+v, %v, want Gone", m, err)
	}
}

func TestClientReplaced(t *testing.T) {
	ctx := testContext(t)
	url, transport := startTLSRelay(t)
	k := generateKey(t)
	first, err := Connect(ctx, url, k, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Connect(ctx, url, k, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := first.Recv(); !errors.Is(err, ErrReplaced) {
		t.Fatalf("got %v, want ErrReplaced", err)
	}
}

func TestConnectNotRelay(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := Connect(testContext(t), srv.URL, generateKey(t), srv.Client().Transport)
	if !errors.Is(err, ErrNotRelay) {
		t.Fatalf("got %v, want ErrNotRelay", err)
	}
}
