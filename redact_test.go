package silk

import (
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/neozmmv/silk/internal/leaktest"
	"github.com/neozmmv/silk/key"
)

// fmt doesn't call the methods of values in unexported fields, so everything
// that keeps a Key depends on the Key itself having nothing to show.
func TestFormattingNeverShowsSecret(t *testing.T) {
	secret := leaktest.Key()
	der, err := x509.MarshalPKCS8PrivateKey(secret)
	if err != nil {
		t.Fatal(err)
	}
	k, err := key.ParsePEM(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := newCertificate(k)
	if err != nil {
		t.Fatal(err)
	}
	packets := newPacketConn(k, nil, nil, nil, nil)
	defer packets.cancel()

	for name, v := range map[string]any{
		// Not from Bind: formatting an endpoint that is running is a data race.
		"Endpoint":    &Endpoint{key: k, cert: cert, acceptCert: cert, packets: packets},
		"signer":      signer{k},
		"certificate": cert,
		"client TLS":  clientTLS(cert, k.Public(), testProtocol),
		"server TLS":  serverTLS(cert, nil),
		"packetConn":  packets,
		"link":        &link{key: k},
		"config":      &config{key: &k},
	} {
		t.Run(name, func(t *testing.T) {
			if leaks := leaktest.Find(secret, v); len(leaks) > 0 {
				t.Errorf("shows the secret key with %q", leaks)
			}
		})
	}
}
