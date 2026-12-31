// Package proto defines the messages exchanged between a peer and a relay
// over a WebSocket connection, and how each message becomes bytes.
//
// Every message ("frame") is sent as exactly one binary WebSocket message.
// WebSocket already keeps messages separate, so frames need no length
// prefix: the first byte says which frame it is, and the rest are its
// fields at fixed positions.
//
//	Frame            Type  Body
//	ServerChallenge  0x01  version(1) nonce(32)
//	ClientAuth       0x02  pubkey(32) signature(64)
//	ServerAuthOK     0x03  (empty)
//	SendPacket       0x04  dst(32) payload(rest)
//	RecvPacket       0x05  src(32) payload(rest)
//	PeerGone         0x06  pubkey(32)
//	Ping             0x07  data(8)
//	Pong             0x08  data(8)
package proto

import (
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/neozmmv/silk/key"
)

// Version is sent in every ServerChallenge. If the format ever changes,
// bumping it lets old clients notice they speak a different protocol.
const Version = 1

// Sizes of the fixed fields, so no magic numbers appear in the code below.
const (
	keySize       = ed25519.PublicKeySize // 32
	signatureSize = ed25519.SignatureSize // 64
	NonceSize     = 32
	PingDataSize  = 8

	// MaxPayloadSize caps the data carried by one packet frame. QUIC packets
	// are around 1500 bytes, so this leaves plenty of headroom while
	// stopping a peer from making the relay buffer huge messages.
	MaxPayloadSize = 64 * 1024

	// MaxFrameSize is the largest valid frame. The WebSocket read limit
	// should be set to this value.
	MaxFrameSize = 1 + keySize + MaxPayloadSize
)

// FrameType is the first byte of every frame.
type FrameType byte

// The type of each frame, as listed in the package comment.
const (
	TypeServerChallenge FrameType = 0x01
	TypeClientAuth      FrameType = 0x02
	TypeServerAuthOK    FrameType = 0x03
	TypeSendPacket      FrameType = 0x04
	TypeRecvPacket      FrameType = 0x05
	TypePeerGone        FrameType = 0x06
	TypePing            FrameType = 0x07
	TypePong            FrameType = 0x08
)

// Errors returned by Encode and Decode. They are variables so callers can check them
// with errors.Is instead of comparing message text.
var (
	// ErrEmptyFrame means there was not even a type byte.
	ErrEmptyFrame = errors.New("proto: empty frame")

	// ErrUnknownType means the first byte is not the type of any frame.
	ErrUnknownType = errors.New("proto: unknown frame type")

	// ErrBadLength means the frame is too short or too long for its type.
	ErrBadLength = errors.New("proto: bad frame length")

	// ErrPayloadTooLarge means the payload exceeds MaxPayloadSize.
	ErrPayloadTooLarge = errors.New("proto: payload too large")
)

// ---------------------------------------------------------------------------
// The frames
// ---------------------------------------------------------------------------

// Frame is implemented by every frame struct. It lets Encode accept any
// frame and Decode return any frame through a single type.
type Frame interface {
	// Type returns the first byte of the encoded frame.
	Type() FrameType
}

// ServerChallenge is the first thing the relay sends after the WebSocket
// upgrade. The nonce is random and new for every connection, so a recorded
// ClientAuth from the past is useless against a new challenge.
type ServerChallenge struct {
	// Version is the protocol version of the relay, see the constant Version.
	Version uint8

	// Nonce is what the peer must sign, see AuthMessage.
	Nonce [NonceSize]byte
}

// ClientAuth is the peer's answer: "I am Key, and here is the nonce signed
// with my secret key". The relay checks it with Key.Verify.
type ClientAuth struct {
	// Key is who the peer says it is.
	Key key.PublicKey

	// Signature is of AuthMessage, made with the secret key of Key.
	Signature [signatureSize]byte
}

// ServerAuthOK tells the peer it is registered and may send packets.
// It has no fields: the frame type alone carries the meaning.
type ServerAuthOK struct{}

