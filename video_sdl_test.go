package main

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestSDLRemotePowerInput(t *testing.T) {
	event := make([]byte, 56)
	binary.LittleEndian.PutUint32(event[:4], sdlKeyDownEvent)
	binary.LittleEndian.PutUint32(event[20:24], sdlKeyF1)
	if command, ok := sdlRemoteCommand(event); !ok || command != 0x2E {
		t.Fatalf("Power command=%#x, %t", command, ok)
	}
	event[13] = 1
	if _, ok := sdlRemoteCommand(event); ok {
		t.Fatal("key repeat emitted Power")
	}
	event[13] = 0
	binary.LittleEndian.PutUint32(event[:4], sdlKeyDownEvent+1)
	if _, ok := sdlRemoteCommand(event); ok {
		t.Fatal("key release emitted Power")
	}
	binary.LittleEndian.PutUint32(event[:4], sdlKeyDownEvent)
	binary.LittleEndian.PutUint32(event[20:24], 'a')
	if _, ok := sdlRemoteCommand(event); ok {
		t.Fatal("unrelated key emitted Power")
	}
	if _, ok := sdlRemoteCommand(event[:8]); ok {
		t.Fatal("short event emitted Power")
	}
}

func TestVideoGeometryMatchesFirmwareFrameSize(t *testing.T) {
	if got := videoWidth * videoHeight * 2; got != 0x72D80 {
		t.Fatalf("YUY2 frame size=0x%X, want firmware VID_NSIZE 0x72D80", got)
	}
}

func TestGuestPresentationPreservesSplashReference(t *testing.T) {
	splash := []byte{16, 128, 16, 128}
	frames := stableVideoFrame{presented: append([]byte(nil), splash...)}
	guest := []byte{80, 128, 80, 128}
	start := time.Unix(0, 0)
	frames.update(guest, start)
	data := frames.update(guest, start.Add(videoStableDuration))
	if !bytes.Equal(splash, []byte{16, 128, 16, 128}) {
		t.Fatal("guest presentation overwrote the splash reference")
	}
	if !bytes.Equal(data, guest) || bytes.Equal(data, splash) {
		t.Fatal("presented guest pixels cannot be distinguished from the splash")
	}
}

func TestStableVideoFrameAcceptsChangingValidScanout(t *testing.T) {
	splash := []byte{16, 128, 16, 128}
	frames := stableVideoFrame{presented: splash}
	start := time.Unix(0, 0)
	partial := []byte{32, 128, 16, 128}
	complete := []byte{32, 128, 32, 128}
	if got := frames.update(partial, start); !bytes.Equal(got, splash) {
		t.Fatalf("partial redraw was presented: %v", got)
	}
	if got := frames.update(complete, start.Add(videoStableDuration)); !bytes.Equal(got, complete) {
		t.Fatalf("changing valid scanout was withheld: %v", got)
	}
	if got := frames.update(complete, start.Add(2*videoStableDuration)); !bytes.Equal(got, complete) {
		t.Fatalf("stable redraw was not presented: %v", got)
	}
}

func TestStableVideoFramePresentsFiftyMillisecondAnimation(t *testing.T) {
	splash := []byte{16, 128, 16, 128}
	frames := stableVideoFrame{presented: splash}
	start := time.Unix(0, 0)
	for step := 0; step <= 12; step++ {
		frame := []byte{byte(32 + step), 128, byte(32 + step), 128}
		got := frames.update(frame, start.Add(time.Duration(step)*50*time.Millisecond))
		want := frame
		if step < 3 {
			want = splash
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("animation step %d displayed %v, want %v", step, got, want)
		}
	}
}

func TestStableVideoFrameRejectsMagentaScratchBuffer(t *testing.T) {
	splash := []byte{16, 128, 16, 128}
	frames := stableVideoFrame{presented: splash}
	start := time.Unix(0, 0)
	magenta := bytes.Repeat([]byte{140, 202, 140, 192}, 64)
	frames.update(magenta, start)
	if got := frames.update(magenta, start.Add(2*videoStableDuration)); !bytes.Equal(got, splash) {
		t.Fatalf("magenta scratch buffer was presented: %v", got[:4])
	}
}

func TestStableVideoFrameRejectsMostlyBlankScanout(t *testing.T) {
	splash := []byte{16, 128, 16, 128}
	frames := stableVideoFrame{presented: splash}
	start := time.Unix(0, 0)
	blank := bytes.Repeat([]byte{16, 128, 16, 128}, 64)
	frames.update(blank, start)
	if got := frames.update(blank, start.Add(2*videoStableDuration)); !bytes.Equal(got, splash) {
		t.Fatalf("blank scanout was presented: %v", got[:4])
	}
}

