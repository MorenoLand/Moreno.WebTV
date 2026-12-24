package main

import (
	"bytes"
	"testing"
)

func TestAudioDMADoubleBuffersAndInterruptsWhenExhausted(t *testing.T) {
	b := NewBus()
	var played []uint32
	b.Asic.AudioOut.play = func(buffer audioBuffer) { played = append(played, buffer.start) }
	b.Write32(0xA4000070, audioOutputDone)
	b.Write32(0xA4002014, 0x800)
	b.Write32(0xA4002018, 0)
	b.Write32(0xA4002010, 0x1000)
	b.Write32(0xA400201C, 6)
	if got := b.Read32(0xA400201C); got != audioDMAEnable {
		t.Fatalf("control after first buffer=%X", got)
	}
	b.Write32(0xA4002010, 0x2000)
	b.Write32(0xA400201C, 6)
	if got := b.Read32(0xA400201C); got != audioDMAEnable|audioDMANextValid {
		t.Fatalf("control with queued buffer=%X", got)
	}
	period := audioBuffer{size: 0x800}.cycles()
	b.Asic.Tick(period / 2)
	if count := b.Read32(0xA400200C); count < 0x3F0 || count > 0x400 || b.Asic.PendingIP2() {
		t.Fatalf("count=%X pending=%t", count, b.Asic.PendingIP2())
	}
	b.Asic.Tick(period - period/2)
	if got := b.Read32(0xA4002000); got != 0x2000 || b.Read32(0xA4000008)&BUS_INT_AUDIO == 0 || !b.Asic.PendingIP2() {
		t.Fatalf("second buffer=%X status=%X", got, b.Read32(0xA4000008))
	}
	b.Write32(0xA4000168, audioOutputDone)
	if b.Read32(0xA4000008)&BUS_INT_AUDIO != 0 || b.Asic.PendingIP2() {
		t.Fatal("audio interrupt was not acknowledged")
	}
	b.Asic.Tick(period)
	if got := b.Read32(0xA400201C); got != 0 || len(played) != 2 || played[0] != 0x1000 || played[1] != 0x2000 {
		t.Fatalf("control=%X played=%X", got, played)
	}
}

func TestAudioSamplesExpandToStereo16(t *testing.T) {
	b := NewBus()
	copy(b.RAM[0x100:], []byte{0x12, 0x34, 0x56, 0x78})
	for config, want := range map[uint32][]byte{0: {0x12, 0x34, 0x56, 0x78}, audioMono: {0x12, 0x34, 0x12, 0x34, 0x56, 0x78, 0x56, 0x78}, audioEightBit: {0x12, 0, 0x34, 0, 0x56, 0, 0x78, 0}, audioMono | audioEightBit: {0x12, 0, 0x12, 0, 0x34, 0, 0x34, 0, 0x56, 0, 0x56, 0, 0x78, 0, 0x78, 0}} {
		if got := b.audioSamples(audioBuffer{start: 0x100, size: 4, config: config}); !bytes.Equal(got, want) {
			t.Fatalf("config=%d samples=% X", config, got)
		}
	}
}
