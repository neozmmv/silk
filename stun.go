package silk

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"net/netip"
)

// STUN (RFC 8489) is how a computer behind a router learns its public
// address: it asks a server "where did this packet come from?". Only that one
// question is implemented here.

const (
	stunBindingRequest   = 0x0001
	stunBindingResponse  = 0x0101
	stunXORMappedAddress = 0x0020
	stunMagicCookie      = 0x2112A442
	stunHeaderSize       = 20
)

type stunID [12]byte

func newSTUNRequest() (stunID, []byte) {
	var id stunID
	rand.Read(id[:])
	b := make([]byte, 0, stunHeaderSize)
	b = binary.BigEndian.AppendUint16(b, stunBindingRequest)
	b = binary.BigEndian.AppendUint16(b, 0) // no attributes
	b = binary.BigEndian.AppendUint32(b, stunMagicCookie)
	return id, append(b, id[:]...)
}

// parseSTUNResponse returns the address in a successful answer.
func parseSTUNResponse(b []byte) (stunID, netip.AddrPort, bool) {
	var id stunID
	if len(b) < stunHeaderSize ||
		binary.BigEndian.Uint16(b) != stunBindingResponse ||
		binary.BigEndian.Uint32(b[4:]) != stunMagicCookie {
		return id, netip.AddrPort{}, false
	}
	copy(id[:], b[8:])
	mask := bytes.Clone(b[4:stunHeaderSize]) // cookie and ID hide the address
	attrs := b[stunHeaderSize:]
	if n := int(binary.BigEndian.Uint16(b[2:])); n < len(attrs) {
		attrs = attrs[:n]
	}
	for len(attrs) >= 4 {
		typ, size := binary.BigEndian.Uint16(attrs), int(binary.BigEndian.Uint16(attrs[2:]))
		attrs = attrs[4:]
		if size > len(attrs) {
			break
		}
		value := attrs[:size]
		if typ == stunXORMappedAddress && (size == 8 || size == 20) {
			ip := bytes.Clone(value[4:])
			for i := range ip {
				ip[i] ^= mask[i]
			}
			addr, _ := netip.AddrFromSlice(ip)
			port := binary.BigEndian.Uint16(value[2:]) ^ (stunMagicCookie >> 16)
			return id, netip.AddrPortFrom(addr.Unmap(), port), true
		}
		attrs = attrs[min(len(attrs), (size+3)&^3):] // padded to 4 bytes
	}
	return id, netip.AddrPort{}, false
}
