package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"os"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	sdlInitVideo           = 0x00000020
	sdlInitAudio           = 0x00000010
	sdlAudioS16MSB         = 0x9010
	audioQueueLimit        = audioSampleRate * 4 / 5
	audioQueueStart        = audioSampleRate * 4 / 10
	audioTailWait          = 100 * time.Millisecond
	sdlWindowShown         = 0x00000004
	sdlWindowResizable     = 0x00000020
	sdlWindowFullscreen    = 0x00001001
	sdlRendererAccelerated = 0x00000002
	sdlTextureStreaming    = 1
	sdlPixelFormatYUY2     = 0x32595559
	sdlQuitEvent           = 0x100
	sdlKeyDownEvent        = 0x300
	sdlKeyF1               = 1<<30 | 58
	sdlKeyF2               = 1<<30 | 59
	sdlScancodeReturn      = 40
	sdlScancodeKeypadEnter = 88
	sdlScancodeBracket     = 48
	sdlModifierShift       = 0x0003
	sdlModifierCtrl        = 0x00C0
	sdlModifierAlt         = 0x0300
	sdlPixelFormatABGR8888 = 0x16762004
	sdlBlendModeBlend      = 1
	videoStableDuration    = 150 * time.Millisecond
)

type stableVideoFrame struct {
	changes   int
	candidate []byte
	presented []byte
	since     time.Time
}

type hotkey struct {
	scancodes []uint32
	modifiers []uint16
	held      uint32
	on        bool
}

type sdl2 struct {
	init             func(uint32) int32
	quit             func()
	getError         func() *byte
	createWindow     func(*byte, int32, int32, int32, int32, uint32) unsafe.Pointer
	destroyWindow    func(unsafe.Pointer)
	createRenderer   func(unsafe.Pointer, int32, uint32) unsafe.Pointer
	destroyRenderer  func(unsafe.Pointer)
	createTexture    func(unsafe.Pointer, uint32, int32, int32, int32) unsafe.Pointer
	destroyTexture   func(unsafe.Pointer)
	updateTexture    func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, int32) int32
	renderClear      func(unsafe.Pointer) int32
	renderCopy       func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) int32
	renderPresent    func(unsafe.Pointer)
	setLogicalSize   func(unsafe.Pointer, int32, int32) int32
	setFullscreen    func(unsafe.Pointer, uint32) int32
	setHint          func(*byte, *byte) int32
	setBlendMode     func(unsafe.Pointer, int32) int32
	setScaleMode     func(unsafe.Pointer, int32) int32
	outputSize       func(unsafe.Pointer, *int32, *int32) int32
	waitEventTimeout func(unsafe.Pointer, int32) int32
	openAudioDevice  func(*byte, int32, unsafe.Pointer, unsafe.Pointer, int32) uint32
	pauseAudioDevice func(uint32, int32)
	queueAudio       func(uint32, unsafe.Pointer, uint32) int32
	queuedAudioSize  func(uint32) uint32
	closeAudioDevice func(uint32)
}

