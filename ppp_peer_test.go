package main

import (
	"bytes"
	"testing"
)

func pppPeerExchange(t *testing.T, peer *pppPeer, protocol uint16, information ...byte) []pppPacket {
	t.Helper()
	peer.send(pppEncode(protocol, information, true))
	var decoder pppDecoder
	return decoder.Push(peer.poll())
}

func TestPPPPeerOpensNetworkForGuestSequence(t *testing.T) {
	peer := newPPPPeer()
	observed := []byte{0x7E, 0xFF, 0x7D, 0x23, 0xC0, 0x21, 0x7D, 0x21, 0x7D, 0x20, 0x7D, 0x20, 0x7D, 0x2E, 0x7D, 0x22, 0x7D, 0x26, 0x7D, 0x20, 0x7D, 0x20, 0x7D, 0x20, 0x7D, 0x20, 0x7D, 0x27, 0x7D, 0x22, 0x7D, 0x28, 0x7D, 0x22, 0xDD, 0x31, 0x7E}
	for _, value := range observed {
		peer.send([]byte{value})
	}
	var decoder pppDecoder
	replies := decoder.Push(peer.poll())
	if len(replies) != 2 || !bytes.Equal(replies[0].Information, []byte{2, 0, 0, 14, 2, 6, 0, 0, 0, 0, 7, 2, 8, 2}) || !bytes.Equal(replies[1].Information, []byte{1, 1, 0, 14, 2, 6, 0, 0, 0, 0, 3, 4, 0xC0, 0x23}) {
		t.Fatalf("LCP replies=%+v", replies)
	}
	pppPeerExchange(t, peer, pppLCP, append([]byte{2}, replies[1].Information[1:]...)...)
	if !peer.lcpOpen {
		t.Fatal("LCP did not open")
	}
	replies = pppPeerExchange(t, peer, pppPAP, 1, 5, 0, 12, 3, 'w', 't', 'v', 3, '1', '2', '3')
	if len(replies) != 1 || !bytes.Equal(replies[0].Information, []byte{2, 5, 0, 5, 0}) || peer.username != "wtv" {
		t.Fatalf("PAP replies=%+v username=%q", replies, peer.username)
	}
	replies = pppPeerExchange(t, peer, pppIPCP, 1, 1, 0, 16, 2, 6, 0, 0x2D, 15, 0, 3, 6, 0, 0, 0, 0)
	if len(replies) != 2 || !bytes.Equal(replies[0].Information, []byte{4, 1, 0, 10, 2, 6, 0, 0x2D, 15, 0}) {
		t.Fatalf("IPCP compression replies=%+v", replies)
	}
	replies = pppPeerExchange(t, peer, pppIPCP, 3, replies[1].Information[1], 0, 10, 2, 6, 0, 0x2D, 15, 1)
	if len(replies) != 1 || !bytes.Equal(replies[0].Information, []byte{1, 3, 0, 10, 3, 6, 10, 0, 2, 2}) {
		t.Fatalf("IPCP repeated request=%+v", replies)
	}
	pppPeerExchange(t, peer, pppIPCP, append([]byte{2}, replies[0].Information[1:]...)...)
	replies = pppPeerExchange(t, peer, pppIPCP, 1, 2, 0, 10, 3, 6, 0, 0, 0, 0)
	if len(replies) != 1 || !bytes.Equal(replies[0].Information, []byte{3, 2, 0, 10, 3, 6, 10, 0, 2, 15}) {
		t.Fatalf("IPCP address replies=%+v", replies)
	}
	replies = pppPeerExchange(t, peer, pppIPCP, 1, 3, 0, 10, 3, 6, 10, 0, 2, 15)
	if len(replies) != 1 || replies[0].Information[0] != 2 {
		t.Fatalf("IPCP acknowledgement=%+v", replies)
	}
	if !peer.networkOpen {
		t.Fatal("IPCP did not open")
	}
	var received []byte
	peer.receiveIP = func(packet []byte) { received = packet }
	pppPeerExchange(t, peer, pppIPv4, 0x45, 0)
	if !bytes.Equal(received, []byte{0x45, 0}) {
		t.Fatalf("IP packet=% X", received)
	}
}

func TestPPPPeerRequiresAuthenticationBeforeIPCP(t *testing.T) {
	peer := newPPPPeer()
	peer.lcpOpen = true
	if replies := pppPeerExchange(t, peer, pppIPCP, 1, 1, 0, 4); len(replies) != 0 {
		t.Fatalf("unauthenticated IPCP replies=%+v", replies)
	}
	replies := pppPeerExchange(t, peer, 0x80FD, 1, 1, 0, 4)
	if len(replies) != 1 || replies[0].Information[0] != pppProtocolReject || !bytes.Equal(replies[0].Information[4:], []byte{0x80, 0xFD, 1, 1, 0, 4}) {
		t.Fatalf("unknown protocol replies=%+v", replies)
	}
}
