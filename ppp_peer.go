package main

import (
	"encoding/binary"
	"fmt"
	"sync/atomic"
	"time"
)

const (
	pppIPv4 = 0x0021
	pppIPCP = 0x8021
	pppPAP  = 0xC023

	pppMaxConfigure = 20
	pppPollCycles   = modemSecondCycles / 1000
)

const (
	pppConfigureRequest = iota + 1
	pppConfigureAck
	pppConfigureNak
	pppConfigureReject
	pppTerminateRequest
	pppTerminateAck
	pppCodeReject
	pppProtocolReject
	pppEchoRequest
	pppEchoReply
)

var (
	pppPeerAddress   = [4]byte{10, 0, 2, 2}
	pppNameServer    = [4]byte{10, 0, 2, 3}
	pppClientAddress = [4]byte{10, 0, 2, 15}
)

type pppPeer struct {
	decoder       pppDecoder
	output        []byte
	identifier    byte
	lcpOptions    []byte
	lcpAcked      bool
	lcpOpen       bool
	authenticated bool
	ipcpRequests  int
	ipcpAcked     bool
	ipcpAccepted  bool
	networkOpen   bool
	terminated    bool
	username      string
	receiveIP     func([]byte)
	network       *guestNetwork
	traceIP       bool
	now           func() uint64
	polledAt      uint64
	dialed        atomic.Bool
	redial        atomic.Bool
	openedAt      uint64
	loginCycles   uint64
	hangupAt      uint64
}

func newPPPPeer() *pppPeer {
	return &pppPeer{lcpOptions: []byte{2, 6, 0, 0, 0, 0, 3, 4, pppPAP >> 8, pppPAP & 0xFF}}
}

func (p *pppPeer) send(data []byte) bool {
	if p.terminated {
		return false
	}
	for _, packet := range p.decoder.Push(data) {
		p.receive(packet)
	}
	return true
}

func (p *pppPeer) attach(network *guestNetwork, now func() uint64) {
	p.network, p.now, p.polledAt, p.receiveIP = network, now, now(), network.receive
}

func (p *pppPeer) pollNetwork() {
	elapsed := p.now() - p.polledAt
	if elapsed < pppPollCycles {
		return
	}
	p.polledAt += elapsed
	p.network.advance(time.Duration(elapsed * uint64(time.Second) / modemSecondCycles))
	for packet := p.network.poll(); packet != nil; packet = p.network.poll() {
		if p.networkOpen {
			p.transmit(pppIPv4, packet)
		}
	}
}

func (p *pppPeer) poll() []byte {
	if p.network != nil {
		p.pollNetwork()
	}
	data := p.output
	p.output = nil
	return data
}

func (p *pppPeer) closed() bool {
	if p.dialed.Swap(false) && p.loginCycles == 0 {
		p.loginCycles = p.now() - p.openedAt
	}
	if p.redial.Swap(false) {
		p.hangupAt = p.now() + max(serviceHangupWait, p.loginCycles)
	}
	return p.terminated || p.hangupAt != 0 && p.now() >= p.hangupAt
}

func (p *pppPeer) close() {
	if p.network != nil && !p.terminated {
		p.network.close()
	}
	p.terminated = true
}

func (p *pppPeer) transmit(protocol uint16, information []byte) {
	p.output = append(p.output, pppEncode(protocol, information, protocol == pppLCP)...)
}

func (p *pppPeer) control(protocol uint16, code, identifier byte, data []byte) {
	information := binary.BigEndian.AppendUint16([]byte{code, identifier}, uint16(4+len(data)))
	p.transmit(protocol, append(information, data...))
}

func (p *pppPeer) request(protocol uint16, options []byte) {
	p.identifier++
	p.control(protocol, pppConfigureRequest, p.identifier, options)
}

func (p *pppPeer) receive(packet pppPacket) {
	if packet.Protocol == pppIPv4 {
		if p.networkOpen {
			if p.traceIP {
				fmt.Printf("ppp receive IP data=% X\n", packet.Information)
			}
			if p.receiveIP != nil {
				p.receiveIP(packet.Information)
			}
		}
		return
	}
	information := packet.Information
	if len(information) < 4 {
		return
	}
	size := int(binary.BigEndian.Uint16(information[2:]))
	if size < 4 || size > len(information) {
		return
	}
	code, identifier, data := information[0], information[1], information[4:size]
	fmt.Printf("ppp receive protocol=%04X code=%d id=%d data=% X\n", packet.Protocol, code, identifier, data)
	switch packet.Protocol {
	case pppLCP:
		p.receiveLCP(code, identifier, data, information[:size])
	case pppPAP:
		if p.lcpOpen && code == 1 {
			p.receivePAP(identifier, data)
		}
	case pppIPCP:
		if p.authenticated {
			p.receiveIPCP(code, identifier, data)
		}
	default:
		if p.lcpOpen {
			p.identifier++
			p.control(pppLCP, pppProtocolReject, p.identifier, append([]byte{byte(packet.Protocol >> 8), byte(packet.Protocol)}, information...))
		}
	}
}

