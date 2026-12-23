package main

import (
	"encoding/binary"
	"math/bits"
	"time"
)

const (
	keyboardBitMicroseconds  = 771
	keyboardMarkStretch      = 84
	keyboardGapBits          = 12
	irSampleMicroseconds     = 15
	irSpace                  = 0x0800
	keyboardRepeatInterval   = 110 * time.Millisecond
	sdlKeyUpEvent            = 0x301
	keyboardFramesPerKeyEdge = 2
)

var (
	keyboardPressHeader   = []int{3, 1, 1, 1, 2, 1, 1, 1}
	keyboardReleaseHeader = []int{3, 1, 1, 1, 1, 4}
)

var keyboardScancodes = map[uint32]byte{
	4: 0x1E, 5: 0x20, 6: 0x12, 7: 0x16, 8: 0x17, 9: 0x26, 10: 0x23, 11: 0x7B, 12: 0x77, 13: 0x7E, 14: 0x76, 15: 0x66, 16: 0x7A,
	17: 0x78, 18: 0x67, 19: 0x6F, 20: 0x1F, 21: 0x27, 22: 0x0E, 23: 0x21, 24: 0x7F, 25: 0x22, 26: 0x0F, 27: 0x0A, 28: 0x79, 29: 0x1A,
	30: 0x1D, 31: 0x0D, 32: 0x15, 33: 0x25, 34: 0x24, 35: 0x7C, 36: 0x7D, 37: 0x75, 38: 0x65, 39: 0x6D,
	40: 0x3A, 41: 0x29, 42: 0x39, 43: 0x19, 44: 0x38, 45: 0x6C, 46: 0x74, 47: 0x69, 48: 0x71, 49: 0x3E, 51: 0x6E, 52: 0x6B, 53: 0x04, 54: 0x72, 55: 0x62, 56: 0x68, 57: 0x09,
	79: 0x58, 80: 0x48, 81: 0x50, 82: 0x4B, 88: 0x3A,
	224: 0x2B, 225: 0x31, 226: 0x18, 228: 0x2B, 229: 0x32, 230: 0x28,
}

func keyboardIRTransitions(scancode byte, released bool) []uint16 {
	if scancode > 0x7F {
		return nil
	}
	runs := append([]int(nil), keyboardPressHeader...)
	if released {
		runs = append([]int(nil), keyboardReleaseHeader...)
	}
	frame := uint32(scancode) << 1
	if bits.OnesCount8(scancode)&1 == 0 {
		frame |= 1 << 9
	}
	level := uint32(1)
	for bit := 0; bit < 10; bit++ {
		if next := frame >> bit & 1; next != level {
			runs, level = append(runs, 0), next
		}
		runs[len(runs)-1]++
	}
	if level == 0 {
		runs = append(runs, 0)
	}
	runs[len(runs)-1] += keyboardGapBits
	transitions := make([]uint16, len(runs))
	for i, run := range runs {
		duration, space := run*keyboardBitMicroseconds+keyboardMarkStretch, uint16(0)
		if i&1 != 0 {
			duration, space = duration-2*keyboardMarkStretch, irSpace
		}
		transitions[i] = space | uint16((duration+irSampleMicroseconds/2)/irSampleMicroseconds)
	}
	return transitions
}

func keyboardKeyEdge(scancode byte, released bool) []uint16 {
	transitions := []uint16{0x0BE8}
	for frame := 0; frame < keyboardFramesPerKeyEdge; frame++ {
		transitions = append(transitions, keyboardIRTransitions(scancode, released)...)
	}
	return transitions
}

type heldKey struct {
	scancode byte
	repeatAt time.Time
}

func (h *heldKey) event(event []byte, now time.Time) []uint16 {
	if len(event) < 24 || event[13] != 0 {
		return nil
	}
	kind := binary.LittleEndian.Uint32(event[:4])
	scancode, ok := keyboardScancodes[binary.LittleEndian.Uint32(event[16:20])]
	if !ok || kind != sdlKeyDownEvent && kind != sdlKeyUpEvent {
		return nil
	}
	if kind == sdlKeyDownEvent {
		h.scancode, h.repeatAt = scancode, now.Add(keyboardRepeatInterval)
	} else if h.scancode == scancode {
		h.scancode = 0
	}
	return keyboardKeyEdge(scancode, kind == sdlKeyUpEvent)
}

func (h *heldKey) repeat(now time.Time) []uint16 {
	if h.scancode == 0 || now.Before(h.repeatAt) {
		return nil
	}
	h.repeatAt = now.Add(keyboardRepeatInterval)
	return keyboardKeyEdge(h.scancode, false)
}
