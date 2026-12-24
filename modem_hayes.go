package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type modemState int

const (
	modemOnHook modemState = iota
	modemOffHook
	modemDialing
	modemHandshaking
	modemOnline
)

const (
	modemSecondCycles = 60 * sysTimerPeriodCycles
	modemCarrierRate  = 33600
)

const (
	modemOK              = 0
	modemConnect         = 1
	modemNoCarrier       = 3
	modemError           = 4
	modemNoDialTone      = 6
	modemCompressionNone = 69
	modemProtocolLAPM    = 77
	modemCarrier33600    = 79
	modemConnect33600    = 84
)

var modemConnectCodes = map[int]int{1200: 5, 2400: 10, 4800: 11, 9600: 12, 19200: 16, 38400: 17, 57600: 18, 115200: 19}

var modemResultText = map[int]string{modemOK: "OK", modemConnect: "CONNECT", modemNoCarrier: "NO CARRIER", modemError: "ERROR", modemNoDialTone: "NO DIALTONE", modemCompressionNone: "COMPRESSION: NONE", modemProtocolLAPM: "PROTOCOL: LAPM", modemCarrier33600: "CARRIER 33600", modemConnect33600: "CONNECT 33600"}

var modemCommandLimits = map[string]int{"B": 1, "E": 1, "H": 1, "L": 3, "M": 3, "N": 1, "P": 0, "Q": 1, "T": 0, "V": 1, "W": 2, "X": 4, "Y": 1, "Z": 1, "&C": 1, "&D": 3, "&F": 1, "&G": 2, "&K": 6, "&Q": 6, "&R": 1, "&S": 1}

type modemLine interface {
	send([]byte) bool
	poll() []byte
	closed() bool
	close()
}

type hayesModem struct {
	line        []byte
	s           [256]byte
	options     map[string]int
	state       modemState
	dialReturns bool
	deadline    uint64
	cancel      context.CancelFunc
	calls       chan *modemTCPLink
}

func newHayesModem() *hayesModem {
	m := &hayesModem{}
	m.reset()
	return m
}

func (m *hayesModem) reset() {
	m.s = [256]byte{2: 43, 3: 13, 4: 10, 5: 8, 6: 2, 7: 50, 8: 2, 10: 14, 11: 95, 12: 50, 25: 5, 26: 1, 38: 20}
	m.options = map[string]int{"E": 1, "V": 1, "X": 4, "&C": 1, "&D": 2, "&K": 3, "&Q": 5}
}

func (b *Bus) modemLineAttached() bool {
	return b.ModemPeer != "" || b.ModemPPP || b.SyntheticPPP || b.ModemNoCarrier
}

func (b *Bus) modemDetectsDialTone() bool {
	return b.Modem.options["X"] == 2 || b.Modem.options["X"] == 4
}

func (b *Bus) modemCommandWrite(ch byte) {
	m := b.Modem
	if m.state == modemOnline {
		if b.ModemLink != nil {
			b.ModemLink.send([]byte{ch})
		}
		return
	}
	if m.state == modemDialing || m.state == modemHandshaking {
		b.modemHangup()
		b.modemRespond(modemNoCarrier)
		return
	}
	ch &= 0x7F
	if m.options["E"] == 1 {
		b.queueModemSerialRX([]byte{ch})
	}
	switch {
	case ch == m.s[3]:
		line := string(m.line)
		m.line = m.line[:0]
		b.modemExecute(line)
	case ch == m.s[5]:
		if len(m.line) > 0 {
			m.line = m.line[:len(m.line)-1]
		}
	case ch == 0x18:
		m.line = m.line[:0]
	case ch > ' ' && ch < 0x7F:
		m.line = append(m.line, ch)
	}
}