func loadSDL2() (*sdl2, error) {
	lib, err := syscall.LoadLibrary(sdl2DLLPath())
	if err != nil {
		return nil, err
	}
	s := &sdl2{}
	purego.RegisterLibFunc(&s.init, uintptr(lib), "SDL_Init")
	purego.RegisterLibFunc(&s.quit, uintptr(lib), "SDL_Quit")
	purego.RegisterLibFunc(&s.getError, uintptr(lib), "SDL_GetError")
	purego.RegisterLibFunc(&s.createWindow, uintptr(lib), "SDL_CreateWindow")
	purego.RegisterLibFunc(&s.destroyWindow, uintptr(lib), "SDL_DestroyWindow")
	purego.RegisterLibFunc(&s.createRenderer, uintptr(lib), "SDL_CreateRenderer")
	purego.RegisterLibFunc(&s.destroyRenderer, uintptr(lib), "SDL_DestroyRenderer")
	purego.RegisterLibFunc(&s.createTexture, uintptr(lib), "SDL_CreateTexture")
	purego.RegisterLibFunc(&s.destroyTexture, uintptr(lib), "SDL_DestroyTexture")
	purego.RegisterLibFunc(&s.updateTexture, uintptr(lib), "SDL_UpdateTexture")
	purego.RegisterLibFunc(&s.renderClear, uintptr(lib), "SDL_RenderClear")
	purego.RegisterLibFunc(&s.renderCopy, uintptr(lib), "SDL_RenderCopy")
	purego.RegisterLibFunc(&s.renderPresent, uintptr(lib), "SDL_RenderPresent")
	purego.RegisterLibFunc(&s.setLogicalSize, uintptr(lib), "SDL_RenderSetLogicalSize")
	purego.RegisterLibFunc(&s.setFullscreen, uintptr(lib), "SDL_SetWindowFullscreen")
	purego.RegisterLibFunc(&s.setHint, uintptr(lib), "SDL_SetHint")
	purego.RegisterLibFunc(&s.setBlendMode, uintptr(lib), "SDL_SetTextureBlendMode")
	purego.RegisterLibFunc(&s.setScaleMode, uintptr(lib), "SDL_SetTextureScaleMode")
	purego.RegisterLibFunc(&s.outputSize, uintptr(lib), "SDL_GetRendererOutputSize")
	purego.RegisterLibFunc(&s.waitEventTimeout, uintptr(lib), "SDL_WaitEventTimeout")
	purego.RegisterLibFunc(&s.openAudioDevice, uintptr(lib), "SDL_OpenAudioDevice")
	purego.RegisterLibFunc(&s.pauseAudioDevice, uintptr(lib), "SDL_PauseAudioDevice")
	purego.RegisterLibFunc(&s.queueAudio, uintptr(lib), "SDL_QueueAudio")
	purego.RegisterLibFunc(&s.queuedAudioSize, uintptr(lib), "SDL_GetQueuedAudioSize")
	purego.RegisterLibFunc(&s.closeAudioDevice, uintptr(lib), "SDL_CloseAudioDevice")
	return s, nil
}

type sdlAudioSpec struct {
	frequency          int32
	format             uint16
	channels, silence  uint8
	samples, padding   uint16
	size               uint32
	callback, userdata uintptr
}

func (s *sdl2) startAudio(output *audioOutput, profile *profiler) (func(), error) {
	if s.init(sdlInitAudio) != 0 {
		return nil, fmt.Errorf("SDL_Init: %s", s.errorString())
	}
	spec := sdlAudioSpec{frequency: audioSampleRate, format: sdlAudioS16MSB, channels: 2, samples: 1024}
	device := s.openAudioDevice(nil, 0, unsafe.Pointer(&spec), nil, 0)
	if device == 0 {
		return nil, fmt.Errorf("SDL_OpenAudioDevice: %s", s.errorString())
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		playing := false
		for {
			select {
			case samples := <-output.samples:
				if playing && s.queuedAudioSize(device) == 0 {
					s.pauseAudioDevice(device, 1)
					playing = false
					profile.audioGap()
				}
				for playing && s.queuedAudioSize(device) > audioQueueLimit {
					time.Sleep(2 * time.Millisecond)
				}
				if len(samples) != 0 {
					s.queueAudio(device, unsafe.Pointer(unsafe.SliceData(samples)), uint32(len(samples)))
				}
				if !playing && s.queuedAudioSize(device) >= audioQueueStart {
					s.pauseAudioDevice(device, 0)
					playing = true
				}
			case <-time.After(audioTailWait):
				if !playing && s.queuedAudioSize(device) != 0 {
					s.pauseAudioDevice(device, 0)
					playing = true
				}
			case <-stop:
				return
			}
		}
	}()
	output.queued = func() time.Duration {
		return time.Duration(s.queuedAudioSize(device)) * time.Second / (audioSampleRate * 4)
	}
	output.ready.Store(true)
	return func() {
		output.ready.Store(false)
		close(stop)
		<-stopped
		s.closeAudioDevice(device)
	}, nil
}

