package main

import (
	"encoding/binary"
	"testing"
	"time"
)

func decodeKeyboardFrame(t *testing.T, transitions []uint16) (byte, bool) {
	t.Helper()
	within := func(i, units, low, high int, space bool) bool {
		duration := int(transitions[i]&0x7FF) * irSampleMicroseconds
		return transitions[i]&irSpace != 0 == space && duration >= units*low && duration <= units*high
	}
	mark := func(i, units int) bool { return within(i, units, 715, 995, false) }
	space := func(i, units int) bool { return within(i, units, 555, 810, true) }
	if !mark(0, 3) || !space(1, 1) || !mark(2, 1) || !space(3, 1) {
		t.Fatalf("frame prefix % X", transitions[:4])
	}
	next, released := 6, true
	if mark(4, 2) {
		if !space(5, 1) || !mark(6, 1) || !space(7, 1) {
			t.Fatalf("press header % X", transitions[:8])
		}
		next, released = 8, false
	} else if !mark(4, 1) || !space(5, 4) {
		t.Fatalf("release header % X", transitions[:6])
	}
	value, count, first := uint32(0), 0, true
	for ; count < 8; next++ {
		remaining, bit := int(transitions[next]&0x7FF)*irSampleMicroseconds-340, uint32(transitions[next]>>11)
		if !first {
			value, count = value>>1|bit<<31, count+1
		}
		for ; remaining >= 771 && count < 9; remaining -= 771 {
			value, count = value>>1|bit<<31, count+1
		}
		first = false
	}
	if count == 8 {
		value = value>>1 | 1<<31
	}
	ones := 0
	for bits := value >> 23; bits != 0; bits >>= 1 {
		ones += int(bits & 1)
	}
	if ones&1 == 0 {
		t.Fatalf("even parity in %#x", value>>23)
	}
	return byte(value >> 23), released
}

func TestKeyboardFramesMatchFirmwareDecoder(t *testing.T) {
	for scancode := 0; scancode < 0x80; scancode++ {
		for _, released := range []bool{false, true} {
			transitions := keyboardIRTransitions(byte(scancode), released)
			if len(transitions) < 8 {
				t.Fatalf("scancode %#x has only %d transitions", scancode, len(transitions))
			}
			if got, up := decodeKeyboardFrame(t, transitions); got != byte(scancode) || up != released {
				t.Fatalf("scancode %#x released=%t decoded as %#x released=%t", scancode, released, got, up)
			}
		}
	}
}

func TestHeldKeyEdgesAndRepeat(t *testing.T) {
	event := make([]byte, 56)
	binary.LittleEndian.PutUint32(event, sdlKeyDownEvent)
	binary.LittleEndian.PutUint32(event[16:], 4)
	held, now := heldKey{}, time.Unix(1, 0)
	if code, up := decodeKeyboardFrame(t, held.event(event, now)[1:]); code != 0x1E || up {
		t.Fatalf("press sent %#x released=%t", code, up)
	}
	event[13] = 1
	if held.event(event, now) != nil || held.repeat(now) != nil || held.repeat(now.Add(keyboardRepeatInterval)) == nil {
		t.Fatal("held key repeat timing")
	}
	event[13] = 0
	binary.LittleEndian.PutUint32(event, sdlKeyUpEvent)
	if code, up := decodeKeyboardFrame(t, held.event(event, now)[1:]); code != 0x1E || !up {
		t.Fatalf("release sent %#x released=%t", code, up)
	}
	if held.repeat(now.Add(time.Hour)) != nil {
		t.Fatal("released key repeated")
	}
}