func pppOptions(data []byte, visit func(kind byte, option []byte)) bool {
	for len(data) != 0 {
		if len(data) < 2 || data[1] < 2 || int(data[1]) > len(data) {
			return false
		}
		visit(data[0], data[:data[1]])
		data = data[data[1]:]
	}
	return true
}

func (p *pppPeer) receiveLCP(code, identifier byte, data, packet []byte) {
	switch code {
	case pppConfigureRequest:
		var rejected []byte
		if !pppOptions(data, func(kind byte, option []byte) {
			switch kind {
			case 1, 2, 5, 7, 8:
			default:
				rejected = append(rejected, option...)
			}
		}) {
			return
		}
		p.lcpOpen, p.lcpAcked, p.authenticated, p.ipcpAcked, p.networkOpen, p.ipcpRequests = false, false, false, false, false, 0
		if len(rejected) != 0 {
			p.control(pppLCP, pppConfigureReject, identifier, rejected)
		} else {
			p.control(pppLCP, pppConfigureAck, identifier, data)
			p.lcpAcked = true
		}
		p.request(pppLCP, p.lcpOptions)
	case pppConfigureAck:
		if identifier == p.identifier && p.lcpAcked && !p.lcpOpen {
			p.lcpOpen = true
			fmt.Println("ppp LCP open")
		}
	case pppConfigureNak, pppConfigureReject:
		if identifier == p.identifier && !p.lcpOpen {
			refused := map[byte]bool{}
			pppOptions(data, func(kind byte, _ []byte) { refused[kind] = true })
			if refused[3] {
				p.terminated = true
				fmt.Println("ppp guest refused PAP")
				return
			}
			var kept []byte
			pppOptions(p.lcpOptions, func(kind byte, option []byte) {
				if !refused[kind] {
					kept = append(kept, option...)
				}
			})
			p.lcpOptions = kept
			p.request(pppLCP, p.lcpOptions)
		}
	case pppTerminateRequest:
		p.control(pppLCP, pppTerminateAck, identifier, data)
		p.lcpOpen, p.authenticated, p.networkOpen = false, false, false
	case pppEchoRequest:
		if p.lcpOpen && len(data) >= 4 {
			p.control(pppLCP, pppEchoReply, identifier, append([]byte{0, 0, 0, 0}, data[4:]...))
		}
	case pppTerminateAck, pppCodeReject, pppProtocolReject, pppEchoReply, 11:
	default:
		p.identifier++
		p.control(pppLCP, pppCodeReject, p.identifier, packet)
	}
}

func (p *pppPeer) receivePAP(identifier byte, data []byte) {
	if len(data) < 2 || int(data[0])+2 > len(data) || int(data[0])+2+int(data[1+data[0]]) > len(data) {
		return
	}
	p.username = string(data[1 : 1+data[0]])
	p.control(pppPAP, pppConfigureAck, identifier, []byte{0})
	if !p.authenticated {
		p.authenticated = true
		fmt.Printf("ppp authenticated username=%q\n", p.username)
	}
}

func (p *pppPeer) receiveIPCP(code, identifier byte, data []byte) {
	switch code {
	case pppConfigureRequest:
		var rejected, corrected []byte
		if !pppOptions(data, func(kind byte, option []byte) {
			address, known := map[byte][4]byte{3: pppClientAddress, 129: pppNameServer, 131: pppNameServer}[kind]
			if !known || len(option) != 6 {
				rejected = append(rejected, option...)
			} else if [4]byte(option[2:]) != address {
				corrected = append(append(corrected, kind, 6), address[:]...)
			}
		}) {
			return
		}
		switch {
		case len(rejected) != 0:
			p.control(pppIPCP, pppConfigureReject, identifier, rejected)
		case len(corrected) != 0:
			p.control(pppIPCP, pppConfigureNak, identifier, corrected)
		default:
			p.control(pppIPCP, pppConfigureAck, identifier, data)
			p.ipcpAcked = true
		}
		if p.ipcpRequests == 0 {
			p.requestIPCP()
		} else {
			p.openNetwork()
		}
	case pppConfigureAck:
		if identifier == p.identifier {
			p.ipcpAccepted = true
			p.openNetwork()
		}
	case pppConfigureNak, pppConfigureReject:
		if identifier == p.identifier && p.ipcpRequests < pppMaxConfigure {
			p.requestIPCP()
		}
	case pppTerminateRequest:
		p.control(pppIPCP, pppTerminateAck, identifier, data)
		p.networkOpen, p.ipcpAcked, p.ipcpAccepted, p.ipcpRequests = false, false, false, 0
	}
}

func (p *pppPeer) requestIPCP() {
	p.ipcpRequests++
	p.ipcpAccepted = false
	p.request(pppIPCP, append([]byte{3, 6}, pppPeerAddress[:]...))
}

func (p *pppPeer) openNetwork() {
	if p.ipcpAcked && p.ipcpAccepted && !p.networkOpen {
		p.networkOpen = true
		if p.now != nil {
			p.openedAt = p.now()
		}
		fmt.Printf("ppp network open client=%d.%d.%d.%d\n", pppClientAddress[0], pppClientAddress[1], pppClientAddress[2], pppClientAddress[3])
	}
}
