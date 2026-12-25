package key

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "silk.key")
	k := mustGenerate(t)
	if err := k.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("permissions: got %o, want 600", perm)
		}
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Public() != k.Public() {
		t.Fatal("loaded key has a different public key")
	}
	msg := []byte("hello")
	if !k.Public().Verify(msg, loaded.Sign(msg)) {
		t.Fatal("signature by the loaded key does not verify")
	}
}

func TestSaveNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "silk.key")
	first := mustGenerate(t)
	if err := first.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := mustGenerate(t).Save(path); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("got %v, want fs.ErrExist", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Public() != first.Public() {
		t.Fatal("the original key was replaced")
	}
}

func TestSaveEmptyKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "silk.key")
	if err := (Key{}).Save(path); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("got %v, want ErrEmptyKey", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a file was created for an empty key")
	}
}

func TestLoadOrGenerate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "silk.key")
	first, err := LoadOrGenerate(path)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	second, err := LoadOrGenerate(path)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if first.Public() != second.Public() {
		t.Fatal("identity changed between runs")
	}
}

func TestLoadOrGenerateKeepsCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "silk.key")
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrGenerate(path); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("got %v, want ErrInvalidKey", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "damaged" {
		t.Fatal("the damaged file was modified")
	}
}

func TestParsePEMInvalid(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string][]byte{
		"empty":              nil,
		"not PEM":            []byte("hello"),
		"wrong label":        pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
		"bad contents":       pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: []byte("x")}),
		"not an ed25519 key": pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der}),
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := ParsePEM(data); !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("got %v, want ErrInvalidKey", err)
			}
		})
	}
}