func TestStableVideoFrameRejectsTopBandOnlyScanout(t *testing.T) {
	splash := []byte{16, 128, 16, 128}
	frames := stableVideoFrame{presented: splash}
	start := time.Unix(0, 0)
	static := bytes.Repeat([]byte{80, 202, 80, 192}, 6)
	static = append(static, bytes.Repeat([]byte{16, 128, 16, 128}, 58)...)
	frames.update(static, start)
	if got := frames.update(static, start.Add(2*videoStableDuration)); !bytes.Equal(got, splash) {
		t.Fatalf("top-band scanout was presented: %v", got[:4])
	}
}

func TestStableVideoFramePresentsMostlyBlackAnimation(t *testing.T) {
	splash := bytes.Repeat([]byte{80, 128, 80, 128}, 32*100)
	frames := stableVideoFrame{presented: append([]byte(nil), splash...)}
	start := time.Unix(0, 0)
	for step := 0; step <= 12; step++ {
		frame := append(bytes.Repeat([]byte{byte(40 + step), 90, byte(40 + step), 150}, 32*8), bytes.Repeat([]byte{16, 128, 16, 128}, 32*92)...)
		got := frames.update(frame, start.Add(time.Duration(step)*50*time.Millisecond))
		if step >= 3 && !bytes.Equal(got, frame) {
			t.Fatalf("animation step %d with 8%% lit pixels was withheld", step)
		}
	}
}

func TestVideoFrameBytesUsesActiveVideoDMA(t *testing.T) {
	bus := NewBus()
	bus.RAM[0x1000] = 0x55
	bus.Asic.Write(0x300C, 0x80001000)
	bus.Asic.Write(0x3010, videoWidth*videoHeight*2)
	bus.Asic.Write(0x3014, 0x1F)
	data, ok := videoFrameBytes(bus)
	if !ok {
		t.Fatal("armed video frame should fit in RAM")
	}
	if len(data) != videoWidth*videoHeight*2 || data[0] != bus.RAM[0x1000] {
		t.Fatal("frame data does not start at the active video buffer")
	}
}

func TestVideoFrameBytesRejectsResetVIDNStart(t *testing.T) {
	bus := NewBus()
	if _, ok := videoFrameBytes(bus); ok {
		t.Fatal("reset VID_NSTART must not expose low RAM as video")
	}
}

func TestAltEnterTogglesFullscreenWithoutReachingGuest(t *testing.T) {
	key := func(kind, scancode uint32, modifiers uint16, repeat byte) []byte {
		event := make([]byte, 56)
		binary.LittleEndian.PutUint32(event[:4], kind)
		binary.LittleEndian.PutUint32(event[16:20], scancode)
		binary.LittleEndian.PutUint16(event[24:26], modifiers)
		event[13] = repeat
		return event
	}
	toggle := hotkey{scancodes: []uint32{sdlScancodeReturn, sdlScancodeKeypadEnter}, modifiers: []uint16{sdlModifierAlt}}
	for i, step := range []struct {
		event                         []byte
		toggled, consumed, fullscreen bool
	}{
		{key(sdlKeyDownEvent, sdlScancodeReturn, 0, 0), false, false, false},
		{key(sdlKeyUpEvent, sdlScancodeReturn, 0, 0), false, false, false},
		{key(sdlKeyDownEvent, sdlScancodeReturn, 0x100, 0), true, true, true},
		{key(sdlKeyDownEvent, sdlScancodeReturn, 0x100, 1), false, true, true},
		{key(sdlKeyUpEvent, sdlScancodeReturn, 0, 0), false, true, true},
		{key(sdlKeyDownEvent, 4, 0x100, 0), false, false, true},
		{key(sdlKeyDownEvent, sdlScancodeKeypadEnter, 0x200, 0), true, true, false},
		{key(sdlKeyUpEvent, sdlScancodeKeypadEnter, 0x200, 0), false, true, false},
		{key(sdlKeyDownEvent, sdlScancodeReturn, 0, 0), false, false, false},
	} {
		if toggled, consumed := toggle.event(step.event); toggled != step.toggled || consumed != step.consumed || toggle.on != step.fullscreen {
			t.Fatalf("step %d toggled=%v consumed=%v fullscreen=%v", i, toggled, consumed, toggle.on)
		}
	}
}

func TestF2ChangesPictureShapeAndNotPower(t *testing.T) {
	event := make([]byte, 56)
	binary.LittleEndian.PutUint32(event[:4], sdlKeyDownEvent)
	binary.LittleEndian.PutUint32(event[20:24], sdlKeyF2)
	if !sdlKeyPressed(event, sdlKeyF2) {
		t.Fatal("F2 press not recognized")
	}
	if _, ok := sdlRemoteCommand(event); ok {
		t.Fatal("F2 emitted Power")
	}
	event[13] = 1
	if sdlKeyPressed(event, sdlKeyF2) {
		t.Fatal("key repeat changed the picture shape")
	}
	if width, height := pictureSize(true); width != 0 || height != 0 {
		t.Fatalf("stretched picture is limited to %dx%d", width, height)
	}
	if width, height := pictureSize(false); width*3 != height*4 {
		t.Fatalf("picture %dx%d is not 4:3", width, height)
	}
}
