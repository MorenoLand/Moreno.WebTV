package main

import (
	"fmt"
	"os"
	"sort"
)

type SoloASIC struct {
	TraceTimer         bool
	ReadHits           map[uint32]uint64
	Regs               map[uint32]uint32
	WriteLog           map[uint32]uint32
	UnmodeledReadHits  map[uint32]uint64
	UnmodeledWriteHits map[uint32]uint64
	ChipID             uint32
	SysConfig          uint32
	CHPCntl            uint32
	WDEnable           bool
	WDValue            uint32

	BusIntEnable uint32
	BusIntStat   uint32

	TimerCompare uint32
	TimIntEnable uint32
	TimIntStat   uint32

	DevIntEnable    uint32
	DevIntStat      uint32
	RIOIntEnable    uint32
	RIOIntStat      uint32
	VIDIntEnable    uint32
	VIDIntStat      uint32
	VIDCStart       uint32
	VIDCSize        uint32
	VIDCCnt         uint32
	VIDNStart       uint32
	VIDNSize        uint32
	VIDDMACntl      uint32
	VideoDMAActive  bool
	VideoFrame      []byte
	VideoMemoryRead func(uint32, []byte) bool
	VideoDMAReads   uint64
	AUDIntEnable    uint32
	AUDIntStat      uint32
	GPIOIntEnable   uint32
	GPIOIntStat     uint32

	ErrEnable uint8
	ErrStat   uint8

	MemCntl   uint32
	MemRefCnt uint32
	MemData   uint32
	MemCmd    uint32
	MemTiming uint32

	ROMCntl0 uint32
	ROMCntl1 uint32
	DevCntl0 uint32
	DevCntl1 uint32
	WTVCntl  uint32
	RIOCntl  uint32

	LEDState   uint32
	IRCntl     uint32
	NVCntl     uint8
	IRSample   uint32
	IRReject   uint32
	IRStatCntl uint32
	IRFIFO     [16]uint16
	IRHead     int
	IRCount    int
	IRPending  []uint16
	IRNextAt   uint64

	GPIOIn      uint32
	GPIOOut     uint32
	GPIOInMask  uint32
	GPIOOutMask uint32

	PPortEnabled   uint32
	PPortData      uint32
	PPortCtrl      uint32
	PPortStatus    uint32
	PPortIntEnable uint32
	PPortIntStat   uint32

	BootMode    uint32
	UseBootMode uint32
	ResetCause  uint32

	Fence1Addr uint32
	Fence1Mask uint32
	Fence2Addr uint32
	Fence2Mask uint32

	J1FenLAddr uint32
	J1FenHAddr uint32
	J2FenLAddr uint32
	J2FenHAddr uint32

	Cycles       uint64
	VideoField   uint64
	HLineNext    uint64
	POTIntEnable uint32
	POTIntStat   uint32
	TimerNext    uint64
	AudioOut     audioDMA
	OnVideoField func()
	NextEvent    uint64
	VideoNext    uint64
	GFX          gfxUnit

	I2C I2CBus
}

type I2CBus struct {
	Data      [128]byte
	SDA       uint8
	SCL       uint8
	State     int
	Bits      int
	Byte      uint8
	Addr      uint8
	WriteAddr uint8
	Reading   bool
	TxCount   int
}

const (
	smartCardPins   = 0xAAB8
	smartCardAbsent = 1 << 4
)

const (
	i2cIdle = iota
	i2cAddr
	i2cWordAddr
	i2cReadData
	i2cWriteData
)

const sysTimerPeriodCycles = 2783333
const timerWrapCycles = 2 << 32
const videoFramePeriodCycles = audioClockCycles * 1001 / 60000
const videoFrameLines = 525

const (
	potIntHLine     = 1 << 3
	potIntOddField  = 1 << 4
	potIntEvenField = 1 << 5
	potHintLine     = 0x9098
	vidIntPOT       = 1 << 3
	vidIntGFX       = 1 << 4
)
const irInterruptMask = 1 << 2

const (
	videoDMAEnable           = 1 << 2
	videoDMANextValid        = 1 << 1
	videoDMANextValidForever = 1 << 0
)

func (a *SoloASIC) traceTimer(format string, values ...any) {
	if a.TraceTimer {
		fmt.Printf(format, values...)
	}
}

