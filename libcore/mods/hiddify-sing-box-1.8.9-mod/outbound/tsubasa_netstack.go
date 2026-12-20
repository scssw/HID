//go:build with_gvisor

package outbound

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/link/channel"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv6"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	M "github.com/sagernet/sing/common/metadata"
)

const tsubasaNICID tcpip.NICID = 1

// tsubasaGvisorOriginator is a userspace gVisor IP stack that originates TCP/UDP
// connections as raw IP packets over a tsubasa tunnel. It acts as a fallback when
// the tsubasa exit server does not advertise native streams/datagrams or when
// transport=tcp is used.
type tsubasaGvisorOriginator struct {
	stack    *stack.Stack
	ep       *channel.Endpoint
	out      func([]byte) error
	resolver *net.Resolver
	dnsAddr  tcpip.FullAddress
}

func newTsubasaOriginator(mtu uint32, local, dnsResolver netip.Addr, out func([]byte) error) (tsubasaOriginator, error) {
	if mtu < 576 || mtu > 65535 {
		mtu = 1380
	}
	if !local.Is4() || local.IsUnspecified() || local.IsMulticast() {
		return nil, errors.New("tsubasa netstack: local address must be a usable IPv4 unicast address")
	}
	if dnsResolver.IsValid() && !dnsResolver.Is4() {
		return nil, errors.New("tsubasa netstack: DNS resolver must be IPv4")
	}
	if out == nil {
		return nil, errors.New("tsubasa netstack: packet output callback is required")
	}

	s := stack.New(stack.Options{
		NetworkProtocols: []stack.NetworkProtocolFactory{
			ipv4.NewProtocol, ipv6.NewProtocol,
		},
		TransportProtocols: []stack.TransportProtocolFactory{
			tcp.NewProtocol, udp.NewProtocol,
		},
	})
	ep := channel.New(512, mtu, "")
	keep := false
	defer func() {
		if !keep {
			ep.Close()
			s.Close()
		}
	}()

	if err := s.CreateNIC(tsubasaNICID, ep); err != nil {
		return nil, fmt.Errorf("tsubasa netstack: create NIC: %s", err.String())
	}
	la := local.As4()
	if err := s.AddProtocolAddress(tsubasaNICID, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFromSlice(la[:]).WithPrefix(),
	}, stack.AddressProperties{}); err != nil {
		return nil, fmt.Errorf("tsubasa netstack: add address: %s", err.String())
	}
	s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: tsubasaNICID},
		{Destination: header.IPv6EmptySubnet, NIC: tsubasaNICID},
	})

	o := &tsubasaGvisorOriginator{stack: s, ep: ep, out: out}
	if dnsResolver.Is4() {
		da := dnsResolver.As4()
		o.dnsAddr = tcpip.FullAddress{NIC: tsubasaNICID, Addr: tcpip.AddrFromSlice(da[:]), Port: 53}
		o.resolver = &net.Resolver{PreferGo: true, Dial: o.dialDNS}
	}
	keep = true
	return o, nil
}

func (o *tsubasaGvisorOriginator) Inject(pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	var proto tcpip.NetworkProtocolNumber
	switch pkt[0] >> 4 {
	case 4:
		proto = header.IPv4ProtocolNumber
	case 6:
		proto = header.IPv6ProtocolNumber
	default:
		return
	}
	pkb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(pkt)})
	o.ep.InjectInbound(proto, pkb)
	pkb.DecRef()
}

func (o *tsubasaGvisorOriginator) Run(ctx context.Context) {
	for {
		pkb := o.ep.ReadContext(ctx)
		if pkb == nil {
			return
		}
		b := pkb.ToBuffer()
		_ = o.out(b.Flatten())
		b.Release()
		pkb.DecRef()
	}
}

func (o *tsubasaGvisorOriginator) Close() {
	o.ep.Close()
	o.stack.Close()
}

func (o *tsubasaGvisorOriginator) resolveIPv4(ctx context.Context, host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return ip4, nil
		}
		return nil, errors.New("tsubasa netstack: IPv6 target not supported in packet fallback mode")
	}
	if o.resolver == nil {
		return nil, errors.New("tsubasa netstack: no resolver for domain target")
	}
	ips, err := o.resolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return nil, fmt.Errorf("tsubasa netstack: resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, errors.New("tsubasa netstack: resolve " + host + ": no A record")
	}
	ip4 := ips[0].To4()
	if ip4 == nil {
		return nil, errors.New("tsubasa netstack: resolve " + host + ": no IPv4 address")
	}
	return ip4, nil
}

func (o *tsubasaGvisorOriginator) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	isUDP := network == "udp" || network == "udp4"
	if network != "tcp" && network != "tcp4" && !isUDP {
		return nil, errors.New("tsubasa netstack: unsupported target network " + network)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 0xFFFF {
		return nil, errors.New("tsubasa netstack: invalid target port")
	}
	if host == "" {
		return nil, errors.New("tsubasa netstack: target host is empty")
	}
	ip4, err := o.resolveIPv4(ctx, host)
	if err != nil {
		return nil, err
	}
	full := tcpip.FullAddress{NIC: tsubasaNICID, Addr: tcpip.AddrFromSlice(ip4), Port: uint16(port)}
	if isUDP {
		return gonet.DialUDP(o.stack, nil, &full, ipv4.ProtocolNumber)
	}
	return gonet.DialContextTCP(ctx, o.stack, full, ipv4.ProtocolNumber)
}

func (o *tsubasaGvisorOriginator) ListenPacket(ctx context.Context, _ M.Socksaddr) (net.PacketConn, error) {
	conn, err := gonet.DialUDP(o.stack, &tcpip.FullAddress{NIC: tsubasaNICID}, nil, ipv4.ProtocolNumber)
	if err != nil {
		return nil, err
	}
	return &tsubasaNetstackPacketConn{conn: conn, o: o}, nil
}

func (o *tsubasaGvisorOriginator) dialDNS(ctx context.Context, network, _ string) (net.Conn, error) {
	dst := o.dnsAddr
	switch network {
	case "udp", "udp4":
		return gonet.DialUDP(o.stack, nil, &dst, ipv4.ProtocolNumber)
	case "tcp", "tcp4":
		return gonet.DialContextTCP(ctx, o.stack, dst, ipv4.ProtocolNumber)
	default:
		return nil, errors.New("tsubasa netstack: unsupported DNS network " + network)
	}
}

type tsubasaNetstackPacketConn struct {
	conn *gonet.UDPConn
	o    *tsubasaGvisorOriginator
}

func (c *tsubasaNetstackPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	return c.conn.ReadFrom(p)
}

func (c *tsubasaNetstackPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if ua, ok := addr.(*net.UDPAddr); ok {
		return c.conn.WriteTo(p, ua)
	}
	dest := M.SocksaddrFromNet(addr)
	if !dest.IsValid() {
		return 0, errors.New("tsubasa netstack: invalid destination address")
	}
	if dest.IsIP() {
		return c.conn.WriteTo(p, dest.UDPAddr())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ip4, err := c.o.resolveIPv4(ctx, dest.Fqdn)
	if err != nil {
		return 0, err
	}
	return c.conn.WriteTo(p, &net.UDPAddr{IP: ip4, Port: int(dest.Port)})
}

func (c *tsubasaNetstackPacketConn) Close() error                       { return c.conn.Close() }
func (c *tsubasaNetstackPacketConn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *tsubasaNetstackPacketConn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *tsubasaNetstackPacketConn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *tsubasaNetstackPacketConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }
