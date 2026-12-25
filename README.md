# silk

Connections between peers identified by public key, for Go. Work in progress:
the relay works, the client library does not exist yet.

## Running a relay

You need a server with Docker, ports 80 and 443 open, and a domain pointing
to it.

```sh
cd deploy
cp .env.example .env    # set SILK_DOMAIN
docker compose up -d
```

Caddy gets the https certificate on its own. Then check it from anywhere:

```sh
go run github.com/neozmmv/silk/cmd/silk-relay@latest verify https://relay.example.com
```

### Building the image

```sh
docker buildx bake                 # this machine's architecture
docker buildx bake release --push  # amd64 and arm64, pushed to the registry
```

Set `IMAGE` and `TAG` to change the image name.
