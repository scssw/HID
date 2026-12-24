package relay

import (
	"context"
	"net/netip"
)

// tunHub is stubbed out in sing-box builds (TUN server mode is not used).
type tunHub struct{}

func (*tunHub) run(context.Context) error                                   { return nil }
func (*tunHub) register(netip.Addr, any, func([]byte))                      {}
func (*tunHub) reclaim(netip.Addr, any, func([]byte))                       {}
func (*tunHub) unregister(netip.Addr, any)                                  {}
func (*tunHub) fromClient(any, []byte, bool, func(string, ...any)) error    { return nil }
func (*tunHub) holds(netip.Addr) bool                                       { return false }
func alsoCarried(context.Context, *tunHub, Config)                          {}

func (s *Server) registerHub(*serverSession, []byte)            {}
func (s *Server) route(*serverSession, netip.Addr)              {}
func (s *Server) holds(*serverSession, []netip.Prefix, bool)    {}
func (s *Server) deliverTo(*serverSession) func([]byte)         { return func([]byte) {} }
func retake(said, held, word []netip.Addr, six bool) ([]netip.Addr, []netip.Addr, []netip.Addr) {
	return said, held, nil
}

// hasAddr reports whether list already holds ip.
func hasAddr(list []netip.Addr, ip netip.Addr) bool {
	for _, a := range list {
		if a == ip {
			return true
		}
	}
	return false
}

// innerIPs extracts the source and destination IP of an IPv4 or IPv6 packet.
func innerIPs(pkt []byte) (src, dst netip.Addr, ok bool) {
	if len(pkt) < 1 {
		return netip.Addr{}, netip.Addr{}, false
	}
	switch pkt[0] >> 4 {
	case 4:
		if len(pkt) < 20 {
			return netip.Addr{}, netip.Addr{}, false
		}
		ihl := int(pkt[0]&0x0f) * 4
		total := int(pkt[2])<<8 | int(pkt[3])
		if ihl < 20 || ihl > len(pkt) || total < ihl || total != len(pkt) {
			return netip.Addr{}, netip.Addr{}, false
		}
		return netip.AddrFrom4([4]byte{pkt[12], pkt[13], pkt[14], pkt[15]}),
			netip.AddrFrom4([4]byte{pkt[16], pkt[17], pkt[18], pkt[19]}), true
	case 6:
		if len(pkt) < 40 {
			return netip.Addr{}, netip.Addr{}, false
		}
		payloadLen := int(pkt[4])<<8 | int(pkt[5])
		if 40+payloadLen != len(pkt) {
			return netip.Addr{}, netip.Addr{}, false
		}
		var s, d [16]byte
		copy(s[:], pkt[8:24])
		copy(d[:], pkt[24:40])
		return netip.AddrFrom16(s), netip.AddrFrom16(d), true
	}
	return netip.Addr{}, netip.Addr{}, false
}
