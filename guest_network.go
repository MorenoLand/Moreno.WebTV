package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/faketime"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	guestNIC            = tcpip.NICID(1)
	guestMTU            = 1500
	guestReceiveWindow  = 16384
	guestDialTimeout    = 10 * time.Second
	guestMaxConnections = 64
)

var guestDefaultServices = [2]netip.Addr{netip.AddrFrom4([4]byte{10, 0, 0, 1}), netip.AddrFrom4([4]byte{10, 0, 0, 2})}

func serviceAddress(destination netip.AddrPort, service string) string {
	switch destination.Addr() {
	case guestDefaultServices[0], guestDefaultServices[1]:
		return service
	case netip.AddrFrom4(pppPeerAddress):
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), destination.Port()).String()
	}
	return destination.String()
}

type guestNetwork struct {
	stack *stack.Stack
	link  *channel.Endpoint
	clock *faketime.ManualClock
}

func newGuestNetwork(dial func(netip.AddrPort) (net.Conn, error)) (*guestNetwork, error) {
	clock := faketime.NewManualClock()
	n := &guestNetwork{clock: clock, link: channel.New(256, guestMTU, ""), stack: stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, icmp.NewProtocol4}, Clock: clock})}
	address := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4(pppPeerAddress).WithPrefix()}
	for _, err := range []tcpip.Error{n.stack.CreateNIC(guestNIC, n.link), n.stack.AddProtocolAddress(guestNIC, address, stack.AddressProperties{}), n.stack.SetPromiscuousMode(guestNIC, true), n.stack.SetSpoofing(guestNIC, true)} {
		if err != nil {
			n.close()
			return nil, errors.New(err.String())
		}
	}
	n.stack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: guestNIC}})
	forwarder := tcp.NewForwarder(n.stack, guestReceiveWindow, guestMaxConnections, func(request *tcp.ForwarderRequest) { go n.forward(request, dial) })
	n.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, forwarder.HandlePacket)
	return n, nil
}

func (n *guestNetwork) forward(request *tcp.ForwarderRequest, dial func(netip.AddrPort) (net.Conn, error)) {
	id := request.ID()
	destination := netip.AddrPortFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort)
	remote, err := dial(destination)
	if err != nil {
		fmt.Printf("guest connection to %s failed: %v\n", destination, err)
		request.Complete(true)
		return
	}
	defer remote.Close()
	var queue waiter.Queue
	endpoint, endpointError := request.CreateEndpoint(&queue)
	request.Complete(endpointError != nil)
	if endpointError != nil {
		fmt.Printf("guest connection to %s failed: %s\n", destination, endpointError)
		return
	}
	guest := gonet.NewTCPConn(&queue, endpoint)
	defer guest.Close()
	fmt.Printf("guest connection to %s via %s\n", destination, remote.RemoteAddr())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		io.Copy(remote, guest)
		if half, ok := remote.(interface{ CloseWrite() error }); ok {
			half.CloseWrite()
		} else {
			remote.Close()
		}
	}()
	io.Copy(guest, remote)
	guest.CloseWrite()
	<-finished
}

func (n *guestNetwork) receive(packet []byte) {
	buffered := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(packet)})
	defer buffered.DecRef()
	n.link.InjectInbound(ipv4.ProtocolNumber, buffered)
}

func (n *guestNetwork) advance(elapsed time.Duration) { n.clock.Advance(elapsed) }

func (n *guestNetwork) poll() []byte {
	packet := n.link.Read()
	if packet == nil {
		return nil
	}
	defer packet.DecRef()
	view := packet.ToView()
	defer view.Release()
	return append([]byte(nil), view.AsSlice()...)
}

func (n *guestNetwork) close() {
	n.link.Close()
	n.stack.Close()
}
