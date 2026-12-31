# Presets and options

A **preset** chooses how peers are found and reached. **Options** then change
single things. Presets go first, because they replace what came before them.

Give them to `silk.Listen`, `silk.Dial` or `silk.Bind`, after the other arguments. Use
the same preset on both sides, so that they look for each other in the same places.

## Which preset?

| Preset | Use it when |
|---|---|
| `Default()` | You want it to work anywhere. |
| `LAN()` | Everything is on one network, maybe without internet. |
| `DHTOnly()` | You don't want to depend on particular servers to find peers. |
| `RelayOnly(urls...)` | Peers should never see each other's IP address. |
| `Minimal()` | You want to choose every part yourself. |

What each one turns on:

| Preset | mDNS | DHT | pkarr | Hole punching | Relay |
|---|---|---|---|---|---|
| `Default()` | yes | yes | yes | yes | development ones |
| `LAN()` | yes | – | – | – | – |
| `DHTOnly()` | – | yes | – | yes | add yours to listen |
| `RelayOnly()` | – | – | – | – | the given ones |
| `Minimal()` | – | – | – | – | add yours |

`Default()` is used if you don't give one.

### Default

::: warning Set your own relay for real use
A listener that doesn't choose a relay uses `silk.DefaultRelays`, currently
`https://silk1.neozmmv.dev`. It is meant **for testing and development only**. It
has limits, and may be slow, change or stop at any time.
:::

<<< ./snippets/snippets.go#default{go}

Programs that only dial don't need a relay. They use the listener's.

### LAN

Peers find each other and connect without any server. Nothing leaves the local network.

<<< ./snippets/snippets.go#lan{go}

### DHTOnly

Peers are found only through the BitTorrent DHT, which takes a few seconds. The listener
needs a relay, so that others can reach it.

<<< ./snippets/snippets.go#dhtonly{go}

### RelayOnly

All traffic goes through your relays, so peers never learn each other's IP address.
Nothing is published, so both sides must have at least one relay in common.

<<< ./snippets/snippets.go#relayonly{go}

### Minimal

Starts with nothing, and you add what you want.

<<< ./snippets/snippets.go#minimal{go}

Without `WithRelay` or a lookup, `Bind` returns `ErrNoRelay`.

## Options

Options go after the preset, or alone to change the default.

| Option | What it does |
|---|---|
| `WithKey(k)` | Sets the peer's identity. The default is a new random key. |
| `WithRelay(urls...)` | Sets your relays, up to four, https only. Dialers try them in order. |
| `WithLookup(lookups...)` | Adds ways of finding peers: `silk.MDNS()`, `silk.DHT()`, `silk.Pkarr(servers...)` or your own. |
| `WithHolePunching(on)` | Turns the search for direct paths on or off. Both peers need it on. |
| `WithSTUN(servers...)` | Replaces the servers that tell a peer its public address. |
| `WithAuthorize(f)` | Decides who may connect. Use `silk.AllowKeys(keys...)` for a list of peers. By default, anyone who knows the key. Needs v0.3.0. |
| `WithRootCAs(pool)` | Trusts a private certificate authority for relays. |
| `WithLogger(l)` | Sets where background problems are logged. The default is `slog.Default()`. |

`WithRelay` checks that each address really is a silk relay. `Bind` returns as
soon as one works, and fails if none does.

::: tip Hiding IP addresses
`WithHolePunching(false)` isn't enough with `Default()`, which still connects
directly on the local network. Use `RelayOnly`. See
[Security and privacy](./security#ip-addresses).
:::

The [API reference](https://pkg.go.dev/github.com/neozmmv/silk#Option) has the
details of each one.
