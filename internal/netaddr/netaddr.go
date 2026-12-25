// Package netaddr lists this machine's network addresses.
package netaddr

import (
	"net"
	"net/netip"
)

// Local returns the addresses that other machines might reach this one at,
// IPv4 first.
func Local() []netip.Addr {
	var v4, v6 []netip.Addr
	for _, ifi := range UpInterfaces() {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := prefix.Addr().Unmap()
			switch {
			case ip.IsLoopback() || ip.Is6() && ip.IsLinkLocalUnicast():
				// Loopback is another machine for anyone else, and IPv6
				// link-local addresses need a zone only they would know.
			case ip.Is4():
				v4 = append(v4, ip)
			default:
				v6 = append(v6, ip)
			}
		}
	}
	return append(v4, v6...)
}

// UpInterfaces returns the network interfaces that are in use.
func UpInterfaces() []net.Interface {
	all, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var up []net.Interface
	for _, ifi := range all {
		if ifi.Flags&net.FlagUp != 0 {
			up = append(up, ifi)
		}
	}
	return up
}
