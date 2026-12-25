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
| `silk.Listen("hello/1")` | Waits for others. `"hello/1"` is a name you choose, like a port number. Both sides must use the same one. |
| `ln.Key()` | The key that others dial, instead of an address. |
| `silk.Dial(key, "hello/1")` | Finds the owner of the key and connects, encrypted. |
| `conn.Close()` | Waits until the other side has read everything, then ends the connection. |

## 3. Send a file

A file works like a string. Only the highlighted lines are different.

This receives the file. Save it as `receive/main.go`:

<<< ../examples/file/receive/main.go{7,13,25-33 go}

This sends it. Save it as `send/main.go`:

<<< ../examples/file/send/main.go{4,12,18-25 go}

```sh
go run ./receive photo.jpg          # prints a key
go run ./send <key> photo.jpg       # on the other computer
```

The
[file sharing guide](./guides#send-a-file) turns this into a small tool that serves many
people and never overwrites files.

## 4. Choose how peers connect

Without any options, silk looks for peers everywhere and works across networks. A
**preset** changes that with one word:

```go
ln, err := silk.Listen("myapp/1", silk.LAN())        // one side
conn, err := silk.Dial(peerKey, "myapp/1", silk.LAN()) // the other side
```

| Preset | Use it when |
|---|---|
| `Default()` | You want it to work anywhere. |
| `LAN()` | Everything is on one network, maybe without internet. |
| `DHTOnly()` | You don't want to depend on particular servers to find peers. |
| `RelayOnly(urls...)` | Peers should never see each other's IP address. |
| `Minimal()` | You want to choose every part yourself. |

Use the same preset on both sides. [Presets and options](./presets) explains each one, and
what else you can change.

## It works with `net/http`

`silk.Listen` returns a `net.Listener`, so Go's web server runs on it. This one shares
the current folder with anyone who has the key, without opening a port:

<<< ./snippets/webserver/main.go{go}

And this is a client. It opens one [endpoint](./guides#use-one-endpoint) and uses it
for every request:

<<< ./snippets/webclient/main.go{go}

The same goes for everything else that takes a `net.Conn`, such as JSON:

<<< ./snippets/snippets.go#json{go}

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
- **Always close connections.** `Close` makes sure that everything arrived. If your
  program exits without it, the last data may be lost.

## Next

- [Guides](./guides): send a file, build a chat, share a port and more
- [How it works](./how-it-works): what happens inside `Dial`
- [API reference](https://pkg.go.dev/github.com/neozmmv/silk): every type and function
