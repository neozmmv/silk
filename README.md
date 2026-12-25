# silk

Connections between peers identified by public key, for Go. Peers connect
directly when their networks allow it, and through a relay when they don't.
Work in progress: the API may still change.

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
| `Default()`, used if none is given | yes | yes | yes | public ones for development, see below |
| `LAN()` | yes | | | |
| `DHTOnly()` | | yes | | add `WithRelay` to listen |
| `RelayOnly(urls...)` | | | | the given ones, at least one in common |
| `Minimal()` | | | | add `WithRelay`, `WithLookup` |

```go
ep, err := silk.Bind(ctx, silk.Minimal(),
    silk.WithLookup(silk.DHT(), silk.Pkarr("https://pkarr.example.com")),
    silk.WithRelay("https://relay.example.com"))
```

A listener publishes the URLs of its relays, signed with its key, to the DHT
and pkarr servers. Anyone who knows the key can look it up. IP addresses are
not published there. `RelayOnly` publishes nothing.

### Direct connections

Peers on the same local network connect directly from the start. Others start
on a relay, and then try to open a direct path through both routers (hole
punching). If that works, the connection moves to it without interruption and
no longer needs the relay. If the path fails later, the connection goes back.
`conn.Direct()` tells which one is in use.

It doesn't work on every network: when both routers are strict, as in many
companies and mobile networks, traffic stays on the relay.

Peers tell each other their IP addresses to do this, through their encrypted
connection. **Anyone who can dial a listener can learn its IP address.** To
hide it behind the relay, use `RelayOnly`, or `Minimal` with the lookups you
want. `WithHolePunching(false)` turns this off for connections that start on a
relay, but `Default` still connects directly within the local network.

To learn their public address, peers ask the servers in
`silk.DefaultSTUNServers`, run by Cloudflare and Google. Use `silk.WithSTUN` to
choose others.

### Relays

Relays introduce peers that are on different networks, and forward their
encrypted traffic while there is no direct path. Only listeners choose relays: dialers use the ones the peer published.

**The default relays are for testing and development only.** If a listener
doesn't choose its own, `Default()` uses the public relays in
`silk.DefaultRelays`, currently `https://silk1.neozmmv.dev`. They have limits,
come with no guarantee of speed or availability, and may change or stop at any
time. Like any relay, they can see peers' IP addresses, who talks to whom and
how much, but not what is sent.

**For real use, [run your own](#running-a-relay)** and set it on the listener:

```go
ln, err := silk.Listen("myapp/1", silk.WithKey(k),
    silk.WithRelay("https://relay1.example.com", "https://relay2.example.com"))
```

The listener stays connected to all of them, up to four, and can be reached
while any of them works. If a relay fails, direct connections go on. Those still
going through it are lost if it doesn't come back within a minute, and have to
be dialed again.

[examples/echo](examples/echo/main.go) is a complete program.

## Running a relay

You only need Docker and the compose file:

```sh
curl -O https://raw.githubusercontent.com/neozmmv/silk/master/deploy/compose.yaml
docker compose up -d
```

To update it later, run `docker compose pull && docker compose up -d`.

The relay now listens on `127.0.0.1:7455` (SILK on a phone keypad) over plain
HTTP. Clients only accept
https, so point your existing reverse proxy at it. The proxy must handle the
certificate and allow WebSockets on `/relay`. The root page, `/`, returns
JSON identifying the silk relay and its version.

nginx, inside the `server` block of your https site:

```nginx
location / {
    proxy_pass http://127.0.0.1:7455;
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
	reverse_proxy 127.0.0.1:7455
}
```

The relay pings each peer every 30 seconds, so any proxy idle timeout must be
longer than that.

If your proxy runs in Docker, `127.0.0.1` is the proxy's own container. Put
both containers on the same Docker network and use `http://relay:7455`.

Relays are open: any silk peer that knows the URL can use yours. Limit what
that can cost you with a `.env` file next to `compose.yaml`.

Then check it, from any machine:

```sh
docker run --rm ghcr.io/neozmmv/silk-relay verify https://relay.example.com
```

For the port, limits and other settings, see
[deploy/.env.example](deploy/.env.example).

### Building the image

To run a relay built from this repository:

```sh
cd deploy
docker compose -f compose.yaml -f compose.build.yaml up -d --build
```

`docker buildx bake` only builds the image. Set `IMAGE`, `TAG` and `VERSION` to
change its name and the version on its root page.

## Releasing

The library and the relay image are released separately, each with its own
version.

**Library:** push a version tag from `master`, once CI has passed there:

```sh
git tag v0.1.0
git push origin v0.1.0
```

The tag publishes the library, so a version can't be changed afterwards. A
workflow then runs the checks and creates the GitHub release.

**Relay image:** in the Actions tab, run **Publish relay image** with a version
like `v0.1.0`. It runs the checks and publishes the current `master` to
`ghcr.io/neozmmv/silk-relay`.

## License

Licensed under either the [Apache License 2.0](LICENSE-APACHE) or the
[MIT license](LICENSE-MIT), at your option.

Unless you say otherwise, any contribution you submit for inclusion in silk is
licensed under both, without additional terms.