func NewSoloASIC() *SoloASIC {
	a := &SoloASIC{
		ChipID:             0x03120000,
		SysConfig:          0x003f8700,
		VIDNStart:          0x80000000,
		WTVCntl:            0x00000001,
		RIOCntl:            0x0000000E,
		MemTiming:          0xADBADFFA,
		MemCntl:            0x03,
		MemRefCnt:          0x0400,
		PPortStatus:        0,
		LEDState:           0xFFFFFFFF,
		ResetCause:         2, // RESETCAUSE_WATCHDOG per MAME device_reset()
		ReadHits:           make(map[uint32]uint64),
		Regs:               make(map[uint32]uint32),
		UnmodeledReadHits:  make(map[uint32]uint64),
		UnmodeledWriteHits: make(map[uint32]uint64),
	}
	a.I2C.SDA = 1
	a.AudioOut.endsAt = audioIdle
	a.VideoNext, a.TimerNext, a.GFX.DoneAt = videoFramePeriodCycles, timerWrapCycles, gfxIdle
	return a
}

func (a *SoloASIC) LoadNVRAM(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	copy(a.I2C.Data[:], data)
	return nil
}

func (a *SoloASIC) Read(off uint32) uint32 {
	a.ReadHits[off]++
	switch off {
	case 0x0000:
		return a.ChipID
	case smartCardPins:
		return a.Regs[off] | smartCardAbsent
	case 0x0004:
		return a.CHPCntl
	case 0x0008, 0x0108:
		return a.BusIntStat
	case 0x0050:
		return a.BusIntStat
	case 0x000C, 0x010C:
		return a.BusIntEnable
	case 0x0010, 0x0110:
		return uint32(a.ErrStat)
	case 0x0014:
		return uint32(a.ErrEnable)
	case 0x0114:
		return 0
	case 0x0018:
		return 0
	case 0x001C:
		return a.Fence1Addr
	case 0x0020:
		return a.Fence1Mask
	case 0x0024:
		return a.Fence2Addr
	case 0x0028:
		return a.Fence2Mask
	case 0x0030:
		return a.WDValue
	case 0x0048:
		return uint32(a.Cycles >> 1)
	case 0x004C:
		return a.TimerCompare
	case 0x0058, 0x0060:
		return a.GPIOIntStat
	case 0x005C, 0x015C:
		return a.GPIOIntEnable
	case 0x0064:
		return 0
	case 0x0068:
		return a.AUDIntStat & a.AUDIntEnable
	case 0x006C, 0x0168:
		return a.AUDIntStat
	case 0x2000:
		return a.AudioOut.current.start
	case 0x2004:
		return a.AudioOut.current.size
	case 0x2008:
		return a.AudioOut.current.config
	case 0x200C:
		return a.AudioOut.count(a.Cycles)
	case 0x2010:
		return a.AudioOut.next.start
	case 0x2014:
		return a.AudioOut.next.size
	case 0x2018:
		return a.AudioOut.next.config
	case 0x201C:
		return a.AudioOut.control
	case 0x0070, 0x0170:
		return a.AUDIntEnable
	case 0x0074:
		return a.DevIntStat & a.DevIntEnable
	case 0x0078, 0x0174:
		return a.DevIntStat
	case 0x007C, 0x017C:
		return a.DevIntEnable
	case 0x0080, 0x0084, 0x0180:
		return a.VIDIntStat
	case 0x0088, 0x0188:
		return a.VIDIntEnable
	case 0x008C, 0x0090, 0x018C:
		return a.RIOIntStat
	case 0x0094, 0x0098, 0x0194, 0x0198:
		return a.RIOIntEnable
	case 0x009C, 0x00A0, 0x019C:
		return a.TimIntStat
	case 0x909C:
		return a.POTIntEnable
	case 0x90A0:
		return a.POTIntStat
	case 0x00A4, 0x01A4:
		return a.TimIntEnable
	case 0x00A8:
		return a.ResetCause
	case 0x00B0:
		return a.J1FenLAddr
	case 0x00B4:
		return a.J1FenHAddr
	case 0x00B8:
		return a.J2FenLAddr
	case 0x00BC:
		return a.J2FenHAddr
	case 0x00C8:
		return a.BootMode
	case 0x00CC:
		return a.UseBootMode
	case 0x1000:
		return a.SysConfig
	case 0x1004:
		return a.ROMCntl0
	case 0x1008:
		return a.ROMCntl1
	case 0x100C:
		return a.DevCntl0
	case 0x1010:
		return a.DevCntl1
	case 0x101C:
		return a.WTVCntl
	case 0x1020:
		return a.RIOCntl
	case 0x4000:
		return 0
	case 0x4004:
		return a.LEDState
	case 0x4008:
		return uint32(a.IRCntl)
	case 0x400C:
		return uint32(a.NVCntl&0xE) | uint32(a.I2C.SDA)
	case 0x4010:
		return (a.GPIOIn & a.GPIOInMask) | (a.GPIOOut & a.GPIOOutMask)
	case 0x4014, 0x4114:
		return a.GPIOOut & a.GPIOOutMask
	case 0x4018, 0x4118:
		return a.GPIOInMask
	case 0x4020:
		return a.IRSample
	case 0x4024:
		return a.IRReject
	case 0x4028:
		if a.IRCount == 0 {
			return 0
		}
		count := min(a.IRCount, 15)
		value := uint32(a.IRFIFO[a.IRHead]) | uint32(count)<<12
		a.IRHead = (a.IRHead + 1) & 15
		a.IRCount--
		a.updateIRInterrupt()
		return value
	case 0x402C:
		return a.IRStatCntl
	case 0x4200:
		if a.PPortEnabled == 0 {
			return 0
		}
		return a.PPortData & 0xFF
	case 0x4204:
		return pportASICControl(a.PPortCtrl)
	case 0x4208:
		if a.PPortEnabled == 0 {
			return 0
		}
		return pportASICStatus(a.PPortStatus)
	case 0x420C, 0x4210, 0x4214, 0x4218, 0x421C:
		return 0
	case 0x4220:
		return a.PPortEnabled
	case 0x4224, 0x4228:
		return a.PPortIntStat
	case 0x422C:
		return a.PPortEnabled
	case 0x5000:
		return a.MemCntl
	case 0x5004:
		return a.MemRefCnt
	case 0x5008:
		return a.MemData
	case 0x500C:
		return a.MemCmd
	case 0x5010:
		return a.MemTiming
	case 0x3000:
		return a.VIDCStart
	case 0x3004:
		return a.VIDCSize
	case 0x3008:
		return a.VIDCCnt
	case 0x300C:
		return a.VIDNStart
	case 0x3010:
		return a.VIDNSize
	case 0x3014:
		return a.VIDDMACntl
	case 0x6060, 0x6064:
		return a.GFX.IntEnable
	case 0x6068, 0x606C:
		return a.GFX.IntStat
	case gfxControl, gfxCelsBaseMaster, gfxYMapBaseMaster, gfxInitColor, gfxYCounterInit, gfxHCounterInit, gfxActiveLines, gfxWBDStart, gfxWBDLSize, gfxWBStride, gfxWBDConfig:
		return a.Regs[off]
	default:
		a.UnmodeledReadHits[off]++
		if v, ok := a.Regs[off]; ok {
			return v
		}
		return 0
	}
}

