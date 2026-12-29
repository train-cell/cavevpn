package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"

	"golang.zx2c4.com/wireguard/conn"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/ethernet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// frames is a network card without an IP stack of its own.
type frames interface {
	Read() ([]byte, error)
	Write([]byte) error
}

// routerMAC is the hardware address of everything out here. It is marked as one
// that was made up.
const routerMAC = tcpip.LinkAddress("\x02\x00\x00\x00\x77\x01")

const ethernetMTU = 1500

// newStack connects an IP stack to a card.
func newStack(w frames, mac tcpip.LinkAddress, addresses ...netip.Prefix) (*stack.Stack, error) {
	ch := channel.New(1024, ethernetMTU, mac)
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{arp.NewProtocol, ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4, icmp.NewProtocol6},
	})
	if err := s.CreateNIC(1, ethernet.New(ch)); err != nil {
		return nil, errors.New(err.String())
	}
	for _, p := range addresses {
		proto := ipv4.ProtocolNumber
		if p.Addr().Is6() {
			proto = ipv6.ProtocolNumber
		}
		if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: proto,
			AddressWithPrefix: tcpip.AddressWithPrefix{Address: tcpip.AddrFromSlice(p.Addr().AsSlice()), PrefixLen: p.Bits()}}, stack.AddressProperties{}); err != nil {
			return nil, fmt.Errorf("%s: %s", p, err)
		}
	}
	go func() {
		for {
			f, err := w.Read()
			if err != nil {
				return
			}
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(f)})
			ch.InjectInbound(0, pkt)
			pkt.DecRef()
		}
	}()
	go func() {
		for {
			pkt := ch.ReadContext(context.Background())
			v := pkt.ToView()
			pkt.DecRef()
			_ = w.Write(v.AsSlice()) // a lost packet is an ordinary thing on a network
			v.Release()
		}
	}()
	return s, nil
}

// outside is everything the computer reaches without a tunnel.
type outside struct {
	s  *stack.Stack
	at netip.AddrPort // of the exit server
}

func newOutside(w frames, at netip.AddrPort) (*outside, error) {
	s, err := newStack(w, routerMAC, netip.PrefixFrom(routerV4, 24), netip.PrefixFrom(at.Addr(), 32), netip.PrefixFrom(webV4, 32), netip.PrefixFrom(dnsV4, 32),
		netip.PrefixFrom(routerV6, 64), netip.PrefixFrom(webV6, 128))
	if err != nil {
		return nil, err
	}
	// Whoever asks is on this link. Nothing out here leads any further.
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}, {Destination: header.IPv6EmptySubnet, NIC: 1}})
	// A port of IPv6 without an address takes IPv4 as well.
	web, err := gonet.ListenTCP(s, tcpip.FullAddress{NIC: 1, Port: 80}, ipv6.ProtocolNumber)
	if err != nil {
		return nil, err
	}
	go serveWeb("outside", web)
	// UDP answers have to come from the address that was asked.
	for _, a := range []netip.Addr{routerV4, routerV6, dnsV4, webV4, webV6, at.Addr()} {
		proto := ipv4.ProtocolNumber
		if a.Is6() {
			proto = ipv6.ProtocolNumber
		}
		names, err := gonet.DialUDP(s, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(a.AsSlice()), Port: 53}, nil, proto)
		if err != nil {
			return nil, err
		}
		go serveNames(names, "outside", nil)
		echo, err := gonet.DialUDP(s, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(a.AsSlice()), Port: echoPort}, nil, proto)
		if err != nil {
			return nil, err
		}
		go serveEcho(echo, "outside")
	}
	return &outside{s: s, at: at}, nil
}

// bind is the socket of the exit server on that side.
func (o *outside) bind() conn.Bind { return &stackBind{s: o.s, local: o.at.Addr()} }

// stackBind lets WireGuard use a UDP port of a stack.
type stackBind struct {
	s     *stack.Stack
	local netip.Addr
	mu    sync.Mutex
	c     *gonet.UDPConn
}

type peerAt netip.AddrPort

func (p peerAt) ClearSrc()           {}
func (p peerAt) SrcToString() string { return "" }
func (p peerAt) DstToString() string { return netip.AddrPort(p).String() }
func (p peerAt) DstToBytes() []byte  { b, _ := netip.AddrPort(p).MarshalBinary(); return b }
func (p peerAt) DstIP() netip.Addr   { return netip.AddrPort(p).Addr() }
func (p peerAt) SrcIP() netip.Addr   { return netip.Addr{} }

func (b *stackBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.c != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	proto := ipv4.ProtocolNumber
	if b.local.Is6() {
		proto = ipv6.ProtocolNumber
	}
	c, err := gonet.DialUDP(b.s, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(b.local.AsSlice()), Port: port}, nil, proto)
	if err != nil {
		return nil, 0, err
	}
	b.c = c
	port = uint16(c.LocalAddr().(*net.UDPAddr).Port)
	return []conn.ReceiveFunc{func(bufs [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		n, from, err := c.ReadFrom(bufs[0])
		if err != nil {
			return 0, net.ErrClosed
		}
		ap := from.(*net.UDPAddr).AddrPort()
		sizes[0], eps[0] = n, peerAt(netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()))
		return 1, nil
	}}, port, nil
}

func (b *stackBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.c == nil {
		return nil
	}
	err := b.c.Close()
	b.c = nil
	return err
}

func (b *stackBind) SetMark(uint32) error { return nil }
func (b *stackBind) BatchSize() int       { return 1 }

func (b *stackBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	ap, err := netip.ParseAddrPort(s)
	return peerAt(ap), err
}

func (b *stackBind) Send(bufs [][]byte, ep conn.Endpoint) error {
	to, ok := ep.(peerAt)
	if !ok {
		return conn.ErrWrongEndpointType
	}
	b.mu.Lock()
	c := b.c
	b.mu.Unlock()
	if c == nil {
		return net.ErrClosed
	}
	for _, p := range bufs {
		if _, err := c.WriteTo(p, net.UDPAddrFromAddrPort(netip.AddrPort(to))); err != nil {
			return err
		}
	}
	return nil
}
