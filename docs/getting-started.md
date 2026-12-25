# Getting started

silk connects two Go programs that know each other by public key. One
**listens**, and the other **dials** its key.

::: warning Work in progress
silk is at `v0.x`: the API may still change between versions.
:::

## Try it

With Go installed, start a listener on one computer:

```sh
go run github.com/neozmmv/silk/examples/echo@latest listen
```

It prints its key. On another computer in the same network, or in another
terminal, dial that key:

```sh
go run github.com/neozmmv/silk/examples/echo@latest dial <key> "hello"
```

You get `hello` back. On different networks this needs a relay, so give the
listener [one of your own](./relay): `listen https://relay.example.com`. The
dialer finds it by itself, some seconds after the listener starts.

## Add it to your project

```sh
go get github.com/neozmmv/silk@latest
```

### Listen

<<< ../examples/echo/main.go#listen{go}

- `protocol` names what your program speaks, such as `"myapp/1"`. Both sides
  must use the same name. Change it when you make an incompatible change.
- `WithKey` keeps the same public key between runs. Without it, every run gets a
  new one.
- **Anyone who knows the key can connect.** Check `conn.RemoteKey()` if only some
  peers should. [See how](./guides#accept-only-known-peers).

Each connection carries streams. This sends back whatever arrives on the first
one:

<<< ../examples/echo/main.go#handle{go}

### Dial

<<< ../examples/echo/main.go#dial{go}

A stream is a normal `net.Conn`, so it works with `io.Copy`, `bufio`,
`encoding/json` and most Go libraries.

## Three rules worth knowing

1. **Write first.** The other side only notices a new stream once something is
   written to it.
2. **Whoever reads last closes.** `Conn.Close` ends everything immediately, and
   data that hasn't arrived yet is lost. To say "no more data" on a stream, use
   `CloseWrite`.
3. **Use one endpoint for many connections.** `silk.Dial` and `silk.Listen` each
   create their own. If your program does more than one of these, use
   [`silk.Bind`](./guides#use-one-endpoint).

## Next

- [How it works](./how-it-works): what happens between `Dial` and the first byte
- [Presets and options](./presets): choose how peers are found
- [Host a relay](./relay): needed for real use across networks
- [API reference](https://pkg.go.dev/github.com/neozmmv/silk): every type and function
