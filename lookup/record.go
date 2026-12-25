package lookup

import (
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/neozmmv/silk/key"
)

const (
	// recordLabel is the DNS name, under the peer's key, of silk's record.
	recordLabel = "_silk"
	relayPrefix = "relay="

	// recordTTL is how long resolvers may cache a record, in seconds.
	recordTTL = 300

	signatureSize = 64
	timestampSize = 8

	// maxPacketSize keeps the bencoded value within the DHT's 1000 bytes.
	maxPacketSize = 996

	// maxTXTSize is the longest a single DNS TXT string can be.
	maxTXTSize = 255
)

var errInvalidRecord = errors.New("lookup: invalid record")

// zbase32 is the encoding pkarr uses for public keys. silk's own text form
// of a key is ordinary base32.
var zbase32 = base32.NewEncoding("ybndrfg8ejkmcpqxot1uwisza345h769").WithPadding(base32.NoPadding)

func pkarrName(pk key.PublicKey) string { return zbase32.EncodeToString(pk[:]) }

// record is a signed pkarr packet: a DNS message with a timestamp, which
// also tells newer records from older ones.
type record struct {
	signature [signatureSize]byte
	timestamp int64 // Unix microseconds
	packet    []byte
}

// signable returns the exact bytes the signature covers. This is the format
// of the DHT's mutable items (BEP 44).
func signable(timestamp int64, packet []byte) []byte {
	b := fmt.Appendf(nil, "3:seqi%de1:v%d:", timestamp, len(packet))
	return append(b, packet...)
}

// newRecord signs info. The timestamp is the current time, unless the last
// one published was later than that.
func newRecord(k key.Key, info Info, last int64) (record, error) {
	packet, err := encodePacket(k.Public(), info)
	if err != nil {
		return record{}, err
	}
	r := record{timestamp: max(time.Now().UnixMicro(), last+1), packet: packet}
	copy(r.signature[:], k.Sign(signable(r.timestamp, packet)))
	return r, nil
}

// open checks the signature and returns what the record says.
func (r record) open(pk key.PublicKey) (Info, error) {
	if !pk.Verify(signable(r.timestamp, r.packet), r.signature[:]) {
		return Info{}, fmt.Errorf("%w: bad signature", errInvalidRecord)
	}
	return decodePacket(pk, r.packet)
}

// marshal returns the form used by pkarr's HTTP relays.
func (r record) marshal() []byte {
	b := make([]byte, 0, signatureSize+timestampSize+len(r.packet))
	b = append(b, r.signature[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(r.timestamp))
	return append(b, r.packet...)
}

func unmarshalRecord(b []byte) (record, error) {
	if len(b) < signatureSize+timestampSize {
		return record{}, fmt.Errorf("%w: too short", errInvalidRecord)
	}
	var r record
	copy(r.signature[:], b)
	r.timestamp = int64(binary.BigEndian.Uint64(b[signatureSize:]))
	r.packet = b[signatureSize+timestampSize:]
	return r, nil
}

func recordName(pk key.PublicKey) (dnsmessage.Name, error) {
	return dnsmessage.NewName(recordLabel + "." + pkarrName(pk) + ".")
}

func encodePacket(pk key.PublicKey, info Info) ([]byte, error) {
	if len(info.Relays) == 0 || len(info.Relays) > MaxRelays {
		return nil, fmt.Errorf("lookup: a record needs 1 to %d relays", MaxRelays)
	}
	var txt []string
	for _, url := range info.Relays {
		if url == "" || len(relayPrefix+url) > maxTXTSize {
			return nil, fmt.Errorf("lookup: relay URL must have 1 to %d bytes", maxTXTSize-len(relayPrefix))
		}
		txt = append(txt, relayPrefix+url)
	}
	name, err := recordName(pk)
	if err != nil {
		return nil, err
	}
	msg := dnsmessage.Message{
		Header: dnsmessage.Header{Response: true, Authoritative: true},
		Answers: []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: name, Class: dnsmessage.ClassINET, TTL: recordTTL},
			Body:   &dnsmessage.TXTResource{TXT: txt},
		}},
	}
	packet, err := msg.Pack()
	if err != nil {
		return nil, fmt.Errorf("lookup: encode record: %w", err)
	}
	if len(packet) > maxPacketSize {
		return nil, errors.New("lookup: record too large")
	}
	return packet, nil
}

// decodePacket returns ErrNotFound for valid packets without a silk record,
// since a key may also be used with other pkarr applications.
func decodePacket(pk key.PublicKey, packet []byte) (Info, error) {
	var msg dnsmessage.Message
	if err := msg.Unpack(packet); err != nil {
		return Info{}, fmt.Errorf("%w: %v", errInvalidRecord, err)
	}
	want, err := recordName(pk)
	if err != nil {
		return Info{}, err
	}
	var info Info
	for _, answer := range msg.Answers {
		txt, ok := answer.Body.(*dnsmessage.TXTResource)
		if !ok || !strings.EqualFold(answer.Header.Name.String(), want.String()) {
			continue
		}
		for _, s := range txt.TXT {
			info.addRelay(s)
		}
	}
	if len(info.Relays) == 0 {
		return Info{}, ErrNotFound
	}
	return info, nil
}

// addRelay adds the relay in a TXT string, if there is one, and reports
// whether there was. Extra relays are ignored: a peer must not be able to
// make others connect to a long list of servers.
func (i *Info) addRelay(txt string) bool {
	url, ok := strings.CutPrefix(txt, relayPrefix)
	if ok && url != "" && len(i.Relays) < MaxRelays {
		i.Relays = append(i.Relays, url)
	}
	return ok
}
