# silk

Connections between peers identified by public key, for Go. Work in progress:
peers on the same local network connect directly, others go through a relay.
Direct connections across the internet are not implemented yet.

## Usage

```go
// Peer A keeps its key in a file and shares the public part.
k, err := key.LoadOrGenerate("silk.key")
ln, err := silk.Listen("myapp/1", silk.WithRelay("https://relay.example.com"), silk.WithKey(k))
conn, err := ln.Accept(ctx)
stream, err := conn.AcceptStream(ctx)

// Peer B only needs A's public key.
conn, err := silk.Dial(ctx, peerKey, "myapp/1")
stream, err := conn.OpenStream(ctx) // a net.Conn
```

Connections are QUIC, encrypted end to end: the relay can't read them. Anyone
who knows a key can dial it, so check `conn.RemoteKey()` if that matters.

Programs that open many connections should create one endpoint with `silk.Bind`
and use its `Dial` and `Listen` methods.

### Finding peers

Presets choose how peers are found, and go before other options:

| Preset | Local network (mDNS) | DHT | pkarr servers | Relay |
|---|---|---|---|---|
| `Default()`, used if none is given | yes | yes | yes | add `WithRelay` to be reachable from anywhere |
| `LAN()` | yes | | | |
| `DHTOnly()` | | yes | | add `WithRelay` to listen |
| `RelayOnly(url)` | | | | `url`, which both peers must use |
| `Minimal()` | | | | add `WithRelay`, `WithLookup` |

```go
ep, err := silk.Bind(ctx, silk.Minimal(),
    silk.WithLookup(silk.DHT(), silk.Pkarr("https://pkarr.example.com")),
    silk.WithRelay("https://relay.example.com"))
```

A listener with a relay publishes the relay's URL, signed with its key, to the
DHT and pkarr servers. Anyone who knows the key can look it up. IP addresses
are only told to those on the local network who ask for that exact key.
`RelayOnly` publishes nothing.

`conn.Direct()` tells whether a connection avoids the relay.

[examples/echo](examples/echo/main.go) is a complete program.

## Running a relay

```sh
cd deploy
docker compose up -d
```

The relay now listens on `127.0.0.1:8080` over plain HTTP. Clients only accept
https, so point your existing reverse proxy at it. The proxy must handle the
certificate and allow WebSockets on `/relay`. The root page, `/`, returns
JSON identifying the silk relay and its version.

nginx, inside the `server` block of your https site:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 120s;
}
```

Caddy:

```
relay.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

The relay pings each peer every 30 seconds, so any proxy idle timeout must be
longer than that.

If your proxy runs in Docker, `127.0.0.1` is the proxy's own container. Put
both containers on the same Docker network and use `http://relay:8080`.

Then check it from the repository root, on any machine:

```sh
go run ./cmd/silk-relay verify https://relay.example.com
```

To change the port or limits, see `deploy/.env.example`.

### Building the image

```sh
docker buildx bake                 # this machine's architecture
docker buildx bake release --push  # amd64 and arm64, pushed to the registry
```

Set `IMAGE` and `TAG` to change the image name, and `VERSION` to set the version
shown on the root page, for example `VERSION=v0.1.0 TAG=v0.1.0`.

After updating the code, rebuild a Compose deployment with
`docker compose up -d --build`.
