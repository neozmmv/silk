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

## 2. Listen

<<< ./snippets/snippets.go#silk-listen{go}

- `"greet/1"` is a name you choose for what your program speaks. Both sides must
  use the same one.
- `ln.Key()` is what the other side needs. It looks like
  `jnqxx3qofcz5f6pu7jqzpmh3pzjnlpecwvfq4odrubc2ir5v4n7q`. It isn't secret, so you
  can send it in a message.
- A connection carries **streams**, and each stream is a `net.Conn`. This one is
  handled by a normal function that knows nothing about silk:

<<< ./snippets/snippets.go#greet{go}

## 3. Dial

Turn the text into a key:

<<< ./snippets/snippets.go#parse{go}

Then connect and talk:

<<< ./snippets/snippets.go#silk-dial{go}

That's all. Encryption, finding the peer and getting through routers happen inside
`Dial`.

## Everything that uses `net.Conn` works

Send JSON:

<<< ./snippets/snippets.go#json{go}

Or make HTTP requests to a peer:

<<< ./snippets/snippets.go#http{go}

## Try it without writing code

This sends a file from one computer to another. On the first one:

```sh
go run github.com/neozmmv/silk/examples/silksend@master send photo.jpg
```

It prints a key. On the second one, in the same network:

```sh
go run github.com/neozmmv/silk/examples/silksend@master get <key> photo.jpg
```

The whole program is [explained in the guides](./guides#send-a-file).

## Before you use it for real

::: warning Across different networks you need a relay
Peers on the same network find each other by themselves. Others meet through a relay
first. silk comes with one for testing and development only, so
[host your own](./relay) and give it to the listener:

```go
ln, err := silk.Listen("greet/1", silk.WithRelay("https://relay.example.com"))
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
