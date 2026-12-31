# silk

Connections between peers identified by public key, for Go. Peers connect
directly when their networks allow it, and through a relay when they don't.
Work in progress: the API may still change.

**[Documentation](https://neozmmv.github.io/silk/)** ·
[API reference](https://pkg.go.dev/github.com/neozmmv/silk)

```sh
go get github.com/neozmmv/silk@latest
```

It works like `net.Listen` and `net.Dial`. One program waits for a message, and prints
the key that others can dial:

```go
package main

import (
	"fmt"
	"io"
	"log"

	"github.com/neozmmv/silk"
)

func main() {
	ln, err := silk.Listen("hello/1")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("my key:", ln.Key())

	conn, err := ln.Accept()
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	text, err := io.ReadAll(conn)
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
	"fmt"
	"log"
	"os"

	"github.com/neozmmv/silk"
)

func main() {
	conn, err := silk.Dial(os.Args[1], "hello/1")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	fmt.Fprint(conn, "hello from silk!")
}
```

`conn` is a `net.Conn` and `ln` is a `net.Listener`, so they work with `net/http` and
everything else that uses those.

Connections are QUIC, encrypted end to end: relays can't read them. Two things to
know before using silk:

- **The default relays are for testing and development only.** For real use,
  [host your own](https://neozmmv.github.io/silk/relay). It takes one container and your existing reverse
  proxy.
- **By default, anyone who knows a listener's key can connect to it and learn its IP
  address.** Use `WithAuthorize` to choose who may.
  See [Security and privacy](https://neozmmv.github.io/silk/security).

The [examples](examples) are complete programs: sending a file, a chat, a port
forwarder, a small mesh and an echo server.

Made by [neozmmv](https://github.com/neozmmv).

## License

Licensed under either the [Apache License 2.0](LICENSE-APACHE) or the
[MIT license](LICENSE-MIT), at your option.

Unless you say otherwise, any contribution you submit for inclusion in silk is
licensed under both, without additional terms.
