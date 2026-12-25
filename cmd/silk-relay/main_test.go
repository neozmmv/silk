package main

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/neozmmv/silk/relay"
)

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if want := (config{":8080", relay.DefaultMaxConns, relay.DefaultRateLimit}); cfg != want {
		t.Errorf("defaults: got %+v, want %+v", cfg, want)
	}

	cfg, err = loadConfig(env(map[string]string{
		"SILK_ADDR": "127.0.0.1:9", "SILK_MAX_CONNS": "5", "SILK_RATE_LIMIT": "1000",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if want := (config{"127.0.0.1:9", 5, 1000}); cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}

	for _, bad := range []string{"0", "-1", "abc", "1.5"} {
		if _, err := loadConfig(env(map[string]string{"SILK_MAX_CONNS": bad})); err == nil {
			t.Errorf("SILK_MAX_CONNS=%q was accepted", bad)
		}
	}
}

func TestServe(t *testing.T) {
	cfg, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, cfg) }()

	if err := healthcheck(ctx, addr); err != nil {
		t.Fatalf("healthcheck: %v", err)
	}
	conn, _, err := websocket.Dial(ctx, "ws://"+addr+relay.Path, nil)
	if err != nil {
		t.Fatalf("relay route: %v", err)
	}
	defer conn.CloseNow()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not shut down")
	}
	if err := healthcheck(context.Background(), addr); err == nil {
		t.Fatal("healthcheck passed after shutdown")
	}
}
