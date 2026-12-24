package main

import (
	"encoding/binary"
	"image/color"
	"math"
	"testing"
	"time"
)

func profileKey(kind, scancode uint32, modifiers uint16) []byte {
	event := make([]byte, 56)
	binary.LittleEndian.PutUint32(event[:4], kind)
	binary.LittleEndian.PutUint32(event[16:20], scancode)
	binary.LittleEndian.PutUint16(event[24:26], modifiers)
	return event
}

func TestProfilerHotkeyNeedsCtrlAndShift(t *testing.T) {
	key := hotkey{scancodes: []uint32{sdlScancodeBracket}, modifiers: []uint16{sdlModifierCtrl, sdlModifierShift}}
	for i, step := range []struct {
		kind                  uint32
		modifiers             uint16
		toggled, consumed, on bool
	}{
		{sdlKeyDownEvent, 0, false, false, false},
		{sdlKeyDownEvent, 0x40, false, false, false},
		{sdlKeyDownEvent, 0x01, false, false, false},
		{sdlKeyDownEvent, 0x41, true, true, true},
		{sdlKeyUpEvent, 0, false, true, true},
		{sdlKeyUpEvent, 0, false, false, true},
		{sdlKeyDownEvent, 0x82, true, true, false},
	} {
		if toggled, consumed := key.event(profileKey(step.kind, sdlScancodeBracket, step.modifiers)); toggled != step.toggled || consumed != step.consumed || key.on != step.on {
			t.Fatalf("step %d toggled=%v consumed=%v on=%v", i, toggled, consumed, key.on)
		}
	}
}

func profileFixture() (*profiler, time.Time) {
	p, start := &profiler{}, time.Unix(100, 0)
	p.activate(true, start)
	now, tick := start, start
	for i := 0; i < 300; i++ {
		span := profileSpan{took: 16 * time.Millisecond}
		span.phases[frameWait] = 16 * time.Millisecond
		if i == 200 {
			span.took += 48 * time.Millisecond
			span.phases[frameCapture] = 48 * time.Millisecond
		}
		now = now.Add(span.took)
		span.at = now
		p.frame(span, i%3 == 0)
	}
	for i := 0; i <= 242; i++ {
		p.tick(tick, time.Duration(i)*5*time.Millisecond)
		tick = tick.Add(20 * time.Millisecond)
	}
	for i := 0; i <= 480; i++ {
		pc := uint32(0x80500010 + i%4/3*0x1000)
		p.sample(cpuSample{start.Add(time.Duration(i) * 10 * time.Millisecond), i * paceSteps, i * paceSteps / 2, uint64(i) * audioClockCycles / 200, 4, time.Duration(i) * 2 * time.Millisecond, pc})
	}
	return p, now
}

func TestProfilerMeasuresRatesAndWorstFrames(t *testing.T) {
	p, now := profileFixture()
	r := p.report(now)
	near := func(name string, got, want, tolerance float64) {
		if math.Abs(got-want) > tolerance {
			t.Errorf("%s=%.2f, want %.2f", name, got, want)
		}
	}
	near("fps", r.fps.rate, 62.5, 0.1)
	near("worst frame", r.fps.worst, 64, 0.01)
	near("1% low", r.fps.low, 3/(0.064+0.016+0.016), 0.1)
	near("tps", r.tps.rate, 50, 1)
	near("average tick", r.tps.average, 20, 0.01)
	near("pictures", r.pictures, 21, 1)
	near("speed", r.speed, 0.5, 0.01)
	near("mips", r.mips, 10, 0.1)
	near("direct", r.direct, 0.5, 0.01)
	near("audio wait", r.waiting, 0.2, 0.01)
	if len(r.worstFrames) != 3 || r.worstFrames[0].took != 64*time.Millisecond || frameCause(r.worstFrames[0]) != "capture 48.0  wait 16.0" {
		t.Errorf("worst frames %+v", r.worstFrames)
	}
	if r.worstTicks[0].waited != 5*time.Millisecond {
		t.Errorf("worst tick audio wait %v", r.worstTicks[0].waited)
	}
	if len(r.code) != 2 || r.code[0].pc != 0x80500000 || math.Abs(r.code[0].share-0.75) > 0.01 {
		t.Errorf("code shares %+v", r.code)
	}
	if later := p.report(now.Add(time.Minute)); later.fps.rate != 0 || len(later.frames) != 0 {
		t.Errorf("stalled profile still reports %+v", later.fps)
	}
}

func TestProfilerRecordsOnlyWhileActive(t *testing.T) {
	p, now := profileFixture()
	p.activate(false, now)
	p.tick(now, 0)
	p.frame(profileSpan{at: now, took: time.Millisecond}, true)
	if len(p.frames)+len(p.ticks)+len(p.samples)+len(p.pictures) != 0 {
		t.Fatal("inactive profiler kept data")
	}
}

func TestVideoFieldsAreProfiledAsTicks(t *testing.T) {
	bus := NewBus()
	bus.Profile.activate(true, time.Now())
	for i := 0; i < 4; i++ {
		bus.Asic.advanceVideo()
	}
	if len(bus.Profile.ticks) != 3 {
		t.Fatalf("%d ticks recorded for 4 fields", len(bus.Profile.ticks))
	}
}

func TestProfileOverlayFitsItsPanel(t *testing.T) {
	p, now := profileFixture()
	overlay := profileOverlay{}
	if !overlay.refresh(p, now, 380*time.Millisecond) || overlay.refresh(p, now.Add(overlayRefresh/2), 0) {
		t.Fatal("overlay refresh interval is wrong")
	}
	lit := 0
	for y := 0; y < overlayHeight; y++ {
		for x := 0; x < overlayWidth; x++ {
			if overlay.image.RGBAAt(x, y) == (color.RGBA{0, 0, 0, 208}) {
				continue
			}
			lit++
			if x < 6 || y < 4 || x >= overlayWidth-6 || y >= overlayHeight-4 {
				t.Fatalf("overlay drew into its margin at %d,%d", x, y)
			}
		}
	}
	if lit < 5000 {
		t.Fatalf("overlay drew only %d pixels", lit)
	}
	if small, large := overlayPlacement(videoWidth, videoHeight), overlayPlacement(2560, 1369); small != [4]int32{8, 8, overlayWidth, overlayHeight} || large != [4]int32{16, 16, 2 * overlayWidth, 2 * overlayHeight} {
		t.Fatalf("placement small=%v large=%v", small, large)
	}
}
