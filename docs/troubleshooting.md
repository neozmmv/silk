# Troubleshooting

## "peer not found"

No lookup knows the key (`ErrPeerNotFound`).

- **The listener just started.** From another network, it can take several seconds
  until it is found. Try again.
- **The listener has no working relay.** It only publishes its record once a relay
  works. Look for `can't connect to relay` in its log.
- **The key is a different one.** Without `WithKey`, every run has a new key.
- **The presets don't match.** For example, a `LAN()` listener can't be found from
  elsewhere, and `RelayOnly` publishes nothing.

## "peer is not connected to the relay"

The record exists, but the peer isn't there now (`ErrPeerOffline`). It has stopped,
lost its network, or can't reach its relay. Records stay around for some time after
a listener stops. With `RelayOnly`, check that both use the same relay.

## "peer does not accept this protocol"

The peer is online, but isn't listening for that name (`ErrProtocolRefused`).
Compare the names on both sides: `myapp/1` and `myapp/2` are different. It also happens if
only one side uses [sessions](./guides#use-sessions-for-many-streams), or if one uses silk
`v0.1.0` and the other a newer version.

## "peer does not allow this key to connect"

The other peer's `WithAuthorize` refused this one (`ErrUnauthorized`). Check that it allows
the key that this peer uses now: without `WithKey`, it is a new one on every run.

With silk before v0.3.0, `Dial` works and the connection then fails with
`Application error 0x4 (remote): unauthorized`.

## It stays on the relay

`conn.Direct()` is `false` for the first moments, so give it some seconds. If it
stays that way:

- **A strict router.** Many company and mobile networks don't allow hole punching.
  One strict side can be enough to prevent it.
- **UDP is blocked.** Direct connections need it. Relays work without it.
- **It is off on one side.** Both need it. `RelayOnly`, `LAN` and `Minimal` don't
  turn it on.

Everything still works through the relay, only slower. Its speed limit is
[a setting](./relay#settings).

## Peers on the same network don't find each other

- Guest Wi-Fi and some access points keep devices from reaching each other.
- A firewall may block the program. Allow incoming connections if the system asks.
- Searches use IPv4 multicast on UDP port 5353. It usually doesn't cross VPNs,
  network segments or Docker's default networks.

## `Close` takes 10 seconds, or returns an error

It waits for the other side to read what you wrote, and that isn't happening. Make sure
that the other program reads everything it is sent, or closes its connection when it
isn't interested.

## The last data is missing

The program ended without calling `Close` on the connection, or before `Close` returned.
Remember that `log.Fatal` and `os.Exit` skip `defer`.

## With sessions

- **`AcceptStream` never returns.** The other side hasn't written to the stream yet. It is
  only noticed after its first byte.
- **The last data is missing.** `Session.Close` doesn't wait. Call `CloseWrite` on the
  stream when done writing, and let the side that reads last close the session.
- **`OpenStream` hangs.** 100 streams are already open. Call `Close` on every stream, on
  both sides, to make room.

## A stopped peer still looks connected

A program that crashes or loses its network can't say goodbye, and is noticed after
up to a minute. Close the endpoint or listener when your program stops, for example
on Ctrl+C, and the other side knows right away.

## "replaced by another connection using the same key"

Two running programs use the same key. The relay keeps only the newest, and the
other endpoint closes. Give each its own key.

## `verify` fails for my relay

| Message | Likely cause |
|---|---|
| `invalid URL` | The address must start with `https://`. |
| `not a silk relay` | The proxy answers, but doesn't pass WebSockets on, or points somewhere else. |
| `unsupported protocol version` | The relay and the library are too far apart. Update the older one. |
| A certificate or connection error | Check the domain, the certificate and the firewall. |

On the server, `curl http://127.0.0.1:7455/` shows whether the relay itself works.

## Something else

Background problems are logged with `slog`. Please
[open an issue](https://github.com/neozmmv/silk/issues) with those lines, the preset
you use and what you expected.