// SendPacket asks the relay to deliver Payload to Dst. There is no source
// field on purpose: the relay fills in the source from the authenticated
// connection, so a peer cannot lie about who it is.
type SendPacket struct {
	// Dst is the peer that should receive Payload.
	Dst key.PublicKey

	// Payload is opaque to the relay, and has at most MaxPayloadSize bytes.
	Payload []byte
}

// RecvPacket delivers a Payload that came from Src. Only the relay sends
// this frame; a relay must reject it if a peer sends one.
type RecvPacket struct {
	// Src is the peer that sent Payload, as authenticated by the relay.
	Src key.PublicKey

	// Payload is what Src sent, unchanged.
	Payload []byte
}

// PeerGone tells the sender that Key is not connected to this relay.
type PeerGone struct {
	// Key is the Dst of the packet that was not delivered.
	Key key.PublicKey
}

// Ping asks the other side to answer with a Pong carrying the same Data,
// which proves the connection is alive and measures round-trip time.
type Ping struct {
	// Data is chosen by the sender, to recognize the answer.
	Data [PingDataSize]byte
}

// Pong answers a Ping, echoing its Data.
type Pong struct {
	// Data is the same as in the Ping.
	Data [PingDataSize]byte
}

// Each struct reports its own type. This is what makes them satisfy Frame.

// Type returns TypeServerChallenge.
func (ServerChallenge) Type() FrameType { return TypeServerChallenge }

// Type returns TypeClientAuth.
func (ClientAuth) Type() FrameType { return TypeClientAuth }

// Type returns TypeServerAuthOK.
func (ServerAuthOK) Type() FrameType { return TypeServerAuthOK }

// Type returns TypeSendPacket.
func (SendPacket) Type() FrameType { return TypeSendPacket }

// Type returns TypeRecvPacket.
func (RecvPacket) Type() FrameType { return TypeRecvPacket }

// Type returns TypePeerGone.
func (PeerGone) Type() FrameType { return TypePeerGone }

// Type returns TypePing.
func (Ping) Type() FrameType { return TypePing }

// Type returns TypePong.
func (Pong) Type() FrameType { return TypePong }

// ---------------------------------------------------------------------------
// Authentication helper
// ---------------------------------------------------------------------------

// authContext is prepended to the nonce before signing. It ties the
// signature to this exact purpose, so a signature made for relay auth can
// never be reused to "prove" something else signed with the same key.
const authContext = "silk relay auth v1\x00"

// AuthMessage returns the exact bytes a peer signs, and the relay
// verifies, for a given nonce. Both sides must call this same function.
func AuthMessage(nonce [NonceSize]byte) []byte {
	msg := make([]byte, 0, len(authContext)+NonceSize)
	msg = append(msg, authContext...)
	msg = append(msg, nonce[:]...)
	return msg
}

// ---------------------------------------------------------------------------
// Encoding: struct -> bytes
// ---------------------------------------------------------------------------

// Encode turns a frame into the bytes sent over the WebSocket. The layout
// is always: one type byte, then the fields in the order of the table at
// the top of this file.
func Encode(f Frame) ([]byte, error) {
	// A type switch: f is an interface, and each case runs with f already
	// converted to that concrete struct type.
	switch f := f.(type) {
	case ServerChallenge:
		b := []byte{byte(TypeServerChallenge), f.Version}
		b = append(b, f.Nonce[:]...)
		return b, nil

	case ClientAuth:
		b := []byte{byte(TypeClientAuth)}
		b = append(b, f.Key[:]...)
		b = append(b, f.Signature[:]...)
		return b, nil

	case ServerAuthOK:
		return []byte{byte(TypeServerAuthOK)}, nil

	case SendPacket:
		return encodePacket(TypeSendPacket, f.Dst, f.Payload)

	case RecvPacket:
		return encodePacket(TypeRecvPacket, f.Src, f.Payload)

	case PeerGone:
		b := []byte{byte(TypePeerGone)}
		b = append(b, f.Key[:]...)
		return b, nil

	case Ping:
		b := []byte{byte(TypePing)}
		b = append(b, f.Data[:]...)
		return b, nil

	case Pong:
		b := []byte{byte(TypePong)}
		b = append(b, f.Data[:]...)
		return b, nil

	default:
		return nil, fmt.Errorf("%w: %T", ErrUnknownType, f)
	}
}

