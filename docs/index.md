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

These are the same two programs with TCP. Only the highlighted lines are different:

<div class="compare">
<div>

**The listener, with TCP**

<<< ./snippets/netlisten/main.go{7,11,15 go}

</div>
<div>

**The dialer, with TCP**

<<< ./snippets/netdial/main.go{6,11,17 go}

</div>
</div>

silk gives you a real `net.Conn` and a real `net.Listener`. Code you already have for
TCP works with them, and so do `io.Copy`, `encoding/json` and `net/http`.

| | `net` | `silk` |
|---|---|---|
| You connect to | an IP address and port | a public key |
| Behind a home router | you have to open a port | no open port, a relay helps |
| When the peer changes networks | its address changes | its key stays the same |
| Encryption | you add TLS and certificates | always on |
| Who is calling | an IP address | a key they proved they own |
| Conversations per connection | one | one, or [many](./guides#use-sessions-for-many-streams) if you want |

## Send a file

The same two programs as above. Only the highlighted lines are different:

<div class="compare">
<div>

**One computer receives**

<<< ../examples/file/receive/main.go{7,13,25-33 go}

</div>
<div>

**The other one sends**

<<< ../examples/file/send/main.go{4,12,18-25 go}

</div>
</div>

## Choose how peers connect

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

[Presets and options](./presets) explains each one.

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