func (a *SoloASIC) Write(off, data uint32) {
	if a.WriteLog == nil {
		a.WriteLog = make(map[uint32]uint32)
	}
	a.WriteLog[off] = data
	switch off {
	case 0x0004:
		a.CHPCntl = data
	case 0x0008:
		a.BusIntStat |= data
	case 0x0108:
		a.BusIntStat &^= data
		a.updateDeviceInterrupt()
	case 0x000C:
		a.BusIntEnable |= data
	case 0x010C:
		a.BusIntStat &^= data
		a.BusIntEnable &^= data
	case 0x0010:
		a.ErrStat |= uint8(data) & 0xFF
	case 0x0110:
		a.ErrStat &^= uint8(data) & 0xFF
	case 0x0014:
		a.ErrEnable |= uint8(data) & 0xFF
	case 0x0114:
		a.ErrEnable &^= uint8(data) & 0xFF
	case 0x001C:
		a.Fence1Addr = data
	case 0x0020:
		a.Fence1Mask = data
	case 0x0024:
		a.Fence2Addr = data
	case 0x0028:
		a.Fence2Mask = data
	case 0x0030:
		a.WDValue = data
	case 0x0118:
	case 0x0048:
	case 0x004C:
		a.TimerCompare = data
		a.traceTimer("ASIC timer compare write cycles=0x%016X count=0x%08X compare=0x%08X busEn=0x%08X timEn=0x%08X timStat=0x%08X\n",
			a.Cycles, uint32(a.Cycles>>1), a.TimerCompare, a.BusIntEnable, a.TimIntEnable, a.TimIntStat)
		count := a.Cycles >> 1
		a.TimerNext = (count + uint64(data-uint32(count)-1) + 1) * 2
		a.TimIntStat &^= BUS_INT_TIM_SYSTIMER
		a.updateTimerInterrupt()
	case 0x005C:
		a.GPIOIntEnable |= data
	case 0x015C:
		a.GPIOIntStat &^= data
		a.GPIOIntEnable &^= data
	case 0x0060:
		a.GPIOIntStat |= data
	case 0x0158:
		a.GPIOIntStat &^= data
	case 0x0064:
	case 0x0070:
		a.AUDIntEnable |= data
		a.updateAudioInterrupt()
	case 0x0170:
		a.AUDIntStat &^= data
		a.AUDIntEnable &^= data
		a.updateAudioInterrupt()
	case 0x006C:
		a.AUDIntStat |= data
		a.updateAudioInterrupt()
	case 0x0168:
		a.AUDIntStat &^= data
		a.updateAudioInterrupt()
	case 0x2010:
		a.AudioOut.next.start = data
	case 0x2014:
		a.AudioOut.next.size = data & 0xFFFF
	case 0x2018:
		a.AudioOut.next.config = data & (audioMono | audioEightBit)
	case 0x201C:
		a.AudioOut.writeControl(a.Cycles, data)
	case 0x007C:
		a.DevIntEnable |= data
		a.updateIRInterrupt()
	case 0x017C:
		a.DevIntEnable &^= data
		a.updateDeviceInterrupt()
	case 0x0078:
		a.DevIntStat |= data
		a.updateDeviceInterrupt()
	case 0x0174:
		a.DevIntStat &^= data
		a.updateIRInterrupt()
	case 0x0088:
		a.VIDIntEnable |= data
		a.updateVideoInterrupt()
	case 0x0188:
		a.VIDIntStat &^= data
		a.VIDIntEnable &^= data
		a.updateVideoInterrupt()
	case 0x0084:
		a.VIDIntStat |= data
		a.updateVideoInterrupt()
	case 0x0180:
		a.VIDIntStat &^= data
		a.updateVideoInterrupt()
	case 0x0094:
		a.RIOIntEnable = data
	case 0x0098:
		a.RIOIntEnable |= data
	case 0x0194:
		a.RIOIntEnable &^= data
	case 0x0198:
		a.RIOIntStat &^= data
		a.RIOIntEnable &^= data
	case 0x0090:
		a.RIOIntStat |= data
	case 0x018C:
		a.RIOIntStat &^= data
		if a.RIOIntStat&a.RIOIntEnable == 0 {
			a.BusIntStat &^= BUS_INT_RIO
		}
	case 0x00A4:
		a.TimIntEnable |= data
		if a.TimIntEnable != 0 {
			a.BusIntEnable |= BUS_INT_TIMER
		}
		a.updateTimerInterrupt()
		a.traceTimer("ASIC timer enable write cycles=0x%016X count=0x%08X data=0x%08X timEn=0x%08X timStat=0x%08X busEn=0x%08X\n",
			a.Cycles, uint32(a.Cycles>>1), data, a.TimIntEnable, a.TimIntStat, a.BusIntEnable)
	case 0x01A4:
		a.TimIntStat &^= data
		a.TimIntEnable &^= data
		a.updateTimerInterrupt()
		a.traceTimer("ASIC timer disable/ack write cycles=0x%016X count=0x%08X data=0x%08X timEn=0x%08X timStat=0x%08X busEn=0x%08X\n",
			a.Cycles, uint32(a.Cycles>>1), data, a.TimIntEnable, a.TimIntStat, a.BusIntEnable)
	case 0x00A0:
		a.TimIntStat |= data
		a.updateTimerInterrupt()
		a.traceTimer("ASIC timer stat set write cycles=0x%016X count=0x%08X data=0x%08X timEn=0x%08X timStat=0x%08X busEn=0x%08X\n",
			a.Cycles, uint32(a.Cycles>>1), data, a.TimIntEnable, a.TimIntStat, a.BusIntEnable)
	case 0x019C:
		a.TimIntStat &^= data
		a.updateTimerInterrupt()
		a.traceTimer("ASIC timer stat clear write cycles=0x%016X count=0x%08X data=0x%08X timEn=0x%08X timStat=0x%08X busEn=0x%08X\n",
			a.Cycles, uint32(a.Cycles>>1), data, a.TimIntEnable, a.TimIntStat, a.BusIntEnable)
	case 0x00A8:
		a.ResetCause |= data
	case 0x00AC:
		a.ResetCause &^= data & 0xFF
	case 0x909C:
		a.POTIntEnable |= data
		a.raisePOTInterrupt(0)
	case 0x90A4:
		a.POTIntEnable &^= data
	case 0x90A8:
		a.POTIntStat &^= data
	case 0x00B0:
		a.J1FenLAddr = data
	case 0x00B4:
		a.J1FenHAddr = data
	case 0x00B8:
		a.J2FenLAddr = data
	case 0x00BC:
		a.J2FenHAddr = data
	case 0x00C8:
		a.BootMode = data
	case 0x00CC:
		a.UseBootMode = data
	case 0x1004:
		a.ROMCntl0 = data
	case 0x1008:
		a.ROMCntl1 = data
	case 0x100C:
		a.DevCntl0 = data & 0x03FFFFFF
	case 0x1010:
		a.DevCntl1 = data & 0x03FFFFFF
	case 0x101C:
		a.WTVCntl = data & 0xFF
	case 0x1020:
		a.RIOCntl = data & 0x0F
	case 0x4004:
		a.LEDState = data
	case 0x4008:
		a.IRCntl = data & 0xFF
	case 0x400C:
		a.NVCntl = uint8(data) & 0xE
		newSCL := uint8((data >> 3) & 1)
		var newSDA uint8
		if data&0x04 != 0 {
			newSDA = uint8((data >> 1) & 1)
		} else {
			newSDA = 1
		}
		a.i2cBitBang(a.I2C.SCL, newSCL, a.I2C.SDA, newSDA)
		a.I2C.SCL = newSCL
		a.I2C.SDA = newSDA
	case 0x4014:
		a.GPIOOut |= data & a.GPIOOutMask
	case 0x4114:
		a.GPIOOut &^= data & a.GPIOOutMask
	case 0x4018:
		a.GPIOOutMask |= data
		a.GPIOInMask = ^a.GPIOOutMask
	case 0x4118:
		a.GPIOOutMask &^= data
		a.GPIOInMask = ^a.GPIOOutMask
	case 0x4020:
		previous := a.IRSample
		a.IRSample = data & 0xFFFF
		if previous == 0 || a.IRSample == 0 {
			a.scheduleIRTransition()
		}
	case 0x4024:
		a.IRReject = data & 0xFF
	case 0x402C:
		previous := a.IRStatCntl
		a.IRStatCntl = data & 0xF5
		if data&2 != 0 {
			a.IRHead = 0
			a.IRCount = 0
			a.IRPending = nil
			a.IRNextAt = 0
		}
		if previous&1 == 0 || a.IRStatCntl&1 == 0 {
			a.scheduleIRTransition()
		}
		a.updateIRInterrupt()
	case 0x4200:
		a.PPortData = data & 0xFF
	case 0x4204:
		a.PPortCtrl = pportLPTControl(data)
	case 0x420C, 0x4210, 0x4214, 0x4218, 0x421C:
	case 0x4220:
		a.PPortIntEnable = data
	case 0x4224:
		a.PPortIntStat |= data
	case 0x4228:
		a.PPortIntStat &^= data
	case 0x422C:
		a.PPortEnabled = data & 1
	case 0x5000:
		a.MemCntl = data
	case 0x5004:
		a.MemRefCnt = data
	case 0x5008:
		a.MemData = data
	case 0x500C:
		a.MemCmd = data
	case 0x5010:
		a.MemTiming = data
	case 0x3000:
		a.VIDCStart = data
	case 0x3004:
		a.VIDCSize = data
	case 0x3008:
		a.VIDCCnt = data
	case 0x300C:
		a.VIDNStart = data
	case 0x3010:
		a.VIDNSize = data
	case 0x3014:
		a.VIDDMACntl = data
		if a.VIDDMACntl&videoDMAEnable == 0 {
			a.VideoDMAActive = false
			a.VIDCStart = 0
			a.VIDCSize = 0
			a.VIDCCnt = 0
			a.VideoFrame = nil
		} else if a.VIDDMACntl&videoDMANextValid != 0 && !a.VideoDMAActive {
			a.VIDCStart = a.VIDNStart
			a.VIDCSize = a.VIDNSize
			a.VIDCCnt = 0
			a.VideoDMAActive = true
			if a.VIDDMACntl&videoDMANextValidForever == 0 {
				a.VIDDMACntl &^= videoDMANextValid
			}
		}
		a.RefreshVideoDMA()
	case 0x6060:
		a.GFX.IntEnable |= data
		a.updateGFXInterrupt()
	case 0x6064:
		a.GFX.IntEnable &^= data
	case 0x6068:
		a.GFX.IntStat |= data
		a.updateGFXInterrupt()
	case 0x606C:
		a.GFX.IntStat &^= data
	case gfxControl, gfxWBDConfig:
		a.Regs[off] = data
		a.startWriteBack()
	case gfxCelsBaseMaster, gfxYMapBaseMaster, gfxInitColor, gfxYCounterInit, gfxHCounterInit, gfxActiveLines, gfxWBDStart, gfxWBDLSize, gfxWBStride:
		a.Regs[off] = data
	default:
		a.UnmodeledWriteHits[off]++
		a.Regs[off] = data
	}
}