// encodePacket is shared by SendPacket and RecvPacket, which have the same
// layout: type byte, a public key, then the payload.
func encodePacket(t FrameType, pk key.PublicKey, payload []byte) ([]byte, error) {
	if len(payload) > MaxPayloadSize {
		return nil, ErrPayloadTooLarge
	}
	// Allocate the exact size up front so append never has to grow it.
	b := make([]byte, 0, 1+keySize+len(payload))
	b = append(b, byte(t))
	b = append(b, pk[:]...)
	b = append(b, payload...)
	return b, nil
}

// ---------------------------------------------------------------------------
// Decoding: bytes -> struct
// ---------------------------------------------------------------------------

// Decode parses bytes received from the network into a frame.
//
// Everything that arrives from the network is untrusted, so Decode checks
// the exact length of every frame before reading any field. Without these
// checks, a short frame would make the slicing below panic and crash the
// relay.
//
// For SendPacket and RecvPacket, Payload points into b instead of being
// copied, so the relay can forward packets without extra allocations. If
// the caller reuses b afterwards, it must copy the payload first.
func Decode(b []byte) (Frame, error) {
	if len(b) == 0 {
		return nil, ErrEmptyFrame
	}

	// Split the type byte from the rest.
	t := FrameType(b[0])
	body := b[1:]

	switch t {
	case TypeServerChallenge:
		if len(body) != 1+NonceSize {
			return nil, lengthError(t, len(body))
		}
		var f ServerChallenge
		f.Version = body[0]
		copy(f.Nonce[:], body[1:])
		return f, nil

	case TypeClientAuth:
		if len(body) != keySize+signatureSize {
			return nil, lengthError(t, len(body))
		}
		var f ClientAuth
		copy(f.Key[:], body[:keySize])
		copy(f.Signature[:], body[keySize:])
		return f, nil

	case TypeServerAuthOK:
		if len(body) != 0 {
			return nil, lengthError(t, len(body))
		}
		return ServerAuthOK{}, nil

	case TypeSendPacket, TypeRecvPacket:
		// The payload can have any length, but the key must be complete.
		if len(body) < keySize {
			return nil, lengthError(t, len(body))
		}
		payload := body[keySize:]
		if len(payload) > MaxPayloadSize {
			return nil, ErrPayloadTooLarge
		}
		var pk key.PublicKey
		copy(pk[:], body[:keySize])
		if t == TypeSendPacket {
			return SendPacket{Dst: pk, Payload: payload}, nil
		}
		return RecvPacket{Src: pk, Payload: payload}, nil

	case TypePeerGone:
		if len(body) != keySize {
			return nil, lengthError(t, len(body))
		}
		var f PeerGone
		copy(f.Key[:], body)
		return f, nil

	case TypePing, TypePong:
		if len(body) != PingDataSize {
			return nil, lengthError(t, len(body))
		}
		var data [PingDataSize]byte
		copy(data[:], body)
		if t == TypePing {
			return Ping{Data: data}, nil
		}
		return Pong{Data: data}, nil

	default:
		return nil, fmt.Errorf("%w: 0x%02x", ErrUnknownType, byte(t))
	}
}

// lengthError builds a descriptive error that still matches ErrBadLength
// with errors.Is, thanks to the %w verb.
func lengthError(t FrameType, got int) error {
	return fmt.Errorf("%w: frame type 0x%02x has a %d-byte body", ErrBadLength, byte(t), got)
}