func showVideoFrame(bus *Bus, done <-chan struct{}) error {
	splash, err := bootSplashFrame(bus)
	if err != nil {
		return fmt.Errorf("boot splash: %w", err)
	}
	s, err := loadSDL2()
	if err != nil {
		return fmt.Errorf("load SDL2: %w", err)
	}
	if s.init(sdlInitVideo) != 0 {
		return fmt.Errorf("SDL_Init: %s", s.errorString())
	}
	defer s.quit()
	if stopAudio, err := s.startAudio(&bus.Audio, &bus.Profile); err != nil {
		fmt.Fprintf(os.Stderr, "SDL audio: %v\n", err)
	} else {
		defer stopAudio()
	}
	title := []byte("Moreno.WebTV\x00")
	window := s.createWindow(&title[0], 0x1FFF0000, 0x1FFF0000, videoWidth, videoHeight, sdlWindowShown|sdlWindowResizable)
	if window == nil {
		return fmt.Errorf("SDL_CreateWindow: %s", s.errorString())
	}
	defer s.destroyWindow(window)
	renderer := s.createRenderer(window, -1, sdlRendererAccelerated)
	if renderer == nil {
		return fmt.Errorf("SDL_CreateRenderer: %s", s.errorString())
	}
	defer s.destroyRenderer(renderer)
	scaleHint, scaleLinear := []byte("SDL_RENDER_SCALE_QUALITY\x00"), []byte("linear\x00")
	s.setHint(&scaleHint[0], &scaleLinear[0])
	texture := s.createTexture(renderer, sdlPixelFormatYUY2, sdlTextureStreaming, videoWidth, videoHeight)
	if texture == nil {
		return fmt.Errorf("SDL_CreateTexture: %s", s.errorString())
	}
	defer s.destroyTexture(texture)
	overlayTexture := s.createTexture(renderer, sdlPixelFormatABGR8888, sdlTextureStreaming, overlayWidth, overlayHeight)
	if overlayTexture == nil {
		return fmt.Errorf("SDL_CreateTexture: %s", s.errorString())
	}
	defer s.destroyTexture(overlayTexture)
	s.setBlendMode(overlayTexture, sdlBlendModeBlend)
	s.setScaleMode(overlayTexture, 0)
	frames := stableVideoFrame{presented: append([]byte(nil), splash...)}
	captured := false
	lastCapture := time.Time{}
	event := [56]byte{}
	held := heldKey{}
	fullscreen := hotkey{scancodes: []uint32{sdlScancodeReturn, sdlScancodeKeypadEnter}, modifiers: []uint16{sdlModifierAlt}}
	profiling := hotkey{scancodes: []uint32{sdlScancodeBracket}, modifiers: []uint16{sdlModifierCtrl, sdlModifierShift}}
	overlay, timer := profileOverlay{}, frameTimer{last: time.Now()}
	stretched := true
	for {
		data := frames.presented
		capturePresented, changes := false, frames.changes
		if frame, ok := videoFrameBytes(bus); ok {
			data = frames.update(frame, time.Now())
			capturePresented = bytes.Equal(data, frame) && !bytes.Equal(data, splash)
		}
		timer.mark(framePicture)
		if s.updateTexture(texture, nil, unsafe.Pointer(unsafe.SliceData(data)), videoWidth*2) != 0 {
			return fmt.Errorf("SDL_UpdateTexture: %s", s.errorString())
		}
		timer.mark(frameUpload)
		if s.renderClear(renderer) != 0 || s.renderCopy(renderer, texture, nil, nil) != 0 {
			return fmt.Errorf("SDL_RenderCopy: %s", s.errorString())
		}
		timer.mark(framePresent)
		if profiling.on {
			if err := s.drawOverlay(renderer, overlayTexture, &overlay, bus, stretched); err != nil {
				return err
			}
			timer.mark(frameOverlay)
		}
		s.renderPresent(renderer)
		timer.mark(framePresent)
		bus.Profile.frame(timer.finish(), frames.changes != changes)
		if os.Getenv("WEBTV_CAPTURE_VIDEO") == "1" && capturePresented && time.Since(lastCapture) >= time.Second {
			lastCapture = time.Now()
			writeYUY2PNG(append([]byte(nil), data...), videoWidth, videoHeight, "live_video_frame_yuy2.png")
			if !captured {
				captured = true
				fmt.Printf("Captured presented video frame VID_CSTART=0x%08X\n", bus.Asic.VIDCStart)
			}
		}
		timer.mark(frameCapture)
		for timeout := int32(16); s.waitEventTimeout(unsafe.Pointer(&event[0]), timeout) != 0; timeout = 0 {
			if binary.LittleEndian.Uint32(event[:4]) == sdlQuitEvent {
				return nil
			}
			if sdlKeyPressed(event[:], sdlKeyF2) {
				stretched = !stretched
				width, height := pictureSize(stretched)
				if s.setLogicalSize(renderer, width, height) != 0 {
					return fmt.Errorf("SDL_RenderSetLogicalSize: %s", s.errorString())
				}
			}
			if command, ok := sdlRemoteCommand(event[:]); ok {
				bus.sendIR(remoteIRTransitions(command))
			}
			fullscreenToggled, fullscreenConsumed := fullscreen.event(event[:])
			profilingToggled, profilingConsumed := profiling.event(event[:])
			if !fullscreenConsumed && !profilingConsumed {
				bus.sendIR(held.event(event[:], time.Now()))
			}
			if profilingToggled {
				overlay = profileOverlay{}
				bus.Profile.activate(profiling.on, time.Now())
			}
			if fullscreenToggled {
				flags := map[bool]uint32{true: sdlWindowFullscreen}[fullscreen.on]
				if s.setFullscreen(window, flags) != 0 {
					fmt.Fprintf(os.Stderr, "SDL_SetWindowFullscreen: %s\n", s.errorString())
				}
			}
		}
		if len(bus.IRInput) == 0 {
			bus.sendIR(held.repeat(time.Now()))
		}
		timer.mark(frameWait)
		select {
		case <-done:
			done = nil
		default:
		}
	}
}

