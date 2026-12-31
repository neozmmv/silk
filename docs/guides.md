# Guides

Short answers to common needs, and complete programs to run, read and change. The
programs use `@master`, so they are always the ones shown here.

## Send a file

This sends a file straight to another computer, without uploading it anywhere first.
For the shortest possible version, see [Getting started](./getting-started#_3-send-a-file).

```sh
go install github.com/neozmmv/silk/examples/silksend@master

# On your computer
silksend send photo.jpg

# On the other one, with the key that was printed
silksend get <key> photo.jpg
```

Between different networks, tell the sender to use your relay:
`silksend -relay https://relay.example.com send photo.jpg`.

**The sender** listens, and copies the file to whoever connects:

<<< ../examples/silksend/main.go#send{go}

**The receiver** dials, and copies from the connection to a file. The size comes first,
so an incomplete file is never mistaken for a complete one:

<<< ../examples/silksend/main.go#get{go}

Anyone who has the key can get the file while the program runs. The key is new every
time, so give it only to the person the file is for. For more control,
[accept only known peers](#accept-only-known-peers).

[Full program](https://github.com/neozmmv/silk/blob/master/examples/silksend/main.go)

## Keep the same key

<<< ./snippets/snippets.go#key{go}

`LoadOrGenerate` creates the file on the first run, readable only by you. Treat it
like a password: **whoever has the file can pretend to be this peer**. Add it to
`.gitignore`, and don't use one key in two programs that run at the same time.

## Accept only known peers

Anyone who knows a listener's key can connect to it, unless you say who may:

<<< ./snippets/snippets.go#allow{go}

Others are refused before `Accept` returns them, and before hole punching could tell
them your IP address. To decide in another way, such as by protocol, use your own
function:

<<< ./snippets/snippets.go#authorize{go}

- It runs for every incoming connection, after the other side has proved that the key is
  its own.
- It can run more than once for a single `Dial`, and at the same time, so it must be safe
  for that. If it is slow, only the connection it is deciding about waits. Up to 64 can
  run at once, and more connections are refused.
- The error stays on your side. The other peer's `Dial` waits for the decision and only
  gets `ErrUnauthorized`.
- Refusing a peer later doesn't end the connections it already has. To do that,
  [revoke access](#revoke-access).

::: info Needs v0.3.0
`WithAuthorize`, `AllowKeys` and `ErrUnauthorized` need silk v0.3.0 or newer. The dialer
can use an older version and is refused all the same, but its `Dial` usually works, and
the connection fails when used, with a generic error.
:::

After accepting, `conn.RemoteAddr()` is the other side's key, which can't be faked.

## Revoke access

The list of `AllowKeys` can't change. To add and remove peers while the program runs, keep
your own:

<<< ./snippets/snippets.go#friends{go}

<<< ./snippets/snippets.go#revocable{go}

`Disconnect` ends every connection with that peer, and dials to it in progress:

- **Change the list first.** `Disconnect` doesn't block the peer. In the opposite order, it
  could connect again in between.
- **Data may be lost.** What was already written may never arrive.
- **The other side gets `ErrUnauthorized`,** even if you still allow it.

It doesn't stop your own program from dialing that peer again either, and `WithAuthorize`
isn't asked about connections that you dial. If your program reconnects by itself, as
[the mesh](#build-a-small-mesh) does, it must look at the list too:

<<< ./snippets/snippets.go#reconnect{go}

`Disconnect` is a method of an endpoint, so use `silk.Bind` instead of `silk.Listen`. It
needs silk v0.3.0 or newer.

## Use one endpoint

`silk.Dial` and `silk.Listen` are shortcuts that create an endpoint each. A program
that opens many connections, or both dials and listens, should create a single one:

<<< ./snippets/snippets.go#endpoint{go}

It takes the same [presets and options](./presets).

## Handle errors

<<< ./snippets/snippets.go#errors{go}

`Dial` gives up after 30 seconds. For another limit, or to cancel it, use
`DialContext`:

<<< ./snippets/snippets.go#timeout{go}

After `Dial`, check for `ErrUnauthorized` before `net.ErrClosed`. If the other side ends
the connection because this peer isn't allowed, the error matches both, and it could look
like a normal end.

`Close` can fail too. It waits until the other side has read everything, and returns an
error if that doesn't happen. Check it when it matters that the data arrived.

## Use sessions for many streams

Every `Dial` finds the peer and connects again. If you need many conversations with the
same peer, open a **session** once, and as many streams on it as you like. They are cheap,
start immediately and don't slow each other down.

<<< ./snippets/snippets.go#session-dial{go}

The other side:

<<< ./snippets/snippets.go#session-listen{go}

This is the lower level that normal connections are made of, so you take care of more:

- **Both sides must use sessions.** `DialSession` doesn't reach a normal `Listen`.
- **Write first.** The other side only notices a new stream once something is written to
  it.
- **Whoever reads last closes.** `Session.Close` doesn't wait, and data that wasn't read
  yet is lost. To say "no more data" on a stream, use `CloseWrite`.
- **Writing isn't proof.** `DialSession` doesn't wait for the other side to authorize this
  peer, and writing can work before the refusal arrives. If you only write, finish with
  `CloseWrite` and read an answer before you close. After a refusal, streams and sessions
  return `ErrUnauthorized`.

[Share a port](#share-a-port) is a complete example.

## Build a chat

One side listens and accepts a single connection:

<<< ../examples/chat/main.go#listen{go}

The other one dials:

<<< ../examples/chat/main.go#dial{go}

From there both sides are the same:

<<< ../examples/chat/main.go#chat{go}

Try it:

```sh
go run github.com/neozmmv/silk/examples/chat@master
go run github.com/neozmmv/silk/examples/chat@master <key>
```

[Full program](https://github.com/neozmmv/silk/blob/master/examples/chat/main.go)

## Share a port

This makes a TCP port of one computer available on another, without opening
anything on the router. For example, to reach SSH at home from anywhere:

```sh
go install github.com/neozmmv/silk/examples/forward@master

# On both computers: print this computer's key
forward id

# At home, allowing only the laptop
forward -relay https://relay.example.com share 127.0.0.1:22 <laptop key>

# On the laptop
forward connect <home key> 127.0.0.1:2222
ssh -p 2222 you@127.0.0.1
```

A browser or SSH client may open many connections, so this uses a
[session](#use-sessions-for-many-streams). The sharing side only
[accepts the keys it was given](#accept-only-known-peers), and connects each stream to the
port. Others are refused before hole punching could tell them its IP address:

<<< ../examples/forward/main.go#share{go}

The other side accepts normal TCP connections and gives each its own stream. It
keeps one session for all of them. If its key isn't allowed, it finds out when the first
connection uses the session, and prints the key to add:

<<< ../examples/forward/main.go#connect{go}

[Full program](https://github.com/neozmmv/silk/blob/master/examples/forward/main.go)

## Build a small mesh

silk connects pairs of peers. A group where everyone is connected to everyone
needs three decisions, which are up to your program:

- **Who belongs to it.** Here, each peer has a list of the members' keys, and refuses
  everyone else.
- **Who dials.** If both sides did, there would be two connections. Here, the peer
  with the smaller key dials.
- **What to do when a connection is lost.** Here, the one that dialed tries again. It waits
  longer if it was refused, since someone has to change the other list first.

<<< ../examples/mesh/main.go#run{go}

<<< ../examples/mesh/main.go#mesh{go}

Everyone must list everyone else. If a peer isn't listed by another, only the one that
dials, with the smaller key, sees an error. The one with the larger key just waits.

Messages aren't passed on by other members, so two that can't reach each other
don't hear each other. Connecting everyone to everyone suits small groups, since
the number of connections grows quickly.

[Full program](https://github.com/neozmmv/silk/blob/master/examples/mesh/main.go)
