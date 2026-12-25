# Host a relay

Peers on different networks need a relay to find a way to each other. The default
ones are for development, so **run your own for anything others depend on**.

You need a server with Docker, a domain, and a reverse proxy that handles https.

## 1. Start it

```sh
curl -O https://raw.githubusercontent.com/neozmmv/silk/master/deploy/compose.yaml
docker compose up -d
```

The relay now listens on `127.0.0.1:7455`, which spells SILK on a phone keypad.
Only this machine can reach it, so peers can't use it yet. That's the next step.

::: details What's in the compose file
<<< ../deploy/compose.yaml
:::

## 2. Point your reverse proxy at it

**You must do this step yourself.** The relay speaks plain HTTP and doesn't come with
a proxy or a certificate, while silk only accepts `https`. So your own reverse proxy
has to receive the https traffic and pass it on to the relay's port, `7455`:

```txt
peers ── https, port 443 ──▶ your reverse proxy ── http ──▶ 127.0.0.1:7455 (relay)
```

1. Point a domain, such as `relay.example.com`, at your server.
2. Set up https for it in your proxy.
3. Forward that domain to `http://127.0.0.1:7455`, with WebSockets allowed:

::: code-group

```nginx [nginx]
# Inside the server block of your https site
location / {
    proxy_pass http://127.0.0.1:7455;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 120s;
}
```

```txt [Caddy]
relay.example.com {
	reverse_proxy 127.0.0.1:7455
}
```

:::

- The relay pings each peer every 30 seconds. Idle timeouts in the proxy must be
  longer than that.
- If the proxy runs in Docker, `127.0.0.1` is the proxy's own container. Put both
  on the same Docker network and use `http://relay:7455`.

### Which ports to open

Only the proxy's **TCP port 443**. Some proxies also need port 80 to get their
certificate. Keep `7455` closed to the internet.

**No UDP port is needed**, not even for hole punching. The relay only introduces the
peers. Direct traffic then flows between them without touching your server, and
public STUN servers tell them their addresses. The peers don't need to open ports on
their routers either, but their networks must allow outgoing UDP. Otherwise they
stay on the relay.

## 3. Check it

From any machine:

```sh
docker run --rm ghcr.io/neozmmv/silk-relay verify https://relay.example.com
```

It answers `ok: this is a silk relay`. Opening the address in a browser shows
which version runs:

```json
{"service":"silk-relay","version":"v0.1.0","protocol":1}
```

You can run the same check from Go:

<<< ./snippets/snippets.go#verify{go}

## 4. Use it

Only listeners need to know it:

<<< ./snippets/snippets.go#relays{go}

With two or more on different servers, peers can still be reached while one is
down.

## Settings

Put them in a file called `.env` next to `compose.yaml`, then run
`docker compose up -d` again.

| Setting | Default | Meaning |
|---|---|---|
| `SILK_BIND` | `127.0.0.1:7455` | Where your proxy connects to. Keep it private, as it isn't https. |
| `SILK_MAX_CONNS` | `10000` | Connections open at once. More are refused with status 503. |
| `SILK_RATE_LIMIT` | `4194304` | Bytes per second each peer may send. Faster ones are slowed down. |
| `SILK_IMAGE` | `ghcr.io/neozmmv/silk-relay:latest` | Which image to run. |

::: warning Relays are open
Any silk peer that knows the address can use your relay, and listeners publish it.
There is no access list yet. These limits are what keeps the cost under control.
:::

## Update it

```sh
docker compose pull
docker compose up -d
```

Peers reconnect by themselves, and connections survive a restart that takes less
than a minute. The relay's version is independent of the library's. What must
match is the `protocol` number, which is `1`.

## Without Docker

```sh
go install github.com/neozmmv/silk/cmd/silk-relay@latest
silk-relay
```

It reads `SILK_ADDR`, `SILK_MAX_CONNS` and `SILK_RATE_LIMIT` from the environment.
Without `SILK_ADDR` it accepts connections from any machine. Set
`SILK_ADDR=127.0.0.1:7455` if the proxy is on the same one.

You can also add a relay to your own Go server, as an `http.Handler`. See the
[relay package](https://pkg.go.dev/github.com/neozmmv/silk/relay).