func (a *SoloASIC) PrintUnmodeledAccesses() {
	readOffsets := make([]uint32, 0, len(a.UnmodeledReadHits))
	for off := range a.UnmodeledReadHits {
		readOffsets = append(readOffsets, off)
	}
	sort.Slice(readOffsets, func(i, j int) bool { return readOffsets[i] < readOffsets[j] })
	fmt.Printf("Unmodeled ASIC reads:\n")
	if len(readOffsets) == 0 {
		fmt.Printf("  (none)\n")
	} else {
		for _, off := range readOffsets {
			fmt.Printf("  0x%04X: %d reads\n", off, a.UnmodeledReadHits[off])
		}
	}
	writeOffsets := make([]uint32, 0, len(a.UnmodeledWriteHits))
	for off := range a.UnmodeledWriteHits {
		writeOffsets = append(writeOffsets, off)
	}
	sort.Slice(writeOffsets, func(i, j int) bool { return writeOffsets[i] < writeOffsets[j] })
	fmt.Printf("Unmodeled ASIC writes:\n")
	if len(writeOffsets) == 0 {
		fmt.Printf("  (none)\n")
	} else {
		for _, off := range writeOffsets {
			fmt.Printf("  0x%04X: %d writes\n", off, a.UnmodeledWriteHits[off])
		}
	}
}

