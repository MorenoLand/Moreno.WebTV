package main

import (
	"encoding/binary"
	"testing"
)

func putWords(ram []byte, addr uint32, words ...uint32) {
	for i, word := range words {
		binary.BigEndian.PutUint32(ram[addr+uint32(i)*4:], word)
	}
}

func yMapEntry(top int32, height, size, id uint32) uint32 {
	return height<<23 | uint32(top)&0x3FF<<13 | size<<10 | id
}

const yMapEnd = 511 << 13

func TestGFXMicroCelUsesLoadedCodebook(t *testing.T) {
	ram := make([]byte, 0x10000)
	putWords(ram, 0x100, yMapEntry(0, 2, 0, 0), yMapEnd)
	putWords(ram, 0x200, 0x0C000000, 0x1000>>2, 0x8E000000|uint32(0x3FC), 0x2000>>2)
	putWords(ram, 0x1004, 0x640AFF14, 0x320AFF14, 0xFF00FF00)
	putWords(ram, 0x2000, 0x12300000, 0x20000000)
	g := gfxCompositor{RAM: ram, YMap: 0x100, Cels: 0x200}
	g.composeLine(0, 8)
	if g.Line[4] != (gfxPixel{0x64, 10, 20}) || g.Line[5] != (gfxPixel{0x32, 10, 20}) {
		t.Fatalf("first texels %+v %+v", g.Line[4], g.Line[5])
	}
	if g.Line[6] != (gfxPixel{}) || g.Line[12] != (gfxPixel{}) {
		t.Fatalf("transparent texel or right edge drawn: %+v %+v", g.Line[6], g.Line[12])
	}
	g.composeLine(1, 8)
	if g.Line[4].Y != 0x32 {
		t.Fatalf("second row luma 0x%X", g.Line[4].Y)
	}
	g.composeLine(2, 8)
	if g.Line[4] != (gfxPixel{}) {
		t.Fatalf("cel drawn below its block: %+v", g.Line[4])
	}
}

func TestGFXFullCelBlendsOverBackground(t *testing.T) {
	ram := make([]byte, 0x10000)
	putWords(ram, 0x100, yMapEntry(-1, 0, 2, 0), yMapEntry(0, 1, 2, 0)|1<<12, yMapEnd)
	putWords(ram, 0x200, 0x88000000|0x3FC, 0x1000>>2, 0x00100004, 0x80000000, 0, 0, 0, 0, 0, 0, 0xFFFF0000, 0)
	putWords(ram, 0x1000, 0x74A0104C, 0x74A0104C, 0x74A0104C, 0x74A0104C)
	g := gfxCompositor{RAM: ram, YMap: 0x100, Cels: 0x200, Init: 0x640000}
	g.composeLine(-1, 8)
	if want := (gfxPixel{100*0x80>>8 + 100*0x7F>>8, 16, -26}); g.Line[4] != want {
		t.Fatalf("blended pixel %+v, want %+v", g.Line[4], want)
	}
	if g.Line[5].Y != 100*0x7F>>8 || g.Line[3].Y != 100 || g.Line[12].Y != 100 {
		t.Fatalf("second luma or edges wrong: %+v %+v %+v", g.Line[5], g.Line[3], g.Line[12])
	}
}

func TestGFXWriteBackStoresFieldAndInterrupts(t *testing.T) {
	bus := NewBus()
	asic, ram := bus.Asic, bus.RAM[:]
	putWords(ram, 0x100, yMapEntry(-2, 1, 1, 0), yMapEntry(-1, 1, 1, 2), yMapEnd)
	putWords(ram, 0x200, 0x82000000|0x3FC, 0x1000>>2, 0x00000004, 0xFF000000, 0x82000000|0x3FC, 0x1004>>2, 0x00000004, 0xFF000000)
	putWords(ram, 0x1000, 0x10001000, 0x20002000)
	for _, reg := range [][2]uint32{{0x0088, vidIntGFX}, {gfxYMapBaseMaster, 0x80000100}, {gfxCelsBaseMaster, 0x80000200}, {gfxHCounterInit, 4}, {gfxYCounterInit, 0x3FE}, {gfxActiveLines, 4}, {gfxWBDLSize, 8}, {gfxWBDStart, 0x80004000}, {0x6060, gfxIntField}, {gfxControl, gfxEnable | gfxWriteBack | 8}, {gfxWBDConfig, gfxEvenField}} {
		asic.Write(reg[0], reg[1])
	}
	if asic.Read(gfxWBDConfig) != 0 || asic.Read(0x6068) != 0 {
		t.Fatalf("config 0x%X status 0x%X right after the start", asic.Read(gfxWBDConfig), asic.Read(0x6068))
	}
	asic.Tick(asic.GFX.DoneAt - asic.Cycles)
	if asic.Read(0x6068) != gfxIntField || asic.VIDIntStat&vidIntGFX == 0 || asic.BusIntStat&BUS_INT_VIDEO == 0 {
		t.Fatalf("field end status 0x%X video 0x%X bus 0x%X", asic.Read(0x6068), asic.VIDIntStat, asic.BusIntStat)
	}
	if got := binary.BigEndian.Uint32(ram[0x4000:]); got != 0x20802080 {
		t.Fatalf("even field top line 0x%08X", got)
	}
	if got := binary.BigEndian.Uint32(ram[0x4010:]); got != 0 {
		t.Fatalf("even field touched an odd line: 0x%08X", got)
	}
	asic.Write(gfxWBDStart, 0x80004010)
	asic.Write(gfxWBDConfig, gfxOddField)
	if got := binary.BigEndian.Uint32(ram[0x4010:]); got != 0x30803080 {
		t.Fatalf("odd field first line 0x%08X", got)
	}
}

func TestGFXDirectModeFollowsOutputSource(t *testing.T) {
	asic := NewSoloASIC()
	asic.Write(gfxControl, gfxEnable)
	asic.Write(potControl, potUseGfx)
	asic.Tick(videoFramePeriodCycles)
	if asic.GFX.Direct.Load() == nil {
		t.Fatal("direct mode display list not latched at the field start")
	}
	asic.Write(potControl, 0)
	asic.Tick(videoFramePeriodCycles)
	if asic.GFX.Direct.Load() != nil {
		t.Fatal("direct mode still active after the source changed")
	}
}
