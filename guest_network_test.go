package main

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

func TestGuestNetworkForwardsTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				line, _ := bufio.NewReader(connection).ReadString('\n')
				fmt.Fprintf(connection, "reply %s%s", line, bytes.Repeat([]byte{'x'}, 40000))
			}()
		}
	}()
	destination := netip.MustParseAddrPort("192.0.2.9:1615")
	requested := make(chan netip.AddrPort, 1)
	network, err := newGuestNetwork(func(address netip.AddrPort) (net.Conn, error) {
		requested <- address
		return net.Dial("tcp", listener.Addr().String())
	})
	if err != nil {
		t.Fatal(err)
	}
	defer network.close()
	link := channel.New(256, guestMTU, "")
	guest := stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol}})
	defer guest.Close()
	guest.CreateNIC(guestNIC, link)
	guest.AddProtocolAddress(guestNIC, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4(pppClientAddress).WithPrefix()}, stack.AddressProperties{})
	guest.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: guestNIC}})
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				network.advance(time.Millisecond)
				for packet := link.Read(); packet != nil; packet = link.Read() {
					view := packet.ToView()
					network.receive(append([]byte(nil), view.AsSlice()...))
					view.Release()
					packet.DecRef()
				}
				for packet := network.poll(); packet != nil; packet = network.poll() {
					inbound := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(packet)})
					link.InjectInbound(ipv4.ProtocolNumber, inbound)
					inbound.DecRef()
				}
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	connection, err := gonet.DialTCP(guest, tcpip.FullAddress{NIC: guestNIC, Addr: tcpip.AddrFrom4(destination.Addr().As4()), Port: destination.Port()}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprint(connection, "hello\n")
	reply := make([]byte, 0, 40012)
	for len(reply) < cap(reply) {
		chunk := make([]byte, 4096)
		count, err := connection.Read(chunk)
		reply = append(reply, chunk[:count]...)
		if err != nil {
			break
		}
	}
	if got := <-requested; got != destination || len(reply) != 40012 || !bytes.HasPrefix(reply, []byte("reply hello\nxxx")) {
		t.Fatalf("destination=%s length=%d", got, len(reply))
	}
}

func TestServiceAddressMapsOnlyBuiltInAndHostAddresses(t *testing.T) {
	for destination, want := range map[string]string{"10.0.0.1:1615": "service:1700", "10.0.0.2:1615": "service:1700", "10.0.2.2:1601": "127.0.0.1:1601", "192.0.2.9:1603": "192.0.2.9:1603"} {
		if got := serviceAddress(netip.MustParseAddrPort(destination), "service:1700"); got != want {
			t.Fatalf("%s maps to %s", destination, got)
		}
	}
}
