# silk tools: design and roadmap

**Status: planned.** Only the steps ticked in [Implementation steps](#implementation-steps)
exist. Names may change. When a step is done, tick it, document it in `docs/`, and correct
whatever turned out different here.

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

`WithAuthorize`, `AllowKeys`, `ErrUnauthorized` and `Endpoint.Disconnect` exist, and are
described in their doc comments and in `docs/`. What matters for `silkd`:

- The function runs after the handshake, in `Endpoint.deliver`, and before hole punching. It
  can't run in `VerifyConnection`, as first planned: TLS calls that before checking the
  peer's signature, so the error told anyone with a copied public key if it was allowed.
- A call proves that the peer has the key.
- `Dial` waits until the listener confirms the connection, one more round trip. Only
  listeners with `WithAuthorize` confirm, and they say so in their certificate, so nothing
  changes with others or with v0.2.x. `DialSession` doesn't wait.
- When revoking, update the list first and disconnect second, so that the peer can't
  come back in between.
- `Disconnect` doesn't stop `silkd` from dialing the peer again, and `WithAuthorize` isn't
  asked about dialed connections. Anything that reconnects by itself must check the list
  before dialing, and again after.
- A refused peer can still find out which protocols are listened for, because the TLS
  library refuses unknown ones before knowing who asks, with another error.
- Authorization doesn't hide a listener from the local network: mDNS still answers
  whoever asks for its exact key.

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
- **Ping.** `silkd` answers only peers with at least one permission, because answering can
  reveal the IP address. `silk allow <peer> ping` grants nothing else.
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
| `silk allow <peer> <service>` | Grants one service, such as `ping`, `file` or `forward:ssh` |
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
| 2 | `silkd`, `service`, `id`, `status`, `relay`, `peer`, `allow`, `deny`, `ping`, `nslookup` | Two machines add, allow and ping each other, also after a restart |
| 3 | `share`, `services`, `forward`, `nc`, `ssh` | SSH works between two different networks. First release, `tools/v0.1.0` |
| 4 | `send`, `inbox`, `get`, `whois`, `netstat` | Files arrive complete, with and without a ticket |
| 5 | Library: datagrams, statistics, encrypted keys, port mapping | Each is tested both directly and through a relay |
| 6 | Optional: shell, VPN, key rotation | To be decided |

## Implementation steps

In this order, with one pull request for each step. A step includes its tests, its doc
comments and its changes to `docs/`.

### Phase 1: authorization in the library

- [x] **1.1 Document every exported name.** In the library, the relay and
  `internal/proto`. `doc_test.go` fails when a new one has no comment.
- [x] **1.1b Keep secret keys out of formatted output.** `key.Key` keeps the secret behind a
  function and implements `fmt.Formatter`. Every verb prints `Key(Redacted)`, except `%T`
  and `%p`, which `fmt` handles alone and show only the type and an address.
  - In an unexported field, `fmt` can't call `Format`, so it prints the address of the
    function instead of `Key(Redacted)`.
  - `slog` writes a `Key` as `{}` in JSON. It has no `MarshalText`, which would let a program
    save a useless key without an error.
  - `reflect.DeepEqual` is false for equal keys. Compare their public keys.
  - New types that keep a `Key` go in the test of `redact_test.go`, which uses
    `internal/leaktest` to look for the secret in each format.
- [x] **1.2 `WithAuthorize` and `AllowKeys`.** `WithAuthorize` takes a function, and
  `AllowKeys` makes one from a list of keys. Without them, everything works as before.
  - `Bind` fails if the function is nil, instead of accepting everyone.
  - At most 64 calls run at once in an endpoint. Then new connections are refused, so a
    slow function doesn't keep others from being accepted while there is room.
  - Every handshake refuses the zero public key, which anyone can sign for, and the
    reserved protocol that listeners offer internally.
- [x] **1.3 `ErrUnauthorized`.** `Dial` returns it, and so do the methods of `Session`,
  `Stream` and `Conn` once the peer has refused. It means code 4. Code 1, a temporary
  refusal that is worth trying again, is still a generic error.
  - Outside of `Dial` it also matches `net.ErrClosed`, so check for it first.
  - A listener refuses new connections when 128 wait for `Accept`, instead of leaving `Dial`
    waiting.
  - The identifier in the certificate can't change after v0.3.0 is released.
- [x] **1.4 `Endpoint.Disconnect`.** Ends every connection with a peer, accepted or dialed,
  with code 4, and dials in progress. It returns nothing, and doesn't wait for the peer or
  the application. Authorization isn't checked a second time, because connections are
  registered before the function runs.
  - The function must read the current list each time. `AllowKeys` doesn't: it copies its
    keys.
  - The other side gets `ErrUnauthorized` even if it is still allowed.
  - `silk.Listen` and `silk.Dial` don't give access to it. It needs `silk.Bind`.
- [ ] **1.5 Release the library.** Done by the maintainer. The tools depend on this version.

### Phase 2: the daemon

- [ ] **2.1 The `tools/` module.** `go.mod`, `go.work`, empty root commands for `silk` and
  `silkd`, CI for both modules, and `GOWORK=off` in the relay's Dockerfile.
- [ ] **2.2 `silkd` and the local socket.** Loads or creates the key and opens the endpoint.
  Adds `silk id` and `silk status`. Test that other users can't open the socket, and that a
  second `silkd` fails with a clear message.
- [ ] **2.3 `silk relay`.** Set, list and test relays.
- [ ] **2.4 `silk peer`, `allow` and `deny`.** Saved in a file only the user can read, and
  replaced in one step so that a crash can't damage it. If it can't be read, refuse everyone.
- [ ] **2.5 `silk ping`.**
- [ ] **2.6 `silk nslookup`.**
- [ ] **2.7 `silk service`.** First settle the open question about starting `silkd`.

### Phase 3: services

- [ ] **3.1 `silk share` and `silk forward`.** Includes both permission checks and the
  warning about `127.0.0.1`.
- [ ] **3.2 `silk services`.**
- [ ] **3.3 `silk nc`.** Test it as a `ProxyCommand` of OpenSSH.
- [ ] **3.4 `silk ssh`.**
- [ ] **3.5 Release workflow for `tools/v*`.** The maintainer makes the release.

### Phase 4: files

- [ ] **4.1 `silk send` and `silk inbox`.**
- [ ] **4.2 Tickets and `silk get`.**
- [ ] **4.3 `silk whois` and `silk netstat`.**

### Phase 5: more in the library

- [ ] **5.1 Datagrams.**
- [ ] **5.2 Statistics.**
- [ ] **5.3 Encrypted key files.**
- [ ] **5.4 Port mapping.**

Phase 6 has no steps until it is decided.

## Out of scope for now

- Changing users in a remote shell. It would run as the user of `silkd`, be off by
  default, and need its own permission. `silk ssh` covers most needs.
- Groups, graphical interfaces and mobile apps.
- Making services public to people without silk.

## Open questions

- How should `silkd` start on Windows, where services don't normally run as the user?
  On Linux, how should it keep running after logout?
- Key rotation: the key is the address, so a new key is a new peer. The old key could
  sign the change, but if it leaked, so could an attacker.
- Should the VPN exist at all, or stay in a separate project?