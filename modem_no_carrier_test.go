package main

import (
	"net"
	"strings"
	"testing"
	"time"
)

func modemTestBus(t *testing.T, peer string) *Bus {
	t.Setenv("WEBTV_MODEM_TCP", peer)
	bus := NewBus()
	bus.ModemStage = 4
	bus.modemWrite(0x0C, 0x83, 1)
	bus.modemWrite(0x00, 2, 1)
	bus.modemWrite(0x04, 0, 1)
	bus.modemWrite(0x0C, 3, 1)
	bus.modemWrite(0x10, 0x0B, 1)
	bus.Tick(10000)
	return bus
}

func modemTestSend(bus *Bus, text string) {
	for _, ch := range []byte(text) {
		bus.modemWrite(0, uint32(ch), 1)
	}
}

func modemTestReceive(bus *Bus, seconds float64) string {
	var got []byte
	for elapsed, limit := uint64(0), uint64(seconds*modemSecondCycles); elapsed < limit; elapsed += modemCharCycles {
		bus.Tick(modemCharCycles)
		for bus.modemRead8(0x14)&1 != 0 {
			got = append(got, bus.modemRead8(0))
		}
	}
	return string(got)
}

func modemTestConfigure(t *testing.T, bus *Bus) {
	t.Helper()
	first := "ATS38=0S30=180S95=36S11=60&D2V1E0L3&Q5&K3\r"
	modemTestSend(bus, first)
	if got := modemTestReceive(bus, 0.1); got != first+"\r\nOK\r\n" {
		t.Fatalf("first configuration response=%q", got)
	}
	modemTestSend(bus, "ATV0M1S6=4X3S10=14S11=110\r")
	if got := modemTestReceive(bus, 0.1); got != "0\r" {
		t.Fatalf("second configuration response=%q", got)
	}
}

func TestModemReportsMissingDialTone(t *testing.T) {
	bus := modemTestBus(t, "")
	modemTestConfigure(t, bus)
	modemTestSend(bus, "ATS6=10X4\r")
	modemTestReceive(bus, 0.1)
	modemTestSend(bus, "ATDT18006138199;\r")
	if got := modemTestReceive(bus, 9); got != "" {
		t.Fatalf("dial result before S6 expired: %q", got)
	}
	if got := modemTestReceive(bus, 1.5); got != "6\r" {
		t.Fatalf("unattached line result=%q, want NO DIALTONE", got)
	}
	if bus.ModemMSR&0xB0 != 0x30 {
		t.Fatalf("idle modem status=%02X, want CTS and DSR without DCD", bus.ModemMSR)
	}
}

func TestModemBlindDialWithoutAnswerExpiresS7(t *testing.T) {
	bus := modemTestBus(t, "")
	modemTestConfigure(t, bus)
	modemTestSend(bus, "ATS7=3\r")
	modemTestReceive(bus, 0.1)
	modemTestSend(bus, "ATDT18006138199;\r")
	if got := modemTestReceive(bus, 7); got != "0\r" {
		t.Fatalf("blind dial result=%q, want OK", got)
	}
	modemTestSend(bus, "ATD\r")
	if got := modemTestReceive(bus, 2.9); got != "" {
		t.Fatalf("call result before S7 expired: %q", got)
	}
	if got := modemTestReceive(bus, 0.2); got != "3\r" {
		t.Fatalf("unanswered call result=%q, want NO CARRIER", got)
	}
}

func TestModemCallCarriesPeerDataAndHangsUpOnDTR(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	bus := modemTestBus(t, listener.Addr().String())
	modemTestConfigure(t, bus)
	modemTestSend(bus, "ATDT18006138199;\r")
	if got := modemTestReceive(bus, 7); got != "0\r" {
		t.Fatalf("dial result=%q, want OK", got)
	}
	if bus.ModemMSR&0x80 != 0 {
		t.Fatal("carrier detected before the call was answered")
	}
	modemTestSend(bus, "ATD\r")
	bus.Tick(1)
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	var got string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !strings.HasSuffix(got, "18\r"); time.Sleep(time.Millisecond) {
		got += modemTestReceive(bus, 0.01)
	}
	if got != "79\r69\r18\r" {
		t.Fatalf("answer results=%q", got)
	}
	if bus.ModemMSR&0x88 != 0x88 {
		t.Fatalf("answered call status=%02X, want DCD and its delta", bus.ModemMSR)
	}
	modemTestSend(bus, "\x7E\xFF\r")
	buffer := make([]byte, 3)
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	for read := 0; read < len(buffer); {
		n, err := peer.Read(buffer[read:])
		if err != nil {
			t.Fatal(err)
		}
		read += n
	}
	if string(buffer) != "\x7E\xFF\r" {
		t.Fatalf("peer received % X", buffer)
	}
	bus.modemWrite(0x10, 0x0A, 1)
	if bus.ModemMSR&0x80 != 0 || bus.Modem.state != modemOnHook {
		t.Fatal("DTR drop left the call connected")
	}
	if _, err := peer.Read(buffer); err == nil {
		t.Fatal("DTR drop left the peer connection open")
	}
}

func TestModemReportsLostCarrier(t *testing.T) {
	bus := modemTestBus(t, "")
	modemTestConfigure(t, bus)
	left, right := net.Pipe()
	bus.modemConnected(newModemTCPLink(left))
	modemTestReceive(bus, 0.1)
	right.Close()
	var got string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && got == ""; time.Sleep(time.Millisecond) {
		got = modemTestReceive(bus, 0.01)
	}
	if got != "3\r" || bus.ModemMSR&0x80 != 0 {
		t.Fatalf("lost carrier result=%q status=%02X", got, bus.ModemMSR)
	}
}

func TestModemRejectsUnknownCommands(t *testing.T) {
	bus := modemTestBus(t, "")
	modemTestConfigure(t, bus)
	for command, want := range map[string]string{"AT\r": "0\r", "AT+BOGUS\r": "4\r", "ATX9\r": "4\r", "ATS7=300\r": "4\r", "ATS7?\r": "\r\n050\r\n0\r", "noise\r": ""} {
		modemTestSend(bus, command)
		if got := modemTestReceive(bus, 0.1); got != want {
			t.Errorf("%q response=%q, want %q", command, got, want)
		}
	}
}
