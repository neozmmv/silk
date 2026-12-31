package key

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// pemType is the standard label for PKCS #8 private keys, so key files can
// also be read by tools like openssl.
const pemType = "PRIVATE KEY"

var (
	// ErrInvalidKey is returned when saved key data can't be parsed.
	ErrInvalidKey = errors.New("key: invalid secret key data")

	// ErrEmptyKey is returned when saving a Key that was never generated or
	// loaded.
	ErrEmptyKey = errors.New("key: empty key")
)

// MarshalPEM encodes the secret key as PKCS #8 PEM. The result is NOT
// encrypted: whoever has it can impersonate this identity.
func (k Key) MarshalPEM() ([]byte, error) {
	sk := k.private()
	if len(sk) != ed25519.PrivateKeySize {
		return nil, ErrEmptyKey
	}
	der, err := x509.MarshalPKCS8PrivateKey(sk)
	if err != nil {
		return nil, fmt.Errorf("key: marshal: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der}), nil
}

// ParsePEM decodes a secret key produced by MarshalPEM.
func ParsePEM(data []byte) (Key, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != pemType {
		return Key{}, fmt.Errorf("%w: no %q PEM block", ErrInvalidKey, pemType)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	sk, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return Key{}, fmt.Errorf("%w: not an ed25519 key", ErrInvalidKey)
	}
	return newKey(sk), nil
}

// Save writes the secret key to a new file that only the current user can
// read. It never overwrites: if path exists, the error matches fs.ErrExist,
// because replacing a key file would lose that identity forever.
func (k Key) Save(path string) error {
	data, err := k.MarshalPEM()
	if err != nil {
		return err
	}

	// O_EXCL makes "check it doesn't exist, then create it" a single step.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("key: save: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path) // we created it, so don't leave half a key behind
		return fmt.Errorf("key: save: %w", err)
	}
	return nil
}

// Load reads a secret key written by Save.
func Load(path string) (Key, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Key{}, fmt.Errorf("key: load: %w", err)
	}
	return ParsePEM(data)
}

// LoadOrGenerate loads the key at path, or creates and saves a new one if
// the file does not exist. It gives a program the same identity on every run.
//
// A file that exists but can't be parsed is an error and is left untouched.
func LoadOrGenerate(path string) (Key, error) {
	k, err := Load(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return k, err
	}
	k, err = Generate()
	if err != nil {
		return Key{}, err
	}
	if err := k.Save(path); err != nil {
		return Key{}, err
	}
	return k, nil
}
