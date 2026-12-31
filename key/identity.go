// Package key has the identities of peers: Ed25519 key pairs, and how they are
// saved to files.
//
// Others need a peer's public key to connect to it. It isn't secret, but whoever
// knows it can try to connect. Whoever has the secret key can impersonate the
// peer.
package key

import (
	"crypto/ed25519"
	"encoding/base32"
	"fmt"
	"strings"
)

var encoder = base32.StdEncoding.WithPadding(base32.NoPadding)

// PublicKey identifies a peer. It can be compared with == and used as a map key. Its text form is made by [PublicKey.String] and read by
// [ParsePublicKey].
type PublicKey [ed25519.PublicKeySize]byte

// Key is the identity of a peer: a secret key, from which the public one is
// derived. Whoever has it can impersonate the peer, so keep it out of logs,
// errors and command lines.
//
// The zero value is not a valid key. Get one from [Generate], [Load],
// [LoadOrGenerate] or [ParsePEM].
type Key struct {
	secret ed25519.PrivateKey
}

// Generate creates a new ED25519 pair.
func Generate() (Key, error) {
	_, sk, err := ed25519.GenerateKey(nil)
	if err != nil {
		return Key{}, err
	}
	return Key{secret: sk}, err
}

// SECRET KEY FUNCTIONS

// Public gets the public ED25519 key derived from the secret key.
func (k Key) Public() PublicKey {
	pk := PublicKey(k.secret.Public().(ed25519.PublicKey))
	return pk
}

// String redacts the secret key
func (k Key) String() string {
	return "Key(Redacted)"
}

// GoString redacts the secret key
func (k Key) GoString() string {
	return "Key(Redacted)"
}

// Sign signs a byte array with the private key.
func (k Key) Sign(msg []byte) []byte {
	sig := ed25519.Sign(k.secret, msg)
	return sig
}

// -----------------------------
// PUBLIC KEY FUNCTIONS

// Encoded gets the base32 encoded public key.
func (p PublicKey) Encoded() string {
	encoded := strings.ToLower(encoder.EncodeToString(p[:]))
	return encoded
}

// String returns the key as text, the same as [PublicKey.Encoded]: 52 lowercase
// letters and digits, which [ParsePublicKey] reads back.
func (p PublicKey) String() string {
	return p.Encoded()
}

// Verify reports whether sig is a valid signature of msg made by this key.
func (p PublicKey) Verify(msg []byte, sig []byte) bool {
	verified := ed25519.Verify(p[:], msg, sig)
	return verified
}

// ParsePublicKey receives the base32 encoded key and returns the PublicKey
func ParsePublicKey(s string) (PublicKey, error) {
	trimmed := strings.TrimSpace(s)
	uppercase := strings.ToUpper(trimmed)
	decoded, err := encoder.DecodeString(uppercase)
	if err != nil {
		return PublicKey{}, err
	}

	if len(decoded) != ed25519.PublicKeySize {
		return PublicKey{}, fmt.Errorf("decoded key does not match the ed25519 public key size")
	}

	return PublicKey(decoded), nil
}
