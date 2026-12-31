// Package leaktest finds secret keys in formatted output. Only tests use it.
package leaktest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
)

// Key returns the first test key of RFC 8032, section 7.1. It is public and
// known by everyone, so it must never be used outside of tests. A fixed key
// makes the results always the same.
func Key() ed25519.PrivateKey {
	seed, err := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	if err != nil {
		panic(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

// Verbs are the formats that [Find] tries. %T isn't here because it only prints
// the type.
var Verbs = []string{
	"%v", "%+v", "%#v",
	"%s", "%q", "%+q",
	"%d", "%b", "%#b", "%o", "%#o", "%O",
	"%x", "%X", "%#x", "%#X", "% x", "% X", "%# x", "%# X",
	"%c", "%U", "%t", "%e", "%p", "%z",
}

// Find formats v with each of [Verbs] and with slog, as text and as JSON. It
// returns the ones whose output has secret, or only its seed.
func Find(secret ed25519.PrivateKey, v any) []string {
	forms := encodings(secret)
	var found []string
	check := func(name, output string) {
		for _, form := range forms {
			if strings.Contains(output, form) {
				found = append(found, name)
				return
			}
		}
	}
	for _, verb := range Verbs {
		check(verb, fmt.Sprintf(verb, v))
	}
	var text, json bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("test", "value", v)
	check("slog text", text.String())
	slog.New(slog.NewJSONHandler(&json, nil)).Info("test", "value", v)
	check("slog json", json.String())
	return found
}

// encodings returns the ways that fmt and JSON can write the key. All are
// searched for in every output, because fmt changes to %v for verbs that don't
// suit a type.
func encodings(secret ed25519.PrivateKey) []string {
	seed := secret.Seed()
	// JSON writes bytes in base64, in groups of 3. Leaving out the last 2 bytes
	// makes this the same no matter what comes after the seed.
	forms := []string{base64.StdEncoding.EncodeToString(seed[:30])}
	for _, b := range [][]byte{secret, seed} {
		for _, verb := range Verbs {
			if verb == "%p" {
				continue // the address of b, not its contents
			}
			forms = append(forms, unwrap(fmt.Sprintf(verb, b)))
		}
	}
	return forms
}

// unwrap removes what fmt puts around bytes. The seed is followed by more bytes
// in a whole key, and named types have another name before the brace.
func unwrap(s string) string {
	for _, around := range [][2]string{{"[]byte{", "}"}, {"[", "]"}, {`"`, `"`}} {
		if strings.HasPrefix(s, around[0]) && strings.HasSuffix(s, around[1]) {
			return s[len(around[0]) : len(s)-len(around[1])]
		}
	}
	return s
}
