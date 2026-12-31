package key

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/neozmmv/silk/internal/leaktest"
)

// savedByV020 is a key file written by silk v0.2.0. It has the first test key
// of RFC 8032, section 7.1, which is public and known by everyone. It is only
// for tests, and no secret was leaked here.
const savedByV020 = `-----BEGIN PRIVATE KEY-----
MC4CAQAwBQYDK2VwBCIEIJ1hsZ3v/VpguoRK9JLsLMREScVpezJpGXA7rAMcrn9g
-----END PRIVATE KEY-----
`

// testKey returns the key in savedByV020, the same as leaktest.Key.
func testKey(t *testing.T) Key {
	t.Helper()
	k, err := ParsePEM([]byte(savedByV020))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestFormattingNeverShowsSecret(t *testing.T) {
	k := testKey(t)
	type exported struct{ K Key }
	type unexported struct{ k Key }
	type pointer struct{ k *Key }
	type slice struct{ k []Key }
	type mapped struct{ k map[string]Key }
	type inter struct{ k any }
	type nested struct{ u unexported }

	for _, v := range []any{
		k, &k, []Key{k}, map[string]Key{"k": k},
		exported{k}, &exported{k},
		unexported{k}, &unexported{k},
		pointer{&k}, slice{[]Key{k}}, mapped{map[string]Key{"k": k}}, inter{k},
		nested{unexported{k}},
	} {
		t.Run(fmt.Sprintf("%T", v), func(t *testing.T) {
			if leaks := leaktest.Find(leaktest.Key(), v); len(leaks) > 0 {
				t.Errorf("shows the secret key with %q", leaks)
			}
		})
	}
}

func TestFormattingIsTheSameForEveryVerb(t *testing.T) {
	const want = "Key(Redacted)"
	k := testKey(t)
	for name, k := range map[string]Key{"key": k, "zero value": {}} {
		if got := k.String(); got != want {
			t.Errorf("%s: String: got %q, want %q", name, got, want)
		}
		if got := k.GoString(); got != want {
			t.Errorf("%s: GoString: got %q, want %q", name, got, want)
		}
		for _, verb := range leaktest.Verbs {
			if verb == "%p" {
				continue // fmt doesn't let types choose what it prints
			}
			if got := fmt.Sprintf(verb, k); got != want {
				t.Errorf("%s: %s: got %q, want %q", name, verb, got, want)
			}
		}
	}
}

// With ==, equal keys could seem different, or secrets be compared in a time that
// depends on them. So it must not compile.
func TestKeyIsNotComparable(t *testing.T) {
	if reflect.TypeFor[Key]().Comparable() {
		t.Fatal("Key can be compared with ==")
	}
}

func TestMarshalEmptyKey(t *testing.T) {
	if _, err := (Key{}).MarshalPEM(); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("got %v, want ErrEmptyKey", err)
	}
}

func TestFileFormatDidNotChange(t *testing.T) {
	k := testKey(t)
	block, _ := pem.Decode([]byte(savedByV020))
	want, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !leaktest.Key().Equal(want) {
		t.Fatal("the file doesn't have the test key")
	}
	if got := k.Public(); !bytes.Equal(got[:], leaktest.Key()[32:]) {
		t.Fatalf("got public key %v", got)
	}
	data, err := k.MarshalPEM()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != savedByV020 {
		t.Fatal("the key is saved differently than in v0.2.0")
	}
}
