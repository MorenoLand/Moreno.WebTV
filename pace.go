package main

import (
	"math"
	"time"
)

const (
	paceSteps     = 100_000
	paceDecay     = 0.9
	paceMargin    = 1.15
	paceMaxCycles = 16
)

type clockPace struct {
	step           int
	at             time.Time
	waited         time.Duration
	steps, seconds float64
	cycles         uint64
}

func (p *clockPace) stepCycles(step int, now time.Time, waited time.Duration) uint64 {
	if p.at.IsZero() {
		p.step, p.at, p.waited, p.cycles = step, now, waited, 1
		return p.cycles
	}
	if step-p.step < paceSteps {
		return p.cycles
	}
	p.steps = p.steps*paceDecay + float64(step-p.step)
	p.seconds = p.seconds*paceDecay + max(0, (now.Sub(p.at)-(waited-p.waited)).Seconds())
	p.step, p.at, p.waited = step, now, waited
	p.cycles = uint64(min(paceMaxCycles, max(1, math.Ceil(audioClockCycles*paceMargin*p.seconds/p.steps))))
	return p.cycles
}
