# silk

Connections between peers identified by public key, for Go. Peers connect
directly when their networks allow it, and through a relay when they don't.
Work in progress: the API may still change.

**[Documentation](https://neozmmv.github.io/silk/)** ·
[API reference](https://pkg.go.dev/github.com/neozmmv/silk)

```sh
go get github.com/neozmmv/silk@latest
```

One program waits for a message, and prints the key that others can dial:

```go
package main

import (
	"context"
	"fmt"
	"io"
	"log"

	"github.com/neozmmv/silk"
)

func main() {
	ctx := context.Background()

	ln, err := silk.Listen("hello/1")
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	fmt.Println("my key:", ln.Key())

	conn, err := ln.Accept(ctx)
	if err != nil {
		log.Fatal(err)
	}
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		log.Fatal(err)
	}
	text, err := io.ReadAll(stream)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(text))
}
```

The other one sends it, knowing only that key:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/neozmmv/silk"
	"github.com/neozmmv/silk/key"
)

func main() {
	ctx := context.Background()

	// The key that the other program printed.
	peer, err := key.ParsePublicKey(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	conn, err := silk.Dial(ctx, peer, "hello/1")
	if err != nil {
		log.Fatal(err)
	}
	stream, err := conn.OpenStream(ctx)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Fprint(stream, "hello from silk!")
	stream.CloseWrite()     // that was everything
	<-conn.Context().Done() // wait until it was read
}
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
