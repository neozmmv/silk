package silk

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"time"

	"github.com/neozmmv/silk/key"
)

// Both peers prove who they are with TLS. Each presents a certificate that
// is only a container for its public key: nothing in it is trusted except
// that key, and the TLS handshake proves the peer has the matching secret. A
// listener's may also say something about itself, see confirmsOID.

// noProtocol is offered when nothing is listening, because an empty list
// would make TLS accept every protocol instead of none.
const noProtocol = "silk/none"

// confirmsOID identifies a certificate extension that means: this listener
// confirms every Conn it accepts, by sending a first report. Dial waits for it
// only then, since listeners before v0.3.0 never send one. See openConn.
//
// 2.25 is for numbers that anyone can make without registering them. They should
// be 128-bit UUIDs, but Go refuses certificates with a number over 31 bits in an
// identifier, and older versions of silk couldn't connect anymore. So this one
// has the first 32 bits, without the highest, of the SHA-256 of "silk: this
// listener confirms every connection". It must never change.
var confirmsOID = asn1.ObjectIdentifier{2, 25, 648036801}

// signer lets crypto/tls and crypto/x509 sign with a silk key.
type signer struct{ key key.Key }

func (s signer) Public() crypto.PublicKey {
	pk := s.key.Public()
	return ed25519.PublicKey(pk[:])
}

func (s signer) Sign(_ io.Reader, msg []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts.HashFunc() != crypto.Hash(0) {
		return nil, errors.New("silk: ed25519 signs whole messages, not hashes")
	}
	return s.key.Sign(msg), nil
}

// newCertificate makes a certificate for k. Older versions of silk ignore
// extensions, as long as they aren't critical.
func newCertificate(k key.Key, extensions ...pkix.Extension) (tls.Certificate, error) {
	s := signer{k}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		// Nobody checks these dates: the key is the identity.
		NotBefore:       time.Unix(0, 0),
		NotAfter:        time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
		ExtraExtensions: extensions,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, s.Public(), s)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("silk: create certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: s}, nil
}

// confirmsConns reports whether the other side said that it confirms every Conn.
// It must only be used after the handshake: before, nothing proves that the
// certificate comes from the owner of the key.
func confirmsConns(state tls.ConnectionState) bool {
	return len(state.PeerCertificates) > 0 &&
		slices.ContainsFunc(state.PeerCertificates[0].Extensions, func(e pkix.Extension) bool {
			return e.Id.Equal(confirmsOID)
		})
}

// remoteKey returns the public key the other side proved it owns.
//
// It refuses the zero key, which proves nothing: it is a weak point of the
// curve, for which anyone can make signatures without a secret. A program that
// ignored an error could be expecting that key by mistake.
func remoteKey(state tls.ConnectionState) (key.PublicKey, error) {
	if len(state.PeerCertificates) == 0 {
		return key.PublicKey{}, errors.New("silk: peer sent no certificate")
	}
	pk, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok || len(pk) != ed25519.PublicKeySize {
		return key.PublicKey{}, errors.New("silk: peer's key is not ed25519")
	}
	if key.PublicKey(pk) == (key.PublicKey{}) {
		return key.PublicKey{}, errors.New("silk: peer's key is all zeros")
	}
	return key.PublicKey(pk), nil
}

// clientTLS only completes a handshake with the owner of peer.
func clientTLS(cert tls.Certificate, peer key.PublicKey, protocol string) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{protocol},
		ServerName:   "silk",
		// This turns off certificate authorities and host names, which mean
		// nothing here. VerifyConnection below does the real check.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			got, err := remoteKey(state)
			if err != nil {
				return err
			}
			if got != peer {
				return fmt.Errorf("silk: peer has key %v, want %v", got, peer)
			}
			return nil
		},
	}
}

// serverTLS accepts any peer that proves it owns some key. protocols is
// called for every connection, since listeners come and go.
//
// TLS calls VerifyConnection before checking the peer's signature. So it must
// not decide who may connect: whoever only copied a public key would learn, from
// the error, if that key is allowed. Endpoint.deliver decides it later.
func serverTLS(cert tls.Certificate, protocols func() []string) *tls.Config {
	base := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{noProtocol},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyConnection: func(state tls.ConnectionState) error {
			if _, err := remoteKey(state); err != nil {
				return err
			}
			// Offered only so that the list is never empty. No silk peer
			// asks for it, but others could.
			if state.NegotiatedProtocol == noProtocol {
				return errors.New("silk: peer asked for a reserved protocol")
			}
			return nil
		},
	}
	outer := base.Clone()
	outer.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		c := base.Clone()
		c.NextProtos = append(c.NextProtos, protocols()...)
		return c, nil
	}
	return outer
}
