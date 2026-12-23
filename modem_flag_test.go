package main

import "testing"

func TestModemFlagReadEndsSerialInterruptOnce(t *testing.T) {
	b := NewBus()
	b.Asic.BusIntStat = BUS_INT_RIO
	status := func() uint32 { return b.Read32(0xA4000008) }
	b.ModemRX = []byte{pppFlag}
	b.modemRead8(0)
	if got := status(); got != BUS_INT_RIO {
		t.Fatalf("status before line status read=%08X", got)
	}
	if got := b.Read32(0xA4000014); got&1 != 0 {
		t.Fatalf("line status=%08X", got)
	}
	if got := status(); got != 1 {
		t.Fatalf("interrupt identification=%08X", got)
	}
	if got := status(); got != BUS_INT_RIO {
		t.Fatalf("status after interrupt identification=%08X", got)
	}
	b.ModemRX = []byte{pppFlag, 'A'}
	b.modemRead8(0)
	b.modemRead8(0)
	b.Read32(0xA4000014)
	if got := status(); got != BUS_INT_RIO {
		t.Fatalf("status after ordinary byte=%08X", got)
	}
}

func TestPendingModemInterruptSurvivesAcknowledgement(t *testing.T) {
	b := NewBus()
	b.ModemIER, b.ModemRX, b.Asic.RIOIntEnable = 1, []byte{'A'}, 4
	b.updateModemIRQ()
	b.Write32(0xA400018C, 4)
	if b.Asic.RIOIntStat&4 == 0 || b.Asic.BusIntStat&BUS_INT_RIO == 0 {
		t.Fatal("pending receive interrupt was lost")
	}
	b.modemRead8(0)
	b.Write32(0xA400018C, 4)
	if b.Asic.RIOIntStat&4 != 0 || b.Asic.BusIntStat&BUS_INT_RIO != 0 {
		t.Fatal("drained receive interrupt remained asserted")
	}
}
