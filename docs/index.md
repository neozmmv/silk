---
layout: home
hero:
  name: silk
  text: Like net.Dial, but for public keys
  tagline: Connect two Go programs wherever they are. No IP addresses, no accounts, no ports to open.
  actions:
    - theme: brand
      text: Getting started
      link: /getting-started
    - theme: alt
      text: Technical description
      link: /technical
    - theme: alt
      text: GitHub
      link: https://github.com/neozmmv/silk
features:
  - title: Dial a key
    details: A peer keeps its key when it changes networks, so you never need to know its IP address.
    link: /getting-started
  - title: Direct when possible
    details: Peers connect straight through their routers. If that fails, a relay carries the traffic.
    link: /how-it-works
  - title: Encrypted end to end
    details: QUIC with TLS 1.3. Both sides prove they own their key, and relays can't read the data.
    link: /security
  - title: Relays you can host
    details: One small container behind your own reverse proxy keeps your peers reachable.
    link: /relay
---

## Say hello

Two complete programs. The first prints its key and waits for a message:

<div class="compare">
<div>

**One computer listens**

<<< ../examples/hello/listen/main.go{go}

</div>
<div>

**The other one dials its key**

<<< ../examples/hello/dial/main.go{go}

</div>
</div>

That's all there is to it. [Run them yourself](./getting-started) in a few minutes.

## If you know `net.Dial`, you know silk

Here is the program that dials again, next to one that uses TCP:

<div class="compare">
<div>

**Standard library**

<<< ./snippets/netdial/main.go{go}

</div>
<div>

**silk**

<<< ../examples/hello/dial/main.go{go}

</div>
</div>

There are two differences. You dial a key instead of an address, and you open a stream
on the connection, because it can have many. **A stream is a `net.Conn`**, so code you
already have for TCP works on it, and so do `io.Copy`, `encoding/json` and `net/http`.

| | `net` | `silk` |
|---|---|---|
| You connect to | an IP address and port | a public key |
| Behind a home router | you have to open a port | no open port, a relay helps |
| When the peer changes networks | its address changes | its key stays the same |
| Encryption | you add TLS and certificates | always on |
| Who is calling | an IP address | a key they proved they own |
| Conversations per connection | one | many streams |

## Send a file

The same two programs as above. Only the highlighted lines are different:

<div class="compare">
<div>

**One computer receives**

<<< ../examples/file/receive/main.go{8,16,31-39 go}

</div>
<div>

**The other one sends**

<<< ../examples/file/send/main.go{5,21,29-36 go}

</div>
</div>

## What you can build

- **[A file sharing tool](./guides#send-a-file)**, without uploading anything first
- **[Chat](./guides#build-a-chat)** between two terminals
- **[Share a port](./guides#share-a-port)**, to reach SSH or a web server at home
- **[A small mesh](./guides#build-a-small-mesh)**, where everyone is connected to
  everyone

Each one is a complete program that you can run and read.

## How it connects

<ConnectionDiagram />

The listener publishes a small signed note that says where it can be reached. The
dialer looks it up by key, connects, and both then try to find a direct path. Read
[how it works](./how-it-works) for an easy explanation, or the
[technical description](./technical) for protocols and formats.

## Who makes it

silk is an open source project by [**neozmmv**](https://github.com/neozmmv), released
under the MIT and Apache 2.0 licenses. It is young, and its API may still change.
[Ideas and bug reports](https://github.com/neozmmv/silk/issues) are welcome.
