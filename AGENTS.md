# AGENTS.md

Guidance for anyone changing this repository, with or without an AI tool.
User documentation is in `docs/`. The plan for the command line tools is in
[tools/DESIGN.md](tools/DESIGN.md), and nothing in it exists until it is in the code.

## What silk is

A Go library that connects two programs by public key instead of IP address, over
QUIC, directly when possible and through a relay otherwise. The library must always
be usable alone, without any daemon.

| Path | What it has |
|---|---|
| `*.go` | The library: endpoint, sessions, connections, hole punching |
| `key/` | Ed25519 identities and how they are saved |
| `lookup/` | Finding peers: mDNS, DHT, pkarr |
| `relay/`, `cmd/silk-relay/` | The relay, as a package and as a program |
| `internal/proto/` | Relay wire format |
| `examples/`, `docs/snippets/` | Code shown on the website, compiled by CI |

## Checks

Run these before proposing a change. CI runs all of them:

```sh
test -z "$(gofmt -l .)"
go mod tidy -diff
go vet ./...
GOOS=windows go vet ./...
GOOS=darwin go vet ./...
go test -race ./...
```

## Rules that must not break

**Identity**

- The only proof of who a peer is comes from its key in the TLS handshake. Addresses,
  relays and lookup records are hints, and may be wrong or malicious.
- `InsecureSkipVerify` in `clientTLS` is only safe because `VerifyConnection` compares
  the peer's key. Never remove or weaken that check.
- The zero public key is never an identity: anyone can sign for it. `remoteKey` refuses it.
- Never authenticate with the endpoint's real key on a relay it didn't choose. Such a
  relay could pass the login on and take its place on its home relay.
- Two running endpoints must not share a key. The relay keeps the newest, and the
  other one closes with a fatal error.
- Never write secret keys to logs, errors or command lines. Never overwrite a key file.

**Privacy**

- Records in the DHT and pkarr never contain IP addresses.
- Listeners never announce themselves on the local network. They only answer whoever
  asks for their exact key.
- Relays can read the protocol name (TLS ALPN), who talks to whom, when and how much.
  Don't put anything private in a protocol name.
- With `RelayOnly`, peers must never learn each other's IP address.
- Hole punching reveals IP addresses to the other peer. It must never start for a peer
  that `WithAuthorize` refuses. Closing a connection after `Accept` is too late.
- Decide who may connect only after the TLS handshake. `VerifyConnection` runs before the
  peer's signature is checked, so refusing there tells anyone which keys are allowed.

**Network input**

- Everything a peer, relay or lookup sends is untrusted. Limit its size and count
  before using it, as `maxCandidates` and `maxPunchMessage` do.
- A peer must not be able to make silk send traffic to loopback or multicast addresses.
- Don't enable QUIC 0-RTT without a design for replayed data.

**API**

- `Conn` is a `net.Conn` and `Listener` is a `net.Listener`. They must behave as the
  standard library documents.
- Changing the wire format or protocol names breaks peers running older versions. Say
  so in the pull request.

## Style

- Prefer the standard library. A new dependency needs a reason in the pull request.
- Comments explain why, in plain and short English.
- Follow the code around you. Keep changes small and don't mix refactoring with
  behavior changes.
- Fix the cause of a failing or flaky test. Don't skip it or just raise its timeout.
- Tests use no external network. Use the helpers in `silk_test.go`, such as `startRelay`.
- Update `docs/` in the same change when behavior, options or limits change, above all
  `docs/security.md` and `docs/technical.md`.
- Don't describe planned features as if they existed, or claim that silk was audited.

## Code documentation

The API reference on [pkg.go.dev](https://pkg.go.dev/github.com/neozmmv/silk) is made
from the comments in the code. Every code change must leave them complete and correct,
in the same pull request.

- Every exported package, type, function, method, constant, variable and struct field
  has a doc comment. A group of constants or fields may share one if it is clear.
- Put it directly above the declaration, with no blank line in between, and start with
  the name: `// Dial connects to the peer with the given public key...`
- Say what a caller needs to know and can't see in the signature: errors that can be
  checked with `errors.Is`, defaults, limits, timeouts, who must close what, whether it
  is safe for several goroutines, and what it reveals to others.
- When behavior changes, update the comment of everything it affects, including the
  package comment.
- Link to other names with brackets, such as `[Endpoint.Close]` or `[net.Conn]`.
- Each package has one package comment. For a program, it explains how to use it.
- New features in the public API get a testable example, such as `ExampleDial` in
  `example_test.go`. Give it an `// Output:` comment only if it runs without a network.
- To retire something, keep it and add a paragraph starting with `Deprecated:` that
  says what to use instead.
- Unexported code needs a comment when its reason or its rules aren't obvious.

Check the result with `go doc -all .`, or `go doc -all ./key` for another package.
pkg.go.dev only shows it after a version is released.

## Git

- Every change goes through a pull request from its own branch. Never push to `master`.
- One pull request does one thing: a single feature, fix or refactor, with its tests and
  documentation. Unrelated changes go in another one.
- Every commit message and pull request title follows
  [Conventional Commits](https://www.conventionalcommits.org), such as
  `fix(relay): close idle connections`. Mark breaking changes with `!`, as in `feat!:`.
- Never push tags or run release workflows unless a maintainer asks. A published Go
  version can't be changed.
- See [CONTRIBUTING.md](CONTRIBUTING.md) for commit types, the docs, the relay image and releases.

## Using AI tools

They are welcome. Whoever opens the pull request is responsible for it: understand
every line, test it, and be able to explain it. Changes to TLS, keys, authorization,
the relay login or hole punching always need careful human review.

Report security problems privately, as described in `docs/security.md`.