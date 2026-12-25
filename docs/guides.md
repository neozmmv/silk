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

**The sender** listens, and copies the file to whoever connects. Copying to a peer is
the same `io.Copy` as for anything else:

<<< ../examples/silksend/main.go#send{go}

**The receiver** dials, and copies from the stream to a file. It ends when the sender
calls `CloseWrite`. If the connection is lost before that, `io.Copy` returns an error,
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

Anyone who knows a listener's key can connect to it. `RemoteKey` tells who it is,
and can't be faked:

<<< ./snippets/snippets.go#allow{go}

## Use one endpoint

`silk.Dial` and `silk.Listen` are shortcuts that create an endpoint each. A program
that opens many connections, or both dials and listens, should create a single one:

<<< ./snippets/snippets.go#endpoint{go}

## Handle errors

<<< ./snippets/snippets.go#errors{go}

Always give `Dial` a time limit. After a connection ends, errors match
`net.ErrClosed`:

<<< ./snippets/snippets.go#closed{go}

## Build a chat

One side listens and accepts a single connection:

<<< ../examples/chat/main.go#listen{go}

The other dials and writes first, so that the listener notices the stream:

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

The sharing side checks who is calling, then connects each stream to the port:

<<< ../examples/forward/main.go#share{go}

The other side accepts normal TCP connections and gives each its own stream. It
keeps one silk connection for all of them:

<<< ../examples/forward/main.go#connect{go}

[Full program](https://github.com/neozmmv/silk/blob/master/examples/forward/main.go)

## Build a small mesh

silk connects pairs of peers. A group where everyone is connected to everyone
needs three decisions, which are up to your program:

- **Who belongs to it.** Here, each peer has a list of the members' keys.
- **Who dials.** If both sides did, there would be two connections. Here, the peer
  with the smaller key dials.
- **What to do when a connection is lost.** Here, the one that dialed tries again.

<<< ../examples/mesh/main.go#run{go}

<<< ../examples/mesh/main.go#mesh{go}

Messages aren't passed on by other members, so two that can't reach each other
don't hear each other. Connecting everyone to everyone suits small groups, since
the number of connections grows quickly.

[Full program](https://github.com/neozmmv/silk/blob/master/examples/mesh/main.go)
