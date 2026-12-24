package main

import (
	"encoding/binary"
	"testing"
)

func compiledTestMachine(code ...uint32) *CPU {
	bus := NewBus()
	cpu := NewCPU(bus)
	bus.CPU = cpu
	cpu.PC, cpu.COP0[Status] = 0x80001000, 0x20408401
	bus.Asic.NextEvent = 1 << 40
	for i, inst := range code {
		binary.BigEndian.PutUint32(bus.RAM[0x1000+i*4:], inst)
	}
	return cpu
}

var checksumLoop = []uint32{
	0x3C048040, 0x24050400, 0x00001025, 0x8C830000, 0x00431021, 0x24A5FFFF, 0x00031A02, 0x00431026, 0xAC820000, 0x14A0FFF9, 0x24840004, 0x08000400, 0x00000000,
}

func TestCompiledCodeRunsTheLoopItself(t *testing.T) {
	cpu := compiledTestMachine(checksumLoop...)
	if ran := cpu.runCompiled(10000); ran < 10000-compiledBlockSteps || ran > 10000 {
		t.Fatalf("compiled code ran %d of 10000 steps", ran)
	}
}

func TestCompiledCodeFollowsRewrittenInstructions(t *testing.T) {
	cpu := compiledTestMachine(0x24420001, 0x08000400, 0x00000000)
	cpu.runDirect(300)
	if cpu.Regs[2] != 100 {
		t.Fatalf("v0=%d after 100 passes", cpu.Regs[2])
	}
	binary.BigEndian.PutUint32(cpu.Bus.RAM[0x1000:], 0x24420010)
	cpu.runDirect(300)
	if cpu.Regs[2] != 1700 {
		t.Fatalf("v0=%d after the increment became 16", cpu.Regs[2])
	}
}

func TestCompiledLoadsReadROM(t *testing.T) {
	cpu := compiledTestMachine(0x3C049F00, 0x8C820010, 0x84830010, 0x90850013, 0x8C860012, 0x00000000)
	binary.BigEndian.PutUint32(cpu.Bus.ROM[0x10:], 0x89ABCDEF)
	if ran := cpu.runDirect(6); ran != 4 || cpu.PC != 0x80001010 {
		t.Fatalf("ran %d steps to 0x%08X, want 4 before the unaligned load", ran, cpu.PC)
	}
	if cpu.Regs[2] != 0xFFFFFFFF89ABCDEF || cpu.Regs[3] != 0xFFFFFFFFFFFF89AB || cpu.Regs[5] != 0xEF {
		t.Fatalf("ROM loads v0=%X v1=%X a1=%X", cpu.Regs[2], cpu.Regs[3], cpu.Regs[5])
	}
}

func TestCompiledDeviceAccessInDelaySlotIsLeftToStep(t *testing.T) {
	cpu := compiledTestMachine(0x3C04A400, 0x10000004, 0x8C820000)
	if ran := cpu.runDirect(10); ran != 2 || !cpu.DelaySlot || cpu.PC != 0x80001008 || cpu.DelayPC != 0x80001018 || cpu.DelayBranchPC != 0x80001004 {
		t.Fatalf("ran %d PC=0x%08X delay=%v target=0x%08X branch=0x%08X", ran, cpu.PC, cpu.DelaySlot, cpu.DelayPC, cpu.DelayBranchPC)
	}
}

func TestCompiledClockReadsMatchStep(t *testing.T) {
	code := []uint32{0x3C04A400, 0x8C820048, 0x00431821, 0x8C850048, 0x00A23023, 0x1000FFFB, 0x8C870048}
	want, got := compiledTestMachine(code...), compiledTestMachine(code...)
	want.StepCycles, got.StepCycles = 3, 3
	for _, steps := range []int{1, 9, 2, 200, 37} {
		for left := steps; left != 0; left-- {
			if ran := got.runDirect(left); ran != 0 {
				left -= ran - 1
			} else if err := got.Step(); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < steps; i++ {
			if err := want.Step(); err != nil {
				t.Fatal(err)
			}
		}
		if want.Regs != got.Regs || want.PC != got.PC || want.Bus.Asic.Cycles != got.Bus.Asic.Cycles {
			t.Fatalf("after %d steps registers\n%X\nwant\n%X", steps, got.Regs, want.Regs)
		}
	}
}

func TestCompiledClockReadsStayInCompiledCode(t *testing.T) {
	cpu := compiledTestMachine(0x3C04A400, 0x8C820048, 0x00431821, 0x1000FFFD, 0x00000000)
	if ran := cpu.runCompiled(5000); ran < 5000-compiledBlockSteps {
		t.Fatalf("compiled code ran %d of 5000 steps", ran)
	}
}

func TestCompiledCodeStartsOverWhenFull(t *testing.T) {
	cpu := compiledTestMachine(checksumLoop...)
	cpu.runDirect(1000)
	guestCode.used = len(guestCode.memory) - 1
	cpu.PC, cpu.DelaySlot = 0x80001004, false
	if ran := cpu.runDirect(1000); ran != 1000 || guestCode.used > len(guestCode.memory)/2 {
		t.Fatalf("ran %d steps with %d bytes used", ran, guestCode.used)
	}
}

func BenchmarkDirectExecution(b *testing.B) {
	cpu := compiledTestMachine(checksumLoop...)
	for done := 0; done < b.N; {
		cpu.Bus.Asic.NextEvent = cpu.Bus.Asic.Cycles + 1<<20
		done += cpu.runDirect(100000)
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds()/1e6, "MIPS")
}