func pportASICControl(lpt uint32) uint32 {
	return ((lpt>>5)&1)<<4 | ((lpt>>3)&1)<<3 | ((lpt>>1)&1)<<2 | ((lpt>>2)&1)<<1 | lpt&1
}

func pportASICStatus(lpt uint32) uint32 {
	return ((lpt>>6)&1)<<4 | ((lpt>>4)&1)<<3 | ((lpt>>5)&1)<<2 | ((lpt>>3)&1)<<1 | (lpt>>7)&1
}

func pportLPTControl(asic uint32) uint32 {
	return ((asic>>4)&1)<<5 | ((asic>>3)&1)<<3 | ((asic>>2)&1)<<1 | ((asic>>1)&1)<<2 | asic&1
}

func (a *SoloASIC) i2cBitBang(oldSCL, newSCL, oldSDA, newSDA uint8) {
	i := &a.I2C
	// rising edge of SCL = clock bit in
	if newSCL == 1 && oldSCL == 0 {
		if i.State == i2cIdle {
			// start condition: SDA falls while SCL high
			return
		}
		if i.State == i2cReadData {
			// master clocks out bit, SDA has data from slave
			return
		}
		// shift in bit
		i.Byte = (i.Byte << 1) | newSDA
		i.Bits++
		if i.Bits == 8 {
			i.Bits = 0
			switch i.State {
			case i2cAddr:
				addr := i.Byte >> 1
				rw := i.Byte & 1
				if addr == 0x50 { // AT24C01A = 0xA0>>1
					i.SDA = 0 // ACK
					i.Reading = rw == 1
					if !i.Reading {
						i.State = i2cWordAddr
					} else {
						i.State = i2cReadData
						i.TxCount = 0
					}
				} else {
					i.SDA = 1 // NACK
					i.State = i2cIdle
				}
			case i2cWordAddr:
				i.WriteAddr = i.Byte & 0x7F
				i.SDA = 0 // ACK
				i.State = i2cWriteData
			case i2cWriteData:
				i.Data[i.WriteAddr&0x7F] = i.Byte
				i.WriteAddr++
				i.SDA = 0 // ACK
			}
		}
	}
	// falling edge of SCL = prepare for next bit or ACK read
	if newSCL == 0 && oldSCL == 1 {
		if i.State == i2cReadData {
			i.SDA = (i.Data[(int(i.WriteAddr)+i.TxCount)&0x7F] >> (7 - i.Bits)) & 1
			i.Bits++
			if i.Bits == 8 {
				i.Bits = 0
				i.TxCount++
				i.SDA = 1 // release for ACK
			}
		}
		if i.Bits == 0 && i.State != i2cIdle && i.State != i2cReadData {
			i.SDA = 1 // release SDA after ACK
		}
	}
	// start condition: SDA falls while SCL high
	if newSDA == 0 && oldSDA == 1 && newSCL == 1 {
		i.State = i2cAddr
		i.Bits = 0
		i.Byte = 0
		i.SDA = 1
	}
	// stop condition: SDA rises while SCL high
	if newSDA == 1 && oldSDA == 0 && newSCL == 1 {
		i.State = i2cIdle
		i.Bits = 0
		i.SDA = 1
	}
}

