# silk tools: design and roadmap

**Status: planned.** Nothing here is implemented yet, and names may change. When a
part is done, document it in `docs/` and remove it from this file.

## Goal

A small set of connectivity tools built on the silk library: reach services, send
files and check connections between machines, knowing only their public keys. No open
ports, no accounts, and no need to be on the same network.

The library stays independent. `silkd` is only one of its users, and uses nothing but
its public API.

## Principles

1. **Nothing is reachable without an `allow`.** Knowing a key is not a permission, and
   neither is adding a peer.
2. **Permissions are narrow.** Access to one service never implies another, and never
   implies the VPN.
3. **One daemon owns the identity.** Two endpoints can't share a key, so only `silkd`
   opens an endpoint with it. Programs that use the library directly need their own key.
4. **No root by default.** `silkd` runs as the user. Only the future VPN needs more
   privileges, in a separate process.
5. **Familiar names.** Commands are named after Unix tools when they behave alike, and
   get another name when they don't.

## Layout

```
silk/
  go.mod                # library and silk-relay
  go.work               # local development: . and ./tools
  cmd/silk-relay/
  tools/
    go.mod              # github.com/neozmmv/silk/tools
    cmd/silk/           # main.go only starts the root command
    cmd/silkd/
    internal/
      cli/              # commands of silk, one file for each
      daemon/           # commands and services of silkd
      ipc/              # the local socket between them
```

- `tools/` is a separate module, so that CLI, terminal and VPN dependencies stay out
  of the library.
- Library versions are tagged `v0.x.y`, and tools `tools/v0.x.y`. The release workflow
  only handles `v*`, so the tools need their own.
- No `replace` in `tools/go.mod`, because it breaks `go install ...@latest`. Use
  `go.work` instead.
- Before a release, build and test the tools with `GOWORK=off`, against a published
  version of the library.
- The relay's Dockerfile copies the whole repository. Once `go.work` exists, build the
  image with `GOWORK=off`.
- Go lets `tools/` import the library's `internal/` packages. Don't: if the tools need
  something, the public API is missing it.
- `./...` at the root doesn't include `tools/`. CI must check both modules.

| Program | Role |
|---|---|
| `silk` | Command line. Talks to `silkd` and has no endpoint of its own |
| `silkd` | Owns the key, the endpoint, the peers, the permissions and the services |
| `silk-vpn` | Later: privileged process that only handles the TUN device |

There is no separate `silkshd`. A remote shell would be a service inside `silkd`.

## Command line