func (b *Bus) sendIR(transitions []uint16) {
	if len(transitions) == 0 {
		return
	}
	select {
	case b.IRInput <- transitions:
	default:
	}
}

func (s *sdl2) drawOverlay(renderer, texture unsafe.Pointer, overlay *profileOverlay, bus *Bus, stretched bool) error {
	queued := time.Duration(0)
	if bus.Audio.ready.Load() {
		queued = bus.Audio.queued()
	}
	if overlay.refresh(&bus.Profile, time.Now(), queued) && s.updateTexture(texture, nil, unsafe.Pointer(unsafe.SliceData(overlay.image.Pix)), int32(overlay.image.Stride)) != 0 {
		return fmt.Errorf("SDL_UpdateTexture: %s", s.errorString())
	}
	width, height := int32(0), int32(0)
	if s.setLogicalSize(renderer, 0, 0) != 0 || s.outputSize(renderer, &width, &height) != 0 {
		return fmt.Errorf("SDL_GetRendererOutputSize: %s", s.errorString())
	}
	placement := overlayPlacement(width, height)
	if s.renderCopy(renderer, texture, nil, unsafe.Pointer(&placement)) != 0 {
		return fmt.Errorf("SDL_RenderCopy: %s", s.errorString())
	}
	width, height = pictureSize(stretched)
	if s.setLogicalSize(renderer, width, height) != 0 {
		return fmt.Errorf("SDL_RenderSetLogicalSize: %s", s.errorString())
	}
	return nil
}

func (k *hotkey) event(event []byte) (toggled, consumed bool) {
	if len(event) < 26 {
		return false, false
	}
	kind, scancode := binary.LittleEndian.Uint32(event[:4]), binary.LittleEndian.Uint32(event[16:20])
	if !slices.Contains(k.scancodes, scancode) {
		return false, false
	}
	if k.held == scancode && (kind == sdlKeyUpEvent || kind == sdlKeyDownEvent && event[13] != 0) {
		if kind == sdlKeyUpEvent {
			k.held = 0
		}
		return false, true
	}
	if kind != sdlKeyDownEvent || event[13] != 0 {
		return false, false
	}
	for _, modifier := range k.modifiers {
		if binary.LittleEndian.Uint16(event[24:26])&modifier == 0 {
			return false, false
		}
	}
	k.held, k.on = scancode, !k.on
	return true, true
}