func (a *SoloASIC) RefreshVideoDMA() bool {
	base := a.VIDCStart & GLOBAL_MASK
	if a.VideoMemoryRead == nil || !a.VideoDMAActive || a.VIDCSize == 0 || a.VIDDMACntl&videoDMAEnable == 0 || a.VIDCSize > RAM_SIZE {
		return false
	}
	if len(a.VideoFrame) != int(a.VIDCSize) {
		a.VideoFrame = make([]byte, int(a.VIDCSize))
	}
	if !a.VideoMemoryRead(base, a.VideoFrame) {
		return false
	}
	a.VideoDMAReads++
	if os.Getenv("WEBTV_TRACE_VIDEO") == "1" && a.VideoDMAReads <= 4 {
		fmt.Printf("video DMA read #%d addr=0x%08X bytes=0x%X control=0x%08X\n", a.VideoDMAReads, base, a.VIDCSize, a.VIDDMACntl)
	}
	return true
}

func (a *SoloASIC) QueueIRTransitions(transitions []uint16) {
	a.NextEvent = 0
	if len(transitions) == 0 {
		return
	}
	empty := len(a.IRPending) == 0
	for _, transition := range transitions {
		a.IRPending = append(a.IRPending, transition&0x0FFF)
	}
	if empty {
		a.scheduleIRTransition()
	}
}
func (a *SoloASIC) scheduleIRTransition() {
	a.IRNextAt = 0
	if a.IRStatCntl&1 != 0 && a.IRSample != 0 && len(a.IRPending) != 0 {
		a.IRNextAt = a.Cycles + uint64(a.IRPending[0]&0x7FF)*uint64(a.IRSample)
	}
}
func (a *SoloASIC) updateIRInterrupt() {
	if a.IRStatCntl&1 != 0 && a.IRCount != 0 && a.IRCount >= int((a.IRStatCntl>>4)&15) {
		a.DevIntStat |= irInterruptMask
	}
	a.updateDeviceInterrupt()
}
func (a *SoloASIC) updateDeviceInterrupt() {
	if a.DevIntStat&a.DevIntEnable != 0 {
		a.BusIntStat |= BUS_INT_DEVICE
	} else {
		a.BusIntStat &^= BUS_INT_DEVICE
	}
}
func (a *SoloASIC) Tick(cycles uint64) {
	a.Cycles += cycles
	if a.IRStatCntl&1 != 0 && a.IRSample != 0 {
		for len(a.IRPending) != 0 && a.IRNextAt <= a.Cycles {
			if a.IRCount < len(a.IRFIFO) {
				a.IRFIFO[(a.IRHead+a.IRCount)&15] = a.IRPending[0]
				a.IRCount++
			}
			a.IRPending = a.IRPending[1:]
			if len(a.IRPending) == 0 {
				a.IRNextAt = 0
			} else {
				a.IRNextAt += uint64(a.IRPending[0]&0x7FF) * uint64(a.IRSample)
			}
		}
	}
	a.updateIRInterrupt()
	if a.Cycles >= a.AudioOut.endsAt {
		a.AudioOut.finish()
		a.AUDIntStat |= audioOutputDone
		a.updateAudioInterrupt()
	}
	for a.Cycles >= a.videoDue() {
		a.advanceVideo()
	}
	for a.Cycles >= a.TimerNext {
		a.TimerNext += timerWrapCycles
		a.TimIntStat |= BUS_INT_TIM_SYSTIMER
		a.updateTimerInterrupt()
	}
}