func (b *Bus) modemExecute(line string) {
	m := b.Modem
	upper := strings.ToUpper(line)
	start := strings.Index(upper, "AT")
	if start < 0 {
		return
	}
	body := upper[start+2:]
	if b.CPU != nil {
		fmt.Printf("modem command step=%d line=%q\n", b.CPU.Steps, line)
	}
	number := func(i int) (int, int) {
		end := i
		for end < len(body) && body[end] >= '0' && body[end] <= '9' {
			end++
		}
		value, err := strconv.Atoi(body[i:end])
		if err != nil && end != i {
			value = -1
		}
		return value, end
	}
	for i := 0; i < len(body); {
		if body[i] == 'D' {
			b.modemDial(body[i+1:])
			return
		}
		if body[i] == 'S' {
			register, next := number(i + 1)
			if register < 0 || register > 255 || next >= len(body) {
				b.modemRespond(modemError)
				return
			}
			if body[next] == '?' {
				b.modemInformation(fmt.Sprintf("%03d", m.s[register]))
				i = next + 1
				continue
			}
			value, end := number(next + 1)
			if body[next] != '=' || value < 0 || value > 255 {
				b.modemRespond(modemError)
				return
			}
			m.s[register] = byte(value)
			i = end
			continue
		}
		width := 1
		if body[i] == '&' && i+1 < len(body) {
			width = 2
		}
		name := body[i : i+width]
		value, next := number(i + width)
		limit, known := modemCommandLimits[name]
		if !known || value < 0 || value > limit {
			b.modemRespond(modemError)
			return
		}
		i = next
		switch name {
		case "H":
			if b.modemHangup(); value == 1 {
				m.state = modemOffHook
			}
		case "Z", "&F":
			b.modemHangup()
			if m.reset(); name == "Z" {
				b.modemRespond(modemOK)
				return
			}
		default:
			m.options[name] = value
		}
	}
	b.modemRespond(modemOK)
}

func (b *Bus) modemDial(number string) {
	m := b.Modem
	number, _, m.dialReturns = strings.Cut(number, ";")
	wait := uint64(0)
	if m.state == modemOnHook {
		wait = 2 * modemSecondCycles
		if !b.modemDetectsDialTone() || !b.modemLineAttached() {
			wait = max(2, uint64(m.s[6])) * modemSecondCycles
		}
	}
	m.state = modemDialing
	m.deadline = b.Asic.Cycles + wait
	if b.modemDetectsDialTone() && !b.modemLineAttached() {
		return
	}
	pulse := m.options["pulse"] == 1
	for _, digit := range number {
		switch {
		case digit == 'P' || digit == 'T':
			pulse = digit == 'P'
			m.options["pulse"] = map[bool]int{true: 1}[pulse]
		case digit == ',':
			m.deadline += uint64(m.s[8]) * modemSecondCycles
		case pulse && digit >= '0' && digit <= '9':
			m.deadline += uint64((digit-'0'+9)%10+1) * modemSecondCycles / 10
		case digit >= '0' && digit <= '9' || digit == '*' || digit == '#' || digit >= 'A' && digit <= 'D':
			m.deadline += 2 * uint64(m.s[11]) * modemSecondCycles / 1000
		}
	}
}

func (b *Bus) modemTick() {
	m := b.Modem
	switch m.state {
	case modemDialing:
		if b.Asic.Cycles < m.deadline {
			return
		}
		if b.modemDetectsDialTone() && !b.modemLineAttached() {
			b.modemHangup()
			b.modemRespond(modemNoDialTone)
			return
		}
		if m.dialReturns {
			m.state = modemOffHook
			b.modemRespond(modemOK)
			return
		}
		m.state = modemHandshaking
		m.deadline = b.Asic.Cycles + uint64(m.s[7])*modemSecondCycles
		if b.ModemPeer != "" {
			m.calls, m.cancel = callModemTCP(b.ModemPeer)
		} else if b.ModemPPP {
			b.modemConnected(b.answerPPP())
		} else if b.SyntheticPPP {
			b.modemConnected(nil)
		}
	case modemHandshaking:
		select {
		case link, answered := <-m.calls:
			if answered {
				b.modemConnected(link)
				return
			}
			b.modemHangup()
			b.modemRespond(modemNoCarrier)
		default:
			if b.Asic.Cycles >= m.deadline {
				b.modemHangup()
				b.modemRespond(modemNoCarrier)
			}
		}
	case modemOnline:
		if b.ModemLink == nil {
			return
		}
		closed := b.ModemLink.closed()
		b.queueModemWireRX(b.ModemLink.poll())
		if closed {
			b.modemHangup()
			b.modemRespond(modemNoCarrier)
		}
	}
}

