# Technical description

What silk does on the network, for those who want the details.
[How it works](./how-it-works) is the easy version. Numbers here are those of the
current version, and may change while silk is at `v0.x`.

## Overview

| Layer | What silk uses |
|---|---|
| Identity | Ed25519 key pairs |
| Encryption and authentication | TLS 1.3, both sides with certificates |
| Transport | [QUIC](https://www.rfc-editor.org/rfc/rfc9000), through [quic-go](https://github.com/quic-go/quic-go) |
| Finding peers | mDNS, the BitTorrent DHT ([BEP 44](https://www.bittorrent.org/beps/bep_0044.html)) and [pkarr](https://pkarr.org) |
| Getting through routers | Hole punching with [STUN](https://www.rfc-editor.org/rfc/rfc8489) |
| Fallback | Relays, over WebSocket and https |

QUIC doesn't know how its packets travel. silk gives it something that looks like a
UDP socket whose addresses are public keys, and decides for each packet whether it
goes through a relay or directly. That's why a connection can change paths without
interruption.

## Identity

A public key has 32 bytes, written as 52 characters of lowercase base32 without
padding. Secret keys are saved as PKCS #8 PEM, not encrypted, in files that only
their owner can read.

Each endpoint makes a self-signed certificate that only serves to carry its key.
There are no certificate authorities. During the TLS handshake each side proves that
it has the secret key, and the dialer stops unless the other key is exactly the one
it dialed. A key of all zeros is never accepted, because anyone can sign for it.

Once the handshake is over and the peer has proved its key, the listener calls the function
given to `WithAuthorize`, with that key and the protocol without the `conn:` prefix. Only
if it accepts does the connection go to `Accept` and start hole punching. Otherwise it is
closed with code 4. This doesn't happen inside the handshake because TLS would call the
function before checking the peer's signature, and the error would tell anyone which keys
are allowed.

The protocol name, such as `myapp/1`, is the TLS ALPN value. It has 1 to 250 bytes. Normal
connections put `conn:` before it and [sessions](./guides#use-sessions-for-many-streams)
use it as it is, so the two never connect to each other by mistake.

## Records

A listener publishes a small signed note, the **record**, that says which relays it uses.
It goes to the DHT and to pkarr servers.

::: info It looks like DNS, but it isn't in the DNS
The record is written in the format of a DNS message, because that's what
[pkarr](https://pkarr.org) uses. silk doesn't publish anything in the public DNS. No
domain or DNS provider is involved, and normal DNS servers don't know these records.
:::

Inside are TXT entries with the name `_silk.<key>`, one for each relay:

```txt
relay=https://relay.example.com/relay
```

Here the key is written in z-base-32, as pkarr requires. The record is signed with the
listener's key together with a timestamp in microseconds, which also tells newer records
from older ones. In the DHT it is stored as a mutable item, and pkarr servers hold the same
bytes.

- Up to 4 relays, and no IP addresses.
- Published again every hour, or a minute after a failure.
- Not published until one of the relays works.

On the local network, listeners answer mDNS questions for
`<key>._silk._udp.local` over IPv4 multicast. The answer goes only to whoever asked,
and does contain addresses. Listeners never announce themselves.

## Dialing

`Dial` asks all lookups at once and starts trying as soon as the first answers:

1. Addresses from the local network are tried directly, 100 ms apart.
2. Relays are tried one after another, starting 250 ms later to give direct
   connections a head start. The next one starts after a second, or immediately if
   one fails.
3. The first connection that completes wins. The others are closed.

A direct attempt may take 5 seconds, and one through a relay 10.

## The relay protocol

Peers connect to `/relay` with a WebSocket. Each binary message is one frame: a type,
followed by its fields.

| Frame | Type | Content |
|---|---|---|
| ServerChallenge | `0x01` | version (1), nonce (32) |
| ClientAuth | `0x02` | public key (32), signature (64) |
| ServerAuthOK | `0x03` | |
| SendPacket | `0x04` | destination key (32), payload |
| RecvPacket | `0x05` | source key (32), payload |
| PeerGone | `0x06` | public key (32) |
| Ping | `0x07` | data (8) |
| Pong | `0x08` | data (8) |

The peer signs `silk relay auth v1`, a zero byte and the nonce. The relay fills in the
source key itself, so a peer can't send in someone else's name.

A relay keeps no data. For each peer it queues up to 1024 frames or 1 MiB, and drops
what doesn't fit, as any network does under load. QUIC sends it again. If a key connects
twice, the newer connection replaces the older one.

An endpoint uses its real key only on relays it chose itself. On those it finds in
other peers' records it uses a random one. Otherwise, such a relay could pass its login
on to the endpoint's own relay and take its place there. The peers' real keys are proven
by TLS, whichever way the packets travel.

## Hole punching

Once two peers are connected through a relay:

1. Each asks its STUN servers for its public IPv4 address, using the same UDP socket
   that will carry the data.
2. They exchange up to 12 addresses, public and local, on a QUIC stream that
   applications don't see.
3. For 5 seconds, both send small probes to all of the other's addresses every 200 ms.
4. When a probe is answered, packets move to that path. A faster one replaces it later
   if its round trip is at least 30% shorter.

A probe has 33 bytes: a fixed prefix, a type, a random ID that the peer was told through
the encrypted connection, and a random number that the answer must repeat. Strangers don't
know the ID, so they get no answer.

If no path is found, silk tries again after 15 seconds, then waits twice as long each
time, up to 5 minutes. A path in use is probed every 2 seconds. After 5 seconds without
an answer, packets go through the relay again.

## Connections

| Limit | Value |
|---|---|
| Keepalive | every 15 seconds |
| Considered lost after | 1 minute of silence |
| Open streams | 100 for each side of a session |
| Waiting for `Accept` | 128 connections or 64 sessions for each listener, more are refused |
| Waiting for `WithAuthorize` | 64 connections for each endpoint, more are refused |

A connection that is refused for now, because of these limits or a listener that closed,
ends with code 1. Code 4 means that the peer isn't authorized, or that the other side called
`Disconnect`.

`Disconnect` finds the connections by the key that TLS proved, whichever side dialed and
whatever path they use. They are registered before `WithAuthorize` is asked, so one that is
still being decided is ended too, and a later approval has no effect. A dial that hasn't
completed its handshake is given up without telling the other side, which has no connection
to close yet.

### Normal connections

A `Conn` is a QUIC connection with two streams, both opened by the dialer. The first
carries the data. On the second, each side reports how many bytes its program has read,
as an 8-byte number, at most every 100 ms. The highest possible number means that it
won't read any more.

A dialer can write as soon as its side of the handshake ends, before the listener has
decided anything. So a listener that may refuse connections **confirms** each one: it
sends a first report, with the number 0, once it has decided and without waiting for
`Accept`. `Dial` waits for that report, which takes one more round trip. The first answer
to a request arrives after 3 round trips instead of 2.

Closing with code 3 also confirms the connection. A listener that accepts and closes at
once, without sending anything, only does that after deciding, and closing can discard the
first report before the dialer reads it. `Dial` then works, and reading gives the end of the
data.

Listeners before v0.3.0 never send this first report, so `Dial` must know when to wait. A
listener that confirms says so in the certificate that it accepts connections with, using
an extension:

| Field | Value |
|---|---|
| Identifier | `2.25.648036801` |
| Critical | no, so that older versions ignore it |
| Value | ASN.1 `NULL` |

- It means "this listener confirms every connection", and nothing about why. Today only
  listeners with `WithAuthorize` do it, but others could later.
- The dialer reads it only after the handshake has proved who the listener is. Relays
  can't see it, because TLS 1.3 encrypts certificates.
- A listener that promises and never confirms only makes `Dial` wait until its time limit.
- It is about normal connections. Sessions have no reports, and `DialSession` doesn't wait.

The identifier is in `2.25`, where anyone can make a number without registering it. Those
numbers should be 128-bit UUIDs, but Go refuses a certificate if a number in an identifier
has more than 31 bits, and older versions of silk couldn't connect anymore. So the number
is the first 32 bits, without the highest, of the SHA-256 of
`silk: this listener confirms every connection`.

`Close` ends the first stream and waits until the reported number matches what was
written, or for 10 seconds without progress. Then it closes the QUIC connection, with
code 3 if everything arrived. The other side takes that as the end of the data, and any
other code as an error.

## What it doesn't do yet

- **Datagrams.** Streams are reliable and ordered. There is no way to send packets that
  may be lost, which games, calls and VPNs prefer.
- **Opening router ports** with UPnP, NAT-PMP or PCP.
- **Groups.** Connections are between two peers. Anything larger is
  [up to your program](./guides#build-a-small-mesh).
- **Other languages.** There is only this Go library.
