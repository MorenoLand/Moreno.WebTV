package main

import (
	"testing"
	"time"
)

func TestClockPaceMatchesHostSpeed(t *testing.T) {
	for _, test := range []struct {
		stepsPerSecond float64
		waitedShare    float64
		want           uint64
	}{{400e6, 0, 1}, {48e6, 0, 5}, {24e6, 0.5, 5}, {1e6, 0, paceMaxCycles}} {
		pace, now, waited := clockPace{}, time.Unix(1, 0), time.Duration(0)
		cycles := pace.stepCycles(0, now, waited)
		if cycles != 1 {
			t.Fatalf("initial cycles per step %d", cycles)
		}
		for step := paceSteps; step <= 50*paceSteps; step += paceSteps {
			elapsed := time.Duration(paceSteps / test.stepsPerSecond * float64(time.Second))
			now, waited = now.Add(elapsed), waited+time.Duration(float64(elapsed)*test.waitedShare)
			cycles = pace.stepCycles(step, now, waited)
		}
		if cycles != test.want {
			t.Fatalf("%.0f steps per second waiting %.1f: %d cycles per step, want %d", test.stepsPerSecond, test.waitedShare, cycles, test.want)
		}
	}
}

func TestStepCyclesAdvanceEveryClockTogether(t *testing.T) {
	bus := NewBus()
	cpu := bus.CPU
	if cpu == nil {
		cpu = NewCPU(bus)
		bus.CPU = cpu
	}
	cpu.PC = 0x80001000
	cpu.StepCycles = 5
	cycles, count := bus.Asic.Cycles, cpu.COP0[Count]
	for i := 0; i < 1001; i++ {
		if err := cpu.Step(); err != nil {
			t.Fatal(err)
		}
	}
	if got := bus.Asic.Cycles - cycles; got != 5005 {
		t.Fatalf("machine clock advanced %d cycles", got)
	}
	if got := cpu.COP0[Count] - count; got != 2502 {
		t.Fatalf("Count advanced %d", got)
	}
}
