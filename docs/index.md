---
layout: home
hero:
  name: silk
  text: Connect Go programs by public key
  tagline: No addresses, no accounts, no open ports. Connections are direct when the network allows it, and go through a relay when it doesn't.
  actions:
    - theme: brand
      text: Getting started
      link: /getting-started
    - theme: alt
      text: API reference
      link: https://pkg.go.dev/github.com/neozmmv/silk
features:
  - title: Dial a key
    details: A peer keeps its key when it changes networks, so you never need to know its IP address.
  - title: Found without a central server
    details: Peers find each other on the local network, in the BitTorrent DHT and through pkarr servers.
  - title: Encrypted end to end
    details: Connections are QUIC with TLS 1.3. Both sides prove they own their key, and relays can't read the data.
  - title: Relays you can host
    details: One small container behind your own reverse proxy keeps your peers reachable.
---