func (b *Bus) modemConnected(link modemLine) {
	m := b.Modem
	m.calls, b.ModemLink = nil, link
	m.state = modemOnline
	reports := int(m.s[95])
	if m.options["W"] == 1 {
		reports |= 4 | 8
	}
	if m.options["W"] == 2 {
		reports |= 1
	}
	if reports&4 != 0 {
		b.modemRespond(modemCarrier33600)
	}
	if reports&8 != 0 {
		b.modemRespond(modemProtocolLAPM)
	}
	if reports&32 != 0 {
		b.modemRespond(modemCompressionNone)
	}
	code := modemConnect
	if rate := b.modemDTERate(); reports&1 != 0 {
		code = modemConnect33600
	} else if value, known := modemConnectCodes[rate]; known {
		code = value
	}
	b.modemRespond(code)
	b.setModemCarrier(true)
	if b.CPU != nil {
		fmt.Printf("modem online step=%d carrier=%d dte=%d\n", b.CPU.Steps, modemCarrierRate, b.modemDTERate())
	}
}

func (b *Bus) modemDTERate() int {
	divisor := int(b.ModemDLM)<<8 | int(b.ModemDLL)
	if divisor == 0 {
		return 0
	}
	return 115200 / divisor
}

func (b *Bus) modemHangup() {
	m := b.Modem
	if m.cancel != nil {
		m.cancel()
	}
	if b.ModemLink != nil {
		b.ModemLink.close()
	}
	m.calls, m.cancel, b.ModemLink = nil, nil, nil
	m.state = modemOnHook
	m.line = m.line[:0]
	b.setModemCarrier(false)
}

func (b *Bus) setModemCarrier(on bool) {
	if on == (b.ModemMSR&0x80 != 0) {
		return
	}
	b.ModemMSR = b.ModemMSR ^ 0x80 | 0x08
	b.updateModemIRQ()
}

func (b *Bus) modemInformation(text string) {
	m := b.Modem
	terminator := string([]byte{m.s[3], m.s[4]})
	b.queueModemSerialRX([]byte(terminator + text + terminator))
}

func (b *Bus) modemRespond(code int) {
	m := b.Modem
	if m.options["X"] == 0 && (code == modemConnect33600 || code >= 5 && code <= 19 && code != modemNoDialTone) {
		code = modemConnect
	}
	text, known := modemResultText[code]
	if !known {
		text = fmt.Sprintf("CONNECT %d", b.modemDTERate())
	}
	if b.CPU != nil {
		fmt.Printf("modem result step=%d code=%d %s\n", b.CPU.Steps, code, text)
	}
	if m.options["Q"] == 1 {
		return
	}
	if m.options["V"] == 0 {
		b.queueModemSerialRX(append([]byte(strconv.Itoa(code)), m.s[3]))
		return
	}
	b.modemInformation(text)
}

func (b *Bus) answerPPP() modemLine {
	peer := newPPPPeer()
	peer.traceIP = b.TraceModemPPP
	network, err := newGuestNetwork(func(destination netip.AddrPort) (net.Conn, error) {
		peer.dialed.Store(true)
		return b.dialService(destination, func() { peer.redial.Store(true) })
	})
	if err != nil {
		fmt.Printf("guest network: %v\n", err)
		return peer
	}
	peer.attach(network, func() uint64 { return b.Asic.Cycles })
	return peer
}

func (b *Bus) dialService(destination netip.AddrPort, redial func()) (net.Conn, error) {
	if b.ModemService == "" {
		guest, service := net.Pipe()
		go b.ServiceLogin.run(service, redial)
		return guest, nil
	}
	return net.DialTimeout("tcp", serviceAddress(destination, b.ModemService), guestDialTimeout)
}
