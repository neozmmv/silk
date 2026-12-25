# Getting started

If you have used `net.Dial` and `net.Listen`, you already know most of silk. The
difference is that you connect to a **public key** instead of an address.

One program **listens** and shows its key. The other **dials** that key. silk finds
the way between them.

## 1. Install it

In a Go module:

```sh
go get github.com/neozmmv/silk@latest
```

## 2. Say hello

This program waits for a message. Save it as `listen/main.go`:

<<< ../examples/hello/listen/main.go{go}

This one sends it. Save it as `dial/main.go`:

<<< ../examples/hello/dial/main.go{go}

Run the first one. It prints its key and waits:

```sh
go run ./listen
```

In another terminal, or on another computer in the same network, give that key to
the second one:

```sh
go run ./dial <key>
```

The first terminal shows `hello from silk!`.

### What just happened

| Line | What it does |
|---|---|
| `silk.Listen("hello/1")` | Waits for others. `"hello/1"` is a name you choose, and both sides must use the same one. |
| `ln.Key()` | The key that others dial, instead of an address. |
| `silk.Dial(ctx, peer, "hello/1")` | Finds the owner of the key and connects, encrypted. |
| `OpenStream`, `AcceptStream` | A stream is where data flows. A connection can have many. |
| `CloseWrite` | Says "that was everything", so the other side stops reading. |

## 3. Send a file

A file works like a string. Only the highlighted lines are different: they use another
protocol name, and copy a file instead of a piece of text.

**Receive**, in `receive/main.go`:

<<< ../examples/file/receive/main.go#main{3,9-11 go}

**Send**, in `send/main.go`:

<<< ../examples/file/send/main.go#main{4,6,7 go}

```sh
go run ./receive photo.jpg          # prints a key
go run ./send <key> photo.jpg       # on the other computer
```

Full programs: [receive](https://github.com/neozmmv/silk/blob/master/examples/file/receive/main.go)
and [send](https://github.com/neozmmv/silk/blob/master/examples/file/send/main.go). The
[file sharing guide](./guides#send-a-file) turns this into a small tool that serves many
people and never overwrites files.

## Coming from `net`?

A server that handles many callers looks the way you'd expect. This is the standard
library:

<<< ./snippets/snippets.go#net-listen{go}

And this is silk:

<<< ./snippets/snippets.go#silk-listen{go}

Both use the same function, which knows nothing about silk:

<<< ./snippets/snippets.go#greet{go}

## Everything that uses `net.Conn` works

Send JSON:

<<< ./snippets/snippets.go#json{go}

Or make HTTP requests to a peer:

<<< ./snippets/snippets.go#http{go}

## Before you use it for real

::: warning Across different networks you need a relay
Peers on the same network find each other by themselves. Others meet through a relay
first. silk comes with one for testing and development only, so
[host your own](./relay) and give it to the listener:

```go
ln, err := silk.Listen("hello/1", silk.WithRelay("https://relay.example.com"))
```

The dialer finds it by itself.
:::

- **Keep your key.** Without [`WithKey`](./guides#keep-the-same-key), the listener gets
  a new one on every run.
- **Check who is calling.** Anyone who knows the key can connect.
  [Accept only the peers you know](./guides#accept-only-known-peers) if that matters.
- **Write first.** The other side only notices a new stream once something is written
  to it.
- **Whoever reads last closes.** `Conn.Close` ends everything immediately, and data
  that hasn't arrived is lost. To say "no more data", use `CloseWrite` on the stream.

## Next

- [Guides](./guides): send a file, build a chat, share a port and more
- [How it works](./how-it-works): what happens inside `Dial`
- [API reference](https://pkg.go.dev/github.com/neozmmv/silk): every type and function
