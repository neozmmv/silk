# silk

Connections between peers identified by public key, for Go. Work in progress:
the relay works, the client library does not exist yet.

## Running a relay

```sh
cd deploy
docker compose up -d
```

The relay now listens on `127.0.0.1:8080` over plain HTTP. Clients only accept
https, so point your existing reverse proxy at it. The proxy must handle the
certificate and allow WebSockets on `/relay`.

nginx, inside the `server` block of your https site:

```nginx
location = /relay {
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
	reverse_proxy /relay 127.0.0.1:8080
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

Set `IMAGE` and `TAG` to change the image name.
