package main

import (
	"math"
	"testing"
)

func floatTestCPU(program ...uint32) *CPU {
	bus := NewBus()
	cpu := NewCPU(bus)
	bus.CPU = cpu
	cpu.PC, cpu.COP0[Status] = 0x80001000, statusCU1
	for i, inst := range program {
		bus.Write32(0x80001000+uint32(i)*4, inst)
	}
	return cpu
}

func runFloatTest(t *testing.T, cpu *CPU, steps int) {
	t.Helper()
	for range steps {
		if err := cpu.Step(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFloatScalesAndStoresSample(t *testing.T) {
	cpu := floatTestCPU(0x44821000, 0x468010A0, 0xC4800000, 0x46020000, 0x46001082, 0xE4800004, 0x4600108D, 0x44031000)
	cpu.Regs[2], cpu.Regs[4] = 0xFFFFFFFFFFFFFFFD, 0xFFFFFFFF80002000
	cpu.Bus.Write32(0x80002000, math.Float32bits(1.5))
	runFloatTest(t, cpu, 8)
	if got := math.Float32frombits(cpu.Bus.Read32(0x80002004)); got != -1.5 {
		t.Fatalf("stored %v", got)
	}
	if got := int32(cpu.Regs[3]); got != 4 {
		t.Fatalf("truncated product %d", got)
	}
}

func TestFloatBranchFollowsComparison(t *testing.T) {
	for _, test := range []struct {
		a, b float32
		want uint32
	}{{1, 2, 0x80001010}, {2, 1, 0x8000100C}, {float32(math.NaN()), 1, 0x8000100C}} {
		cpu := floatTestCPU(0x4602003C, 0x45030002, 0, 0, 0)
		cpu.FPR[0], cpu.FPR[2] = math.Float32bits(test.a), math.Float32bits(test.b)
		runFloatTest(t, cpu, 2)
		if cpu.DelaySlot {
			runFloatTest(t, cpu, 1)
		}
		if cpu.PC != test.want {
			t.Fatalf("%v < %v continued at 0x%08X want 0x%08X", test.a, test.b, cpu.PC, test.want)
		}
	}
}

func TestFloatWordConversionRounding(t *testing.T) {
	for mode, want := range []int32{-2, -2, -2, -3} {
		if got := int32(floatToWord(-2.5, uint32(mode))); got != want {
			t.Fatalf("mode %d gave %d want %d", mode, got, want)
		}
	}
	if floatToWord(float32(math.Inf(1)), 0) != math.MaxInt32 || floatToWord(float32(math.NaN()), 1) != math.MaxInt32 {
		t.Fatal("invalid conversion result")
	}
}

func TestFloatUnusableRaisesException(t *testing.T) {
	cpu := floatTestCPU(0x44821000)
	cpu.COP0[Status] = 0
	runFloatTest(t, cpu, 1)
	if cpu.PC != 0x80000180 || cpu.COP0[Cause]&0x3000007C != 0x1000002C || cpu.COP0[EPC] != 0x80001000 {
		t.Fatalf("PC 0x%08X cause 0x%08X EPC 0x%08X", cpu.PC, cpu.COP0[Cause], cpu.COP0[EPC])
	}
}

func TestMultiplyAddKeepsFullAccumulator(t *testing.T) {
	cpu := floatTestCPU(0x70430000, 0x70430000, 0x70430001)
	cpu.Regs[2], cpu.Regs[3] = 0x40000000, 0x10
	runFloatTest(t, cpu, 3)
	if cpu.HI != 0xC || cpu.LO != 0 {
		t.Fatalf("accumulator 0x%X:0x%X", cpu.HI, cpu.LO)
	}
}
