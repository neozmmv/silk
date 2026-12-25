// Command silk-relay runs a silk relay.
//
//	silk-relay                 run the relay
//	silk-relay healthcheck     exit 0 if the local relay is healthy
//	silk-relay verify <url>    check that an https URL is a silk relay
//
// The relay serves plain HTTP and expects a reverse proxy in front of it to
// add https, which clients require. Settings come from the environment:
//
//	SILK_ADDR        listen address (default ":8080")
//	SILK_MAX_CONNS   maximum open connections
//	SILK_RATE_LIMIT  bytes per second each peer may send
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/neozmmv/silk/internal/proto"
	"github.com/neozmmv/silk/relay"
)

const (
	healthPath      = "/healthz"
	shutdownTimeout = 2 * time.Second
)

// version is the release name, set at build time with
// -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "silk-relay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	switch {
	case len(args) == 0:
		ln, err := net.Listen("tcp", cfg.addr)
		if err != nil {
			return err
		}
		return serve(ctx, ln, cfg)
	case len(args) == 1 && args[0] == "healthcheck":
		return healthcheck(ctx, cfg.addr)
	case len(args) == 2 && args[0] == "verify":
		if err := relay.Verify(ctx, args[1]); err != nil {
			return err
		}
		fmt.Println("ok: this is a silk relay")
		return nil
	default:
		return errors.New("usage: silk-relay [healthcheck | verify <url>]")
	}
}

type config struct {
	addr      string
	maxConns  int
	rateLimit int
}

func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{addr: getenv("SILK_ADDR")}
	if cfg.addr == "" {
		cfg.addr = ":8080"
	}
	var err error
	if cfg.maxConns, err = positiveInt(getenv, "SILK_MAX_CONNS", relay.DefaultMaxConns); err != nil {
		return config{}, err
	}
	if cfg.rateLimit, err = positiveInt(getenv, "SILK_RATE_LIMIT", relay.DefaultRateLimit); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func positiveInt(getenv func(string) string, name string, def int) (int, error) {
	s := getenv(name)
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive whole number, got %q", name, s)
	}
	return n, nil
}

// info is what the root page returns.
type info struct {
	Service  string `json:"service"`
	Version  string `json:"version"`  // software release
	Protocol int    `json:"protocol"` // relay protocol, which clients must match
}

// serve runs the relay on ln until ctx ends, then disconnects everyone.
func serve(ctx context.Context, ln net.Listener, cfg config) error {
	relaySrv := relay.NewServer(
		relay.WithMaxConns(cfg.maxConns),
		relay.WithRateLimit(cfg.rateLimit),
	)
	mux := http.NewServeMux()
	mux.Handle(relay.Path, relaySrv)
	// {$} matches only "/" itself, so unknown paths still get a 404.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(info{Service: "silk-relay", Version: version, Protocol: proto.Version})
	})
	mux.HandleFunc("GET "+healthPath, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	httpSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()
	slog.Info("relay listening", "version", version, "addr", ln.Addr().String(),
		"max_conns", cfg.maxConns, "rate_limit", cfg.rateLimit)

	select {
	case err := <-serveErr:
		relaySrv.Close()
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	relaySrv.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err := httpSrv.Shutdown(shutdownCtx)
	if errors.Is(err, context.DeadlineExceeded) {
		// Shutdown also waits for connections that never sent a request.
		// All peers are already gone, so it is safe to cut what is left.
		return httpSrv.Close()
	}
	return err
}

// healthcheck asks the relay on this machine if it is up. The container
// image has no shell or curl, so the binary has to check itself.
func healthcheck(ctx context.Context, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+healthPath, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s", resp.Status)
	}
	return nil
}
