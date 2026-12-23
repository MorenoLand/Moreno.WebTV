package main

import (
	"encoding/binary"
	"math/rand"
	"testing"
)

func directTestMachine(random *rand.Rand, cycles uint64) *CPU {
	bus := NewBus()
	cpu := NewCPU(bus)
	bus.CPU = cpu
	cpu.StepCycles = cycles
	cpu.PC = 0x80001000
	cpu.COP0[Status] = 0x20408401
	cpu.COP0[Compare] = uint32(random.Intn(40000))
	cpu.COP0[Wired] = uint32(random.Intn(NumTLB))
	cpu.COP0[Random] = uint32(random.Intn(NumTLB))
	opcodes := []uint32{0x00, 0x00, 0x00, 0x00, 0x01, 0x04, 0x05, 0x06, 0x07, 0x14, 0x15, 0x16, 0x17, 0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10, 0x11, 0x11, 0x11, 0x18, 0x19, 0x1C, 0x20, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x28, 0x29, 0x2A, 0x2B, 0x2E, 0x2F, 0x31, 0x37, 0x39, 0x3F}
	functions := []uint32{0x00, 0x02, 0x03, 0x04, 0x06, 0x07, 0x0A, 0x0B, 0x10, 0x11, 0x12, 0x13, 0x18, 0x19, 0x1A, 0x1B, 0x1D, 0x20, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x2A, 0x2B, 0x2C, 0x2D, 0x2E, 0x2F, 0x38, 0x3A, 0x3B, 0x3C, 0x3E, 0x3F}
	regimm := []uint32{0x00, 0x01, 0x02, 0x03, 0x10, 0x11}
	for i := range cpu.Regs {
		cpu.Regs[i] = random.Uint64() >> uint(random.Intn(64))
		if i >= 24 {
			cpu.Regs[i] = uint64(0xFFFFFFFF80400000 + uint64(random.Intn(0x100000))&^7)
		}
	}
	cpu.Regs[0] = 0
	for i := range cpu.FPR {
		cpu.FPR[i] = random.Uint32()
	}
	for offset := uint32(0x1000); offset < 0x9000; offset += 4 {
		op := opcodes[random.Intn(len(opcodes))]
		rs, rt, rd := uint32(random.Intn(32)), uint32(random.Intn(24)), uint32(random.Intn(24))
		inst := op<<26 | rs<<21 | rt<<16 | random.Uint32()&0xFFFF
		switch {
		case op == 0:
			inst = rs<<21 | rt<<16 | rd<<11 | uint32(random.Intn(32))<<6 | functions[random.Intn(len(functions))]
		case op == 1:
			inst = op<<26 | rs<<21 | regimm[random.Intn(len(regimm))]<<16 | uint32(random.Intn(12))
		case op == 0x10:
			inst = op<<26 | rt<<16 | []uint32{Status, EPC, TagLo, Count, Random}[random.Intn(5)]<<11
		case op == 0x11:
			fd, fs, ft := uint32(random.Intn(32)), uint32(random.Intn(32)), uint32(random.Intn(32))
			inst = []uint32{
				op<<26 | rt<<16 | fs<<11,
				op<<26 | 4<<21 | rs<<16 | fs<<11,
				op<<26 | 8<<21 | uint32(random.Intn(4))<<16 | uint32(random.Intn(12)),
				op<<26 | 0x10<<21 | ft<<16 | fs<<11 | fd<<6 | []uint32{0, 1, 2, 3, 4, 5, 6, 7, 0x0C, 0x0D, 0x0E, 0x0F, 0x24}[random.Intn(13)],
				op<<26 | 0x10<<21 | ft<<16 | fs<<11 | 0x30 | uint32(random.Intn(16)),
				op<<26 | 0x14<<21 | fs<<11 | fd<<6 | 0x20,
			}[random.Intn(6)]
		case op == 0x1C:
			inst = op<<26 | rs<<21 | rt<<16 | rd<<11 | uint32(random.Intn(3))
		case op < 8 || op >= 0x14 && op < 0x18:
			inst = op<<26 | rs<<21 | rt<<16 | uint32(random.Intn(12))
		case op >= 0x20:
			inst = op<<26 | uint32(24+random.Intn(8))<<21 | rt<<16 | random.Uint32()&0xFFFC
			if op != 0x23 && op != 0x2B && op != 0x31 && op != 0x39 {
				inst |= uint32(random.Intn(4))
			}
		}
		binary.BigEndian.PutUint32(bus.RAM[offset:], inst)
	}
	return cpu
}

func TestDirectExecutionMatchesStep(t *testing.T) {
	direct, total := 0, 0
	for seed := int64(0); seed < 60; seed++ {
		cycles := uint64(seed%5 + 1)
		want, got := directTestMachine(rand.New(rand.NewSource(seed)), cycles), directTestMachine(rand.New(rand.NewSource(seed)), cycles)
		limits := rand.New(rand.NewSource(seed))
		for count := 0; count < 6000 && got.PC >= 0x80001000 && got.PC < 0x80008F00; {
			steps := got.runDirect(limits.Intn(300) + 1)
			direct += steps
			if steps == 0 {
				steps = 1
				if err := got.Step(); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < steps; i++ {
				if err := want.Step(); err != nil {
					t.Fatal(err)
				}
			}
			count += steps
			total += steps
			if want.Regs != got.Regs || want.FPR != got.FPR || want.FCR31 != got.FCR31 || want.COP0 != got.COP0 || want.HI != got.HI || want.LO != got.LO || want.PC != got.PC || want.DelaySlot != got.DelaySlot || got.DelaySlot && (want.DelayPC != got.DelayPC || want.DelayBranchPC != got.DelayBranchPC) || want.Steps != got.Steps || want.Bus.Asic.Cycles != got.Bus.Asic.Cycles {
				t.Fatalf("seed %d diverged after %d steps: PC 0x%08X want 0x%08X", seed, count, got.PC, want.PC)
			}
		}
		if want.Bus.RAM != got.Bus.RAM {
			t.Fatalf("seed %d RAM differs", seed)
		}
	}
	if direct*2 < total {
		t.Fatalf("only %d of %d steps ran directly", direct, total)
	}
}
