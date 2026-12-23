package main

import (
	"encoding/binary"
	"testing"
)

func TestBootROMRepeatsAcrossItsBank(t *testing.T) {
	bus := NewBus()
	bank0, bank1 := make([]byte, 1<<20), make([]byte, 1<<20)
	binary.BigEndian.PutUint16(bank0, 0x1000)
	binary.BigEndian.PutUint16(bank1, 0x0011)
	binary.BigEndian.PutUint16(bank0[1<<20-2:], 0xF94F)
	binary.BigEndian.PutUint16(bank1[1<<20-2:], 0xDAB4)
	bus.LoadBootROM(bank0, bank1)
	for base := uint32(0xBF800000); base != 0xC0000000; base += 2 << 20 {
		if first, last := bus.Read32(base), bus.Read32(base+(2<<20)-4); first != 0x10000011 || last != 0xF94FDAB4 {
			t.Fatalf("copy at 0x%08X starts 0x%08X and ends 0x%08X", base, first, last)
		}
	}
	if got := bus.Read32(0xBF000000); got == 0x10000011 {
		t.Fatal("boot ROM leaked into the other bank")
	}
}
