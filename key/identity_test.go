package key

import (
	"fmt"
	"strings"
	"testing"
)

// mustGenerate is a helper so each test doesn't repeat the error check.
func mustGenerate(t *testing.T) Key {
	t.Helper()
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestGenerate(t *testing.T) {
	k := mustGenerate(t)

	if k.Public() == (PublicKey{}) {
		t.Fatal("public key is all zeros")
	}

	// Two keys generated in a row must never be equal.
	if k.Public() == mustGenerate(t).Public() {
		t.Fatal("two generated keys are identical")
	}
}

func TestPublicKeyRoundTrip(t *testing.T) {
	pk := mustGenerate(t).Public()
	enc := pk.Encoded()
	t.Log(enc)

	// The parser must accept the original, uppercase, and padded with whitespace.
	inputs := []string{
		enc,
		strings.ToUpper(enc),
		"  " + enc + "\n",
	}

	for _, in := range inputs {
		dec, err := ParsePublicKey(in)
		if err != nil {
			t.Fatalf("parse %q: %v", in, err)
		}
		if dec != pk {
			t.Fatalf("parse %q: got a different key back", in)
		}
	}
}

func TestParsePublicKeyInvalid(t *testing.T) {
	valid := mustGenerate(t).Public().Encoded()

	cases := map[string]string{
		"empty":     "",
		"truncated": valid[:20],
		"bad chars": "!!!",
	}

	for name, in := range cases {
		if _, err := ParsePublicKey(in); err == nil {
			t.Errorf("%s: expected an error, got nil", name)
		}
	}
}

func TestSignVerify(t *testing.T) {
	msg := "sign message test..."
	sk, err := Generate()
	if err != nil {
		t.Fatal("error generating key")
	}
	pk := sk.Public()
	signature := sk.Sign([]byte(msg))
	ok := pk.Verify([]byte(msg), signature)
	if !ok {
		t.Fatal("signature verification failed")
	}

	fmt.Printf("SIGNATURE: %v\n", signature)
	fmt.Printf("VERIFIED : %v\n", ok)
}
