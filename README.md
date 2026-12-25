# silk

Connections between peers identified by public key, for Go. Peers connect
directly when their networks allow it, and through a relay when they don't.
Work in progress: the API may still change.

**[Documentation](https://neozmmv.github.io/silk/)** ·
[API reference](https://pkg.go.dev/github.com/neozmmv/silk)

```sh
go get github.com/neozmmv/silk@latest
```

```go
// Peer A keeps its key in a file and shares the public part.
k, err := key.LoadOrGenerate("silk.key")
ln, err := silk.Listen("myapp/1", silk.WithKey(k))
conn, err := ln.Accept(ctx)
stream, err := conn.AcceptStream(ctx)

// Peer B only needs A's public key.
conn, err := silk.Dial(ctx, peerKey, "myapp/1")
stream, err := conn.OpenStream(ctx) // a net.Conn
```

Connections are QUIC, encrypted end to end: relays can't read them. Two things to
know before using silk:

- **The default relays are for testing and development only.** For real use,
  [host your own](https://neozmmv.github.io/silk/relay). It takes one container and your existing reverse
  proxy.
- **Anyone who knows a listener's key can dial it, and can learn its IP address.**
  See [Security and privacy](https://neozmmv.github.io/silk/security).

The [examples](examples) are complete programs: sending a file, a chat, a port
forwarder, a small mesh and an echo server.

Made by [neozmmv](https://github.com/neozmmv).

## License

Licensed under either the [Apache License 2.0](LICENSE-APACHE) or the
[MIT license](LICENSE-MIT), at your option.

Unless you say otherwise, any contribution you submit for inclusion in silk is
licensed under both, without additional terms.
