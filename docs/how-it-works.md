# How it works

A peer is identified by a public key, not by an address. silk's job is to turn
that key into the best working connection.

<ConnectionDiagram />

## Keys

Each peer has an Ed25519 key pair. The public key is what others dial, written as
52 letters and digits. When two peers connect, each proves that it owns its key.
So wherever an address came from, you can't end up talking to someone else.

## What happens, step by step

This is the `Default()` preset. [Others](./presets) leave some steps out.

**The listener starts**

1. It starts answering local network searches for its key.
2. In the background, it connects to its relays and stays connected.
3. It signs a small record saying which relays it uses, and publishes it to the
   DHT and to pkarr servers. It repeats this every hour, because the DHT forgets
   records after about two.

**The dialer connects**

4. It asks the local network, the DHT and the pkarr servers at the same time.
5. If the peer is on the **same network**, it connects directly.
6. Otherwise it reaches the peer through one of the relays in the record. The
   connection is ready to use at this point.
7. In the background, both try to open a direct path. If that works, the
   connection moves to it without interruption.

## Finding peers

| Way | Reach | Speed | Depends on |
|---|---|---|---|
| mDNS | Local network | Almost immediate | Nothing |
| [pkarr](https://pkarr.org) servers | Internet | Usually under a second | Public web servers, or your own |
| BitTorrent DHT | Internet | A few seconds | No particular server |

The DHT and pkarr hold the same signed record. Whoever stores it can't change it.
It contains relay addresses, never IP addresses.

## Relays

A relay introduces peers that are on different networks, and forwards their
traffic while there is no direct path. It passes on encrypted packets that it
can't read.

Only listeners choose relays. They can use up to four, and stay reachable while
any of them works. If a relay fails:

- direct connections continue,
- connections going through it survive if it comes back within a minute, and
  otherwise have to be dialed again.

## Direct connections

Home and office routers block unexpected traffic from the internet. To get past
them, silk uses **hole punching**:

1. Each peer asks a public STUN server which address the internet sees.
2. They tell each other their addresses, through the encrypted connection.
3. Both send at the same moment. Each router takes the other side's packets for
   answers and lets them in.

This doesn't work everywhere. Some routers, common in companies and mobile
networks, use a different port for every destination. Then traffic stays on the
relay, and silk tries again now and then. If a direct path stops working, the
connection returns to the relay after about five seconds.

`conn.Direct()` tells which one is in use right now.

## Closing

With TCP, the operating system still delivers what you wrote after your program ends.
silk is part of your program, so nobody would. That's why `Close` waits until the other
side has read everything. It gives up if the other side reads nothing for 10 seconds,
and then returns an error.

## Streams

Connections use [QUIC](https://quicwg.org), which can carry many independent streams at
once. `Dial` and `Listen` use one and hide the rest. If your program needs more, it can
open a [session](./guides#use-sessions-for-many-streams).

A peer that disappears without closing, for example because of a crash or a lost
network, is noticed after up to a minute.

The [technical description](./technical) has the protocols, formats and numbers.
