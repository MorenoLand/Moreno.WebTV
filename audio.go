package main

import (
	"encoding/binary"
	"math"
	"os"
	"sync/atomic"
	"time"
)

const (
	audioSampleRate    = 44100
	audioClockCycles   = 60 * sysTimerPeriodCycles
	audioDMANextLoop   = 1 << 0
	audioDMANextValid  = 1 << 1
	audioDMAEnable     = 1 << 2
	audioMono          = 1 << 0
	audioEightBit      = 1 << 1
	audioOutputDone    = 1 << 2
	audioIdle          = uint64(math.MaxUint64)
	audioWAVHeaderSize = 44
)

type audioBuffer struct{ start, size, config uint32 }

func (a audioBuffer) frameBytes() uint32 { return 4 >> (a.config & 1) >> (a.config >> 1 & 1) }

func (a audioBuffer) cycles() uint64 {
	return max(1, uint64(a.size/a.frameBytes())*audioClockCycles/audioSampleRate)
}

type audioDMA struct {
	current, next audioBuffer
	control       uint32
	startedAt     uint64
	endsAt        uint64
	play          func(audioBuffer)
}

func (d *audioDMA) load(now uint64) {
	d.current, d.startedAt, d.endsAt = d.next, now, now+d.next.cycles()
	if d.control&audioDMANextLoop == 0 {
		d.control &^= audioDMANextValid
	}
	if d.play != nil {
		d.play(d.current)
	}
}

func (d *audioDMA) writeControl(now uint64, data uint32) {
	d.control = data & (audioDMAEnable | audioDMANextValid | audioDMANextLoop)
	if d.control&audioDMAEnable == 0 {
		d.endsAt = audioIdle
	} else if d.endsAt == audioIdle && d.control&audioDMANextValid != 0 {
		d.load(now)
	}
}

func (d *audioDMA) finish() {
	if d.control&audioDMANextValid != 0 {
		d.load(d.endsAt)
	} else {
		d.control &^= audioDMAEnable
		d.endsAt = audioIdle
	}
}

func (d *audioDMA) count(now uint64) uint32 {
	if d.endsAt == audioIdle {
		return d.current.size
	}
	return min(d.current.size, uint32((now-d.startedAt)*audioSampleRate/audioClockCycles)*d.current.frameBytes())
}

func (a *SoloASIC) updateAudioInterrupt() {
	if a.AUDIntStat&a.AUDIntEnable != 0 {
		a.BusIntStat |= BUS_INT_AUDIO
	} else {
		a.BusIntStat &^= BUS_INT_AUDIO
	}
}

type audioOutput struct {
	ready   atomic.Bool
	samples chan []byte
	wav     *os.File
	written uint32
	waited  time.Duration
	queued  func() time.Duration
}

func (b *Bus) playAudio(buffer audioBuffer) {
	if b.Audio.wav == nil && !b.Audio.ready.Load() {
		return
	}
	samples := b.audioSamples(buffer)
	if b.Audio.wav != nil {
		b.Audio.writeWAV(samples)
	}
	start := time.Now()
	defer func() { b.Audio.waited += time.Since(start) }()
	for b.Audio.ready.Load() {
		select {
		case b.Audio.samples <- samples:
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (b *Bus) audioSamples(buffer audioBuffer) []byte {
	start := uint64(buffer.start & 0x0FFFFFFF)
	if start+uint64(buffer.size) > uint64(len(b.RAM)) {
		return nil
	}
	data := b.RAM[start : start+uint64(buffer.size)]
	if buffer.config&(audioMono|audioEightBit) == 0 {
		return append([]byte(nil), data...)
	}
	width, channels := 2>>(buffer.config>>1&1), 2>>(buffer.config&1)
	samples := make([]byte, 0, len(data)*4/(width*channels))
	for len(data) >= width*channels {
		for channel := 0; channel < 2; channel++ {
			offset := channel % channels * width
			if width == 2 {
				samples = append(samples, data[offset], data[offset+1])
			} else {
				samples = append(samples, data[offset], 0)
			}
		}
		data = data[width*channels:]
	}
	return samples
}

func (o *audioOutput) openWAV(path string) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	header := make([]byte, audioWAVHeaderSize)
	copy(header, "RIFF")
	copy(header[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 1)
	binary.LittleEndian.PutUint16(header[22:], 2)
	binary.LittleEndian.PutUint32(header[24:], audioSampleRate)
	binary.LittleEndian.PutUint32(header[28:], audioSampleRate*4)
	binary.LittleEndian.PutUint16(header[32:], 4)
	binary.LittleEndian.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	if _, err = file.Write(header); err != nil {
		file.Close()
		return err
	}
	o.wav = file
	return nil
}

func (o *audioOutput) writeWAV(samples []byte) {
	data := make([]byte, len(samples))
	for i := 0; i+1 < len(samples); i += 2 {
		data[i], data[i+1] = samples[i+1], samples[i]
	}
	o.wav.Write(data)
	o.written += uint32(len(data))
}

func (o *audioOutput) closeWAV() error {
	if o.wav == nil {
		return nil
	}
	size := [4]byte{}
	binary.LittleEndian.PutUint32(size[:], o.written+audioWAVHeaderSize-8)
	o.wav.WriteAt(size[:], 4)
	binary.LittleEndian.PutUint32(size[:], o.written)
	o.wav.WriteAt(size[:], 40)
	err := o.wav.Close()
	o.wav = nil
	return err
}
