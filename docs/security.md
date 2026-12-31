# Security and privacy

## What silk protects

- **Content.** Data is encrypted between the two peers with TLS 1.3. Relays and
  networks in between can't read or change it.
- **Identity.** Both sides prove that they own their key. A wrong record, a
  malicious relay or a fake server can keep you from connecting, but can't
  impersonate the peer you dialed.

## What it leaves to you

- **Who may connect.** By default, anyone who knows a listener's key can connect to it.
  Knowing a key is not a permission: [choose who may](./guides#accept-only-known-peers)
  with `WithAuthorize`, in silk v0.3.0 or newer.
- **Sharing keys.** silk can't tell whether a key belongs to the person you think.
  Exchange keys in a way you trust.
- **Protecting the key file.** It isn't encrypted. There is no way to revoke a key:
  if one leaks, create a new one and tell your peers.
- **Protecting the key in your program.** Printing or logging a `Key`, or something
  that keeps one, doesn't show the secret. `MarshalPEM` returns it unencrypted, so
  don't log its result.

silk is young and has not been audited by independent security experts.

## Who can see what

| Who | What they can see |
|---|---|
| **The peer** | Your public key. With a direct connection or hole punching, your IP addresses. |
| **A relay** | IP addresses, who talks to whom, when and how much. Also the protocol name, such as `myapp/1`. Never the content. |
| **DHT nodes and pkarr servers** | A listener's key, its relays, and the IP address it publishes from. Also the IP address of whoever looks up a key. |
| **STUN servers** | Your IP address, but not who you want to talk to. By default they belong to Cloudflare and Google. |
| **The local network** | With mDNS, which key you are looking for. A listener's IP address, for those who ask for its exact key. |

A dialer shows its real key only to relays that it chose itself with `WithRelay` or
`RelayOnly`. Other relays, such as those in a peer's record, see a random one.

The relay program logs the keys that connect to it. Your reverse proxy probably
logs IP addresses.

## IP addresses

silk does **not** hide who you are on the network:

- With hole punching, peers tell each other their public and local IP addresses.
  **Anyone who can dial a listener can learn its IP address**, even if it closes the
  connection afterwards. Peers refused by `WithAuthorize` don't get this far.
- On the local network, mDNS tells a listener's IP address to whoever asks for its exact
  key. `WithAuthorize` doesn't change that.
- A listener chooses its relays, so whoever runs them sees the IP address of those
  who dial it.

To keep IP addresses from other peers, use `RelayOnly` with a relay you trust. It
never connects directly, publishes nothing, and asks no STUN server. The relay
itself still sees the addresses.

| Setup | Peers see your IP | Others that see it |
|---|---|---|
| `Default()` | yes | relays, DHT, pkarr, STUN |
| `LAN()` | yes | the local network |
| `DHTOnly()` | yes | relays, DHT, STUN |
| `RelayOnly(...)` | **no** | the relays |

If you need to be anonymous, silk is not the right tool.

## What a refused peer learns

`WithAuthorize` refuses a peer after it proves that it owns its key, and before hole
punching could tell it any IP address. The peer learns that it isn't authorized, but not
why. It can also tell that the listener is online, and which protocol names it accepts,
because a name that nobody listens for gives another error.

Anyone who dials, allowed or not, can see that the listener confirms connections, which
today means that it uses `WithAuthorize`. Relays can't see it.

Someone who only copied a public key learns nothing about who is allowed. Without the
secret key, the answer is the same for every key.

Refusing a peer only affects new connections. To end those already open, change your list
and then [disconnect the peer](./guides#revoke-access). It keeps what it already learned,
such as your IP address.

If your function is slow, for example because it asks a database, strangers can keep it
busy with keys they create, and others are then refused. Refuse unknown keys quickly.

## Reporting a problem

Please don't open a public issue for a security problem. Use
[private reporting on GitHub](https://github.com/neozmmv/silk/security/advisories/new).