func sdlRemoteCommand(event []byte) (byte, bool) {
	if sdlKeyPressed(event, sdlKeyF1) {
		return 0x2E, true
	}
	return 0, false
}

func sdlKeyPressed(event []byte, key uint32) bool {
	return len(event) >= 24 && binary.LittleEndian.Uint32(event[:4]) == sdlKeyDownEvent && event[13] == 0 && binary.LittleEndian.Uint32(event[20:24]) == key
}

func pictureSize(stretched bool) (width, height int32) {
	if stretched {
		return 0, 0
	}
	return videoWidth, videoHeight
}

func (f *stableVideoFrame) update(frame []byte, now time.Time) []byte {
	if !videoFramePresentable(frame) {
		f.candidate = f.candidate[:0]
		f.since = now
		return f.presented
	}
	if len(f.candidate) == 0 {
		f.since = now
	}
	f.candidate = append(f.candidate[:0], frame...)
	if now.Sub(f.since) >= videoStableDuration && !bytes.Equal(f.presented, f.candidate) {
		f.presented = append(f.presented[:0], f.candidate...)
		f.changes++
	}
	return f.presented
}

func videoFramePresentable(frame []byte) bool {
	magenta, lit, samples := 0, 0, 0
	for i := 0; i+3 < len(frame); i += 128 {
		y0, y1 := frame[i], frame[i+2]
		u, v := frame[i+1], frame[i+3]
		if u > 170 && v > 170 {
			magenta++
		} else if y0 > 24 || y1 > 24 {
			lit++
		}
		samples++
	}
	return samples != 0 && magenta*10 < samples && lit*100 >= samples
}

func bootSplashFrame(bus *Bus) ([]byte, error) {
	end := 0xC00000 + int(bus.ROMSz)
	if end > len(bus.ROM) {
		return nil, fmt.Errorf("boot ROM size %d is invalid", bus.ROMSz)
	}
	data, err := readROMFSFile(bus.ROM[0xC00000:end], "/ROM/Images/SplashLogo1.gif")
	if err != nil {
		return nil, err
	}
	decoded, err := gif.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return imageToYUY2(decoded), nil
}

func imageToYUY2(src image.Image) []byte {
	dst := make([]byte, videoWidth*videoHeight*2)
	bounds := src.Bounds()
	ox, oy := (videoWidth-bounds.Dx())/2, (videoHeight-bounds.Dy())/2
	for y := 0; y < videoHeight; y++ {
		for x := 0; x < videoWidth; x += 2 {
			r0, g0, b0 := splashRGB(src, bounds, x-ox, y-oy)
			r1, g1, b1 := splashRGB(src, bounds, x+1-ox, y-oy)
			y0, u0, v0 := rgbToYUV(r0, g0, b0)
			y1, u1, v1 := rgbToYUV(r1, g1, b1)
			off := (y*videoWidth + x) * 2
			dst[off], dst[off+1], dst[off+2], dst[off+3] = y0, byte((int(u0)+int(u1))/2), y1, byte((int(v0)+int(v1))/2)
		}
	}
	return dst
}

func splashRGB(src image.Image, bounds image.Rectangle, x, y int) (byte, byte, byte) {
	if x < 0 || y < 0 || x >= bounds.Dx() || y >= bounds.Dy() {
		return 0, 0, 0
	}
	r, g, b, a := src.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
	return byte((r * a) >> 24), byte((g * a) >> 24), byte((b * a) >> 24)
}

func rgbToYUV(r, g, b byte) (byte, byte, byte) {
	ri, gi, bi := int(r), int(g), int(b)
	return clampByte(((66*ri + 129*gi + 25*bi + 128) >> 8) + 16), clampByte(((-38*ri - 74*gi + 112*bi + 128) >> 8) + 128), clampByte(((112*ri - 94*gi - 18*bi + 128) >> 8) + 128)
}

func clampByte(value int) byte {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return byte(value)
}

func (s *sdl2) errorString() string {
	p := s.getError()
	if p == nil {
		return "unknown error"
	}
	n := 0
	for n < 1024 && *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}
