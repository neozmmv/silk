package leaktest

import (
	"crypto/ed25519"
	"slices"
	"testing"
)

// A detector that misses something would look the same as a key that doesn't
// leak, so each format must find a key exposed on purpose.
func TestFindDetectsExposedKeys(t *testing.T) {
	secret := Key()
	want := append(slices.Clone(Verbs), "slog text", "slog json")

	type raw struct{ B []byte }
	type named struct{ K ed25519.PrivateKey }
	tests := map[string]any{
		"whole key": raw{secret},
		"only seed": raw{secret.Seed()},
		"key type":  named{secret},
	}
	for name, v := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Find(secret, v); !slices.Equal(got, want) {
				t.Errorf("found with %q\nwant %q", got, want)
			}
		})
	}
}

func TestFindIgnoresOtherValues(t *testing.T) {
	secret := Key()
	for _, v := range []any{nil, "Key(Redacted)", secret.Public(), make([]byte, 64)} {
		if got := Find(secret, v); len(got) > 0 {
			t.Errorf("found the key in %v with %q", v, got)
		}
	}
}