const (
	BUS_INT_TIMER        = 1 << 3 // Timer interrupt (TCOUNT == TCOMPARE)
	BUS_INT_TIM_SYSTIMER = 1 << 3 // Timer system timer
	BUS_INT_TIM_BUSTOUT  = 1 << 2 // Bus timeout / watchdog
	BUS_INT_RIO          = 1 << 5
	BUS_INT_DEVICE       = 1 << 4
	BUS_INT_AUDIO        = 1 << 6
	BUS_INT_VIDEO        = 1 << 7
)

func (a *SoloASIC) PendingIP2() bool {
	a.updateDeviceInterrupt()
	if a.VIDIntStat&a.VIDIntEnable != 0 {
		return true
	}
	if a.RIOIntStat&a.RIOIntEnable != 0 {
		return true
	}
	if a.AUDIntStat&a.AUDIntEnable != 0 {
		return true
	}
	if a.DevIntStat&a.DevIntEnable != 0 {
		return true
	}
	if a.BusIntStat&a.BusIntEnable != 0 {
		return true
	}
	return false
}

func (a *SoloASIC) videoDue() uint64 {
	if a.HLineNext != 0 {
		return min(a.HLineNext, a.VideoNext, a.GFX.DoneAt)
	}
	return min(a.VideoNext, a.GFX.DoneAt)
}

func (a *SoloASIC) advanceVideo() {
	if a.GFX.DoneAt == a.videoDue() {
		a.finishWriteBack()
		return
	}
	if a.HLineNext != 0 && a.HLineNext <= a.VideoNext {
		a.HLineNext = 0
		a.raisePOTInterrupt(potIntHLine)
		return
	}
	start := a.VideoNext
	a.VideoField++
	if a.OnVideoField != nil {
		a.OnVideoField()
	}
	a.VideoNext += videoFramePeriodCycles
	field, line := uint32(potIntEvenField), uint64(a.Regs[potHintLine])
	if a.VideoField&1 != 0 {
		field = potIntOddField
	}
	if line != 0 && line < videoFrameLines && line&1 == a.VideoField&1 {
		a.HLineNext = start + (line/2+1)*2*videoFramePeriodCycles/videoFrameLines
	}
	a.latchDisplayList()
	a.VIDIntStat |= a.VIDIntEnable &^ (vidIntPOT | vidIntGFX)
	a.raisePOTInterrupt(field)
}

func (a *SoloASIC) raisePOTInterrupt(source uint32) {
	a.POTIntStat |= source
	if a.POTIntStat&a.POTIntEnable != 0 {
		a.VIDIntStat |= vidIntPOT
	}
	a.updateVideoInterrupt()
}

func (a *SoloASIC) updateVideoInterrupt() {
	if a.VIDIntStat&a.VIDIntEnable != 0 {
		a.BusIntStat |= BUS_INT_VIDEO
	} else {
		a.BusIntStat &^= BUS_INT_VIDEO
	}
}

func (a *SoloASIC) assertBusIRQ() {
	if a.RIOIntStat != 0 {
		a.BusIntStat |= BUS_INT_RIO
	}
	a.updateDeviceInterrupt()
}

func (a *SoloASIC) updateTimerInterrupt() {
	if a.TimIntStat&a.TimIntEnable != 0 {
		a.BusIntStat |= BUS_INT_TIMER
	} else {
		a.BusIntStat &^= BUS_INT_TIMER
	}
}

func (a *SoloASIC) PrintTopReads(n int) {
	type kv struct {
		Off  uint32
		Hits uint64
	}
	var sorted []kv
	for off, hits := range a.ReadHits {
		sorted = append(sorted, kv{off, hits})
	}
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j].Hits > sorted[i].Hits {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	if n > len(sorted) {
		n = len(sorted)
	}
	fmt.Printf("Top %d ASIC polled registers:\n", n)
	for i := 0; i < n; i++ {
		fmt.Printf("  0x%04X: %d reads\n", sorted[i].Off, sorted[i].Hits)
	}
}