`silk` and `silkd` use [Cobra](https://github.com/spf13/cobra). It gives subcommands,
help and shell completion that look the same everywhere.

- Cobra is a dependency of `tools/` only. The library, `silk-relay` and the examples
  keep using the standard `flag` package.
- Each command has its own file and a function that returns its `*cobra.Command`. No
  global commands registered in `init`, so that tests can create their own.
- Commands only read arguments, call `silkd` and print. The logic lives elsewhere.
- Use `RunE` and return errors, instead of exiting inside a command. Set `SilenceUsage`,
  so that a failed connection doesn't print the whole help.
- Pass `cmd.Context()` to everything that can wait, so that Ctrl+C works.
- Every command has `Short`, `Example` and checks its arguments with `Args`.
- Results go to stdout, and messages and errors to stderr. For `silk nc` this is
  essential: anything else on stdout would corrupt the connection.
- Commands that print data for scripts have `--json`.
- Complete peer and service names in the shell with `ValidArgsFunction`.
- `silk ssh` must hand OpenSSH's own flags over untouched, instead of parsing them.

## Library work this needs

### Authorization (first)

```go
// Runs during the TLS handshake, for every incoming connection.
silk.WithAuthorize(func(peer key.PublicKey, protocol string) error)

// The simple case: a fixed list of keys.
silk.AllowKeys(keys...)

// Ends every open session with a peer, for when access is revoked.
endpoint.Disconnect(peer)

var ErrUnauthorized error
```

- It must decide before hole punching starts. Otherwise a refused peer still learns
  the listener's IP address.
- `serverTLS` can call it from `VerifyConnection`, which knows the key and the
  negotiated protocol. Remove the `conn:` prefix before calling it.
- In TLS 1.3 the client can finish its handshake before the server has checked it. So
  `Dial` may succeed and the connection fail right after. The dialer must still get
  `ErrUnauthorized`, not a generic error.
- When revoking, update the list first and disconnect second, so that the peer can't
  come back in between.
- It doesn't hide a listener from the local network: mDNS still answers whoever asks
  for its exact key.

### Later

- **Datagrams:** `Session.SendDatagram`, `ReceiveDatagram` and `MaxDatagramSize`, over
  QUIC datagrams. The limit is close to 1200 bytes, so 1280-byte VPN packets don't fit
  in one. Relays use TCP, so there a lost packet becomes a delay.
- **Statistics:** `Session.Stats()`, with round trip time, bytes and current path.
- **Encrypted key files:** `key.SaveEncrypted` and `key.LoadEncrypted`.
- **Port mapping:** `WithPortMapping`, for UPnP, NAT-PMP and PCP. UPnP doesn't help
  behind carrier-grade NAT.

## How silkd works

- **Local socket.** `silk` talks to `silkd` through a socket that only the same user
  can open: a Unix socket, or a named pipe on Windows. Whoever can use it acts with
  this machine's identity, so its permissions are a security boundary.
- **Two checks.** The handshake checks if the peer has any permission for a protocol,
  such as `silk-forward/1`. Then `silkd` checks the exact service, such as `ssh`,
  inside the encrypted connection. Service names must not be in the protocol name,
  because relays can read it.
- **Same answer.** A service that doesn't exist and one that isn't allowed get the
  same error, so that peers can't find out what is there.
- **Files.** `silkd` never opens a path received from a peer or from the socket. The
  command line reads and writes files, with the user's own permissions.
- **Relays.** The default ones are only for development. Setting your own must be easy.

## Commands

### Service and identity

| Command | What it does |
|---|---|
| `silk service install\|uninstall\|start\|stop` | Manages `silkd` |
| `silk id` | Prints this machine's public key |
| `silk status [--json]` | Shows the key, relays, and connected peers |
| `silk relay set\|list\|test` | Chooses and checks relays |

### Peers and permissions

| Command | What it does |
|---|---|
| `silk peer add <name> <key>` | Names a key. Grants nothing |
| `silk peer list`, `silk peer remove <name>` | Removing also drops its permissions |
| `silk allow <peer> <service>` | Grants one service, such as `file` or `forward:ssh` |
| `silk deny <peer> [service]` | Revokes one or all, and closes what is open |
| `silk whois <key>` | Shows the local name and permissions of a key |

### Network tools

| Command | What it does |
|---|---|
| `silk ping <peer>` | Round trip time, and whether the path is direct |
| `silk nslookup <peer>` | Asks the DHT, pkarr and mDNS, and shows what each knows |
| `silk netstat` | Open sessions, services, traffic and paths |
| `silk traceroute <peer>` | Later: time to the relay and to the peer |

### Services

| Command | What it does |
|---|---|
| `silk share add <name> <address>` | Offers a local TCP port to allowed peers |
| `silk share list`, `silk share remove <name>` | Manages those ports |
| `silk services <peer>` | Lists what that peer lets this machine use |
| `silk forward <peer>:<name> <address>` | Opens a local port connected to a service |
| `silk nc <peer>:<name>` | Connects a service to stdin and stdout |
| `silk ssh [user@]<peer>` | Runs OpenSSH through `silk nc` |

```sh
# At home
silk peer add laptop <laptop-key>
silk share add ssh 127.0.0.1:22
silk allow laptop forward:ssh

# On the laptop, on any network
silk peer add home <home-key>
ssh -o ProxyCommand="silk nc home:ssh" user@home
```

Shared services see connections coming from `127.0.0.1`. Databases and admin pages that
trust localhost without a password will trust the remote peer too. `silk share add`
must warn about this.

### Files

| Command | What it does |
|---|---|
| `silk send <file> <peer>` | Offers a file and waits for an answer |
| `silk inbox list\|accept\|reject` | Handles offers received |
| `silk send <file> --ticket` | Makes a one-time ticket for someone who isn't a peer |
| `silk get <ticket>` | Downloads with a ticket |

A ticket carries the sender's public key and a one-time secret key to dial with. The
sender allows only that key, for only that file, until it is used or expires. This way
strangers never need to pass the handshake. A ticket is a secret, and must be shown as
one.

## VPN (optional, last)

It would live in the same `silk` program, as `silk vpn up|down|status`, but stay
separate from everything above:

| | `share` and `forward` | `vpn` |
|---|---|---|
| Reaches | One service | The machine, by IP address |
| Carries | TCP | TCP, UDP and ICMP |
| Root | No | Only `silk-vpn` |
| Permission | `forward:web` | `vpn:22` or `vpn:*` |

A VPN reaches everything that listens on all interfaces, which many programs do by
default. So incoming traffic is blocked unless allowed, port by port or with `vpn:*`.

It needs datagrams, and a way to carry packets larger than one datagram.

## Roadmap

| Phase | What | Done when |
|---|---|---|
| 1 | Library: authorization | A refused key never gets the listener's addresses through hole punching, and revoking ends open sessions |
| 2 | `silkd`, `service`, `id`, `status`, `relay`, `peer`, `allow`, `deny`, `ping`, `nslookup` | Two machines add and ping each other, also after a restart |
| 3 | `share`, `services`, `forward`, `nc`, `ssh` | SSH works between two different networks. First release, `tools/v0.1.0` |
| 4 | `send`, `inbox`, `get`, `whois`, `netstat` | Files arrive complete, with and without a ticket |
| 5 | Library: datagrams, statistics, encrypted keys, port mapping | Each is tested both directly and through a relay |
| 6 | Optional: shell, VPN, key rotation | To be decided |

## Out of scope for now

- Changing users in a remote shell. It would run as the user of `silkd`, be off by
  default, and need its own permission. `silk ssh` covers most needs.
- Groups, graphical interfaces and mobile apps.
- Making services public to people without silk.

## Open questions

- Who may ping? An answer requires a connection, which can reveal the IP address. Any
  added peer, or only those with a permission?
- How should `silkd` start on Windows, where services don't normally run as the user?
  On Linux, how should it keep running after logout?
- Key rotation: the key is the address, so a new key is a new peer. The old key could
  sign the change, but if it leaked, so could an attacker.
- Should the VPN exist at all, or stay in a separate project?