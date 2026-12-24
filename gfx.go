package main

import (
	"encoding/binary"
	"math"
	"sync/atomic"
)

const (
	gfxControl        = 0x6004
	gfxCelsBaseMaster = 0x601C
	gfxYMapBaseMaster = 0x6020
	gfxInitColor      = 0x6024
	gfxYCounterInit   = 0x6028
	gfxHCounterInit   = 0x6044
	gfxActiveLines    = 0x604C
	gfxWBDStart       = 0x6080
	gfxWBDLSize       = 0x6084
	gfxWBStride       = 0x608C
	gfxWBDConfig      = 0x6090
	potControl        = 0x9094
	potUseGfx         = 1 << 3
	gfxSoftReset      = 1 << 0
	gfxWriteBack      = 1 << 4
	gfxEnable         = 1 << 7
	gfxIntFrame       = 1 << 2
	gfxIntField       = 1 << 4
	gfxOddField       = 1 << 0
	gfxEvenField      = 1 << 1
	gfxScreen         = 1 << 2
	gfxRepeat         = 1 << 3
	gfxFieldEnables   = gfxOddField | gfxEvenField | gfxScreen
	gfxAddressMask    = 0x03FFFFFC
	gfxLinePixels     = 768
	gfxMaxLineEntries = 4096
	gfxFrameLead      = 2
	gfxDirectTop      = -207
	gfxIdle           = math.MaxUint64
)

const (
	celVQ8x422 = iota
	celDirect422
	celVQ8x444
	celDirect444
	celDirect422Offset
	celDirect422A
	celLoadData
	celVQ4x444
)

type gfxPixel struct{ Y, Cb, Cr int32 }

type gfxCel struct {
	Type, Blend, Alpha                              int32
	Top, Bottom, Left, Right, SlopeLeft, SlopeRight int32
	U, V, URow, VRow, UStep, VStep                  int32
	UMask, VMask                                    uint8
	Texture, Codebook                               uint32
	Stride                                          int32
	BlendColor                                      gfxPixel
}

type gfxCompositor struct {
	RAM              []byte
	YMap, Cels, Init uint32
	Codebook         [16]uint32
	Line             [gfxLinePixels]gfxPixel
	Drawn            uint64
}

type gfxDisplayList struct{ YMap, Cels, Init uint32 }

type gfxUnit struct {
	IntEnable, IntStat, Pending uint32
	DoneAt                      uint64
	Compositor                  gfxCompositor
	Direct                      atomic.Pointer[gfxDisplayList]
}

func signExtend(value uint32, bits uint) int32 { return int32(value<<(32-bits)) >> (32 - bits) }

func gfxColor(value uint32) gfxPixel {
	return gfxPixel{int32(value >> 16 & 0xFF), int32(int8(value >> 8)), int32(int8(value))}
}

func (g *gfxCompositor) word(addr uint32) uint32 {
	if addr &= gfxAddressMask; uint64(addr)+4 <= uint64(len(g.RAM)) {
		return binary.BigEndian.Uint32(g.RAM[addr:])
	}
	return 0
}

func (g *gfxCompositor) composeLine(y int32, half int) {
	color, ymap, cels := gfxColor(g.Init), g.YMap, g.Cels
	for i := range g.Line {
		g.Line[i] = color
	}
	for count := 0; count < gfxMaxLineEntries; count++ {
		entry := g.word(ymap)
		ymap += 4
		if entry&(1<<12) != 0 {
			continue
		}
		top, height := signExtend(entry>>13, 10), int32(entry>>23)
		if top == 511 {
			return
		}
		if height != 0 && (y < top || y >= top+height) {
			continue
		}
		size := [4]uint32{1, 2, 6, 6}[entry>>10&3]
		for id := entry & 0x3FF; count < gfxMaxLineEntries; id += size {
			count++
			addr := cels + id*8
			mode, base := g.word(addr)>>24, g.word(addr+4)<<2&gfxAddressMask
			if mode>>1&7 == celLoadData {
				switch mode >> 4 & 7 {
				case 0:
					for i := range g.Codebook {
						g.Codebook[i] = g.word(base + uint32(i)*4)
					}
				case 1:
					ymap = base
				case 2:
					cels = base
				case 4:
					g.Init = base >> 2
				case 5:
					g.YMap = base
				case 6:
					g.Cels = base
				}
			} else {
				cel := g.loadCel(addr, size, top, height)
				g.drawCel(&cel, y, half)
			}
			if mode&0x80 != 0 {
				break
			}
		}
	}
}

func (g *gfxCompositor) loadCel(addr, size uint32, top, height int32) gfxCel {
	first, second := g.word(addr), g.word(addr+4)
	rowLongs, left := first>>10&0xF, signExtend(first, 10)
	cel := gfxCel{Type: int32(first >> 25 & 7), Blend: int32(first >> 28 & 3), Alpha: 0xFF, Top: top + int32(first>>16&0xFF), Bottom: top + height - int32(second>>24), Left: left << 10, VRow: 0x100, UStep: 0x100, UMask: 0xFF, VMask: 0xFF, Texture: second << 2, BlendColor: gfxPixel{Y: 0xDB}}
	if height == 0 {
		cel.Bottom = math.MaxInt32
	}
	if size > 1 {
		third, fourth := g.word(addr+8), g.word(addr+12)
		rowLongs |= third >> 24 << 4
		cel.UStep, cel.Right = int32(third>>16&0xFF)<<4, signExtend(third, 10)<<10
		cel.VRow, cel.Alpha, cel.Codebook = cel.UStep, int32(fourth>>24), fourth<<2
	}
	cel.Stride = int32(rowLongs + 1)
	if size == 1 {
		pixelsPerLong := [8]int32{8, 2, 4, 1, 2, 2, 0, 8}[cel.Type]
		cel.Right = (left + cel.Stride*pixelsPerLong) << 10
	}
	if size > 2 {
		u, v, leftEdge, rightEdge, masks := g.word(addr+16), g.word(addr+24), g.word(addr+28), g.word(addr+32), g.word(addr+40)
		cel.U, cel.URow = int32(u>>16), signExtend(u, 16)
		cel.V, cel.VRow = int32(v>>16), signExtend(v, 16)
		cel.Left, cel.SlopeLeft = cel.Left|int32(leftEdge>>20&0x3FF), signExtend(leftEdge, 20)
		cel.Right, cel.SlopeRight = cel.Right|int32(rightEdge>>20&0x3FF), signExtend(rightEdge, 20)
		cel.VStep = signExtend(g.word(addr+36), 16)
		cel.UMask, cel.VMask = uint8(masks>>24), uint8(masks>>16)
		cel.UStep = signExtend(masks&0xF000|uint32(cel.UStep)|masks>>8&0xF, 16)
		cel.BlendColor = gfxColor(g.word(addr + 44))
	}
	return cel
}

func (g *gfxCompositor) drawCel(cel *gfxCel, y int32, half int) {
	if y < cel.Top || y >= cel.Bottom {
		return
	}
	row := y - cel.Top
	left, right := int(signExtend(uint32(cel.Left+row*cel.SlopeLeft)>>10, 10)), int(signExtend(uint32(cel.Right+row*cel.SlopeRight)>>10, 10))
	u, v := cel.U+row*cel.URow, cel.V+row*cel.VRow
	first, last := max(left, -half), min(right, half, gfxLinePixels-half)
	if first >= last {
		return
	}
	u, v = u+int32(first-left)*cel.UStep, v+int32(first-left)*cel.VStep
	for x := first; x < last; x++ {
		texel, alpha := g.fetch(cel, int32(int8(uint8(u>>8)&cel.UMask)), int32(int8(uint8(v>>8)&cel.VMask)))
		blendPixel(&g.Line[x+half], texel, alpha, cel)
		u, v = u+cel.UStep, v+cel.VStep
	}
	g.Drawn += uint64(last - first)
}

func (g *gfxCompositor) fetch(cel *gfxCel, u, v int32) (gfxPixel, int32) {
	texel := func(row, column int32) uint32 { return g.word(cel.Texture + uint32(row*cel.Stride+column)*4) }
	var word uint32
	switch cel.Type {
	case celVQ8x422:
		vector := texel(v>>1, u>>3) >> (24 - uint(u>>1&3)*8) & 0xFF
		word = g.word(cel.Codebook + (vector*2+uint32(v&1))*4)
	case celVQ8x444:
		word = g.word(cel.Codebook + (texel(v, u>>2)>>(24-uint(u&3)*8)&0xFF)*4)
	case celVQ4x444:
		vector := texel(v, u>>3) >> (28 - uint(u&7)*4) & 0xF
		if cel.Codebook&gfxAddressMask == 0 {
			word = g.Codebook[vector]
		} else {
			word = g.word(cel.Codebook + vector*4)
		}
	case celDirect444:
		word = texel(v, u)
	default:
		word = texel(v, u>>1)
	}
	luma, alpha := word>>24, int32(0xFF)
	switch cel.Type {
	case celVQ8x444, celVQ4x444, celDirect444:
		alpha = int32(word >> 8 & 0xFF)
	default:
		luma = word >> (24 - uint(u&1)*16) & 0xFF
	}
	if luma == 0xFF {
		alpha = 0
	}
	pixel := gfxPixel{int32(luma), int32(int8(word >> 16)), int32(int8(word))}
	if cel.Type == celDirect422Offset {
		pixel = gfxPixel{max(int32(luma)-16, 0), int32(word>>16&0xFF) - 128, int32(word&0xFF) - 128}
	}
	return pixel, alpha
}

func blendPixel(dst *gfxPixel, src gfxPixel, alpha int32, cel *gfxCel) {
	if alpha == 0xFF {
		alpha = cel.Alpha
	} else if cel.Alpha != 0xFF {
		alpha = alpha * cel.Alpha >> 8
	}
	under, weight := *dst, 0xFF-alpha
	switch cel.Blend {
	case 1:
		weight = 0xFF
	case 2:
		weight = 0
	case 3:
		under = cel.BlendColor
	}
	dst.Y = min(scaleAlpha(src.Y, alpha)+scaleAlpha(under.Y, weight), 0xFF)
	dst.Cb = max(min(scaleAlpha(src.Cb, alpha)+scaleAlpha(under.Cb, weight), 127), -128)
	dst.Cr = max(min(scaleAlpha(src.Cr, alpha)+scaleAlpha(under.Cr, weight), 127), -128)
}

func scaleAlpha(value, alpha int32) int32 {
	if alpha == 0xFF {
		return value
	}
	return value * alpha >> 8
}

func (g *gfxCompositor) storeLine(dst []byte) {
	for i := 0; i+4 <= len(dst); i += 4 {
		a, b := g.Line[i/2], g.Line[i/2+1]
		cb, cr := (a.Cb+b.Cb)>>1, (a.Cr+b.Cr)>>1
		dst[i], dst[i+1] = byte(min(a.Y, 219)+16), byte(max(min(cb, 112), -112)+128)
		dst[i+2], dst[i+3] = byte(min(b.Y, 219)+16), byte(max(min(cr, 112), -112)+128)
	}
}

func (a *SoloASIC) startWriteBack() {
	control, config := a.Regs[gfxControl], a.Regs[gfxWBDConfig]
	if a.GFX.DoneAt != gfxIdle || config&gfxFieldEnables == 0 || control&(gfxEnable|gfxWriteBack|gfxSoftReset) != gfxEnable|gfxWriteBack {
		return
	}
	if config&gfxRepeat == 0 {
		a.Regs[gfxWBDConfig] = config &^ gfxFieldEnables
	}
	g := &a.GFX.Compositor
	g.YMap, g.Cels, g.Init, g.Drawn = a.Regs[gfxYMapBaseMaster], a.Regs[gfxCelsBaseMaster], a.Regs[gfxInitColor], 0
	width, lines := int(a.Regs[gfxWBDLSize]&0x3FE), int32(a.Regs[gfxActiveLines]&0x1FF)
	top, half := signExtend(a.Regs[gfxYCounterInit], 10)&^1, min(int(a.Regs[gfxHCounterInit]&0x3FF), gfxLinePixels/2)
	start, stride := int(a.Regs[gfxWBDStart]&gfxAddressMask), (width+int(a.Regs[gfxWBStride]&0x3FE))*2
	width = min(width, half*2)
	compose := func(field, offset int32) {
		for line := field; line < lines; line += 2 {
			g.composeLine(top+line, half)
			if at := start + int(line+offset)*stride; at+width*2 <= len(g.RAM) {
				g.storeLine(g.RAM[at : at+width*2])
			}
		}
		g.Drawn += uint64(width/2) * uint64(lines/2)
	}
	switch {
	case config&gfxScreen != 0:
		compose(1, gfxFrameLead)
		compose(0, gfxFrameLead)
		a.GFX.Pending = gfxIntFrame | gfxIntField
	case config&gfxEvenField != 0:
		compose(0, 0)
		a.GFX.Pending = gfxIntField
	default:
		compose(1, -1)
		a.GFX.Pending = gfxIntField
	}
	a.GFX.DoneAt, a.NextEvent = a.Cycles+g.Drawn*2, 0
}

func (a *SoloASIC) finishWriteBack() {
	a.GFX.DoneAt = gfxIdle
	a.GFX.IntStat |= a.GFX.Pending
	a.updateGFXInterrupt()
	a.startWriteBack()
}

func (a *SoloASIC) updateGFXInterrupt() {
	if a.GFX.IntStat&a.GFX.IntEnable != 0 {
		a.VIDIntStat |= vidIntGFX
	}
	a.updateVideoInterrupt()
}

func (a *SoloASIC) latchDisplayList() {
	if a.Regs[potControl]&potUseGfx == 0 || a.Regs[gfxControl]&(gfxEnable|gfxWriteBack|gfxSoftReset) != gfxEnable {
		a.GFX.Direct.Store(nil)
		return
	}
	a.GFX.Direct.Store(&gfxDisplayList{a.Regs[gfxYMapBaseMaster], a.Regs[gfxCelsBaseMaster], a.Regs[gfxInitColor]})
}

func composeDirect(ram []byte, list *gfxDisplayList) []byte {
	g := gfxCompositor{RAM: ram, YMap: list.YMap, Cels: list.Cels, Init: list.Init}
	frame := make([]byte, videoWidth*videoHeight*2)
	for row := 0; row < videoHeight; row++ {
		g.composeLine(gfxDirectTop+int32(row), videoWidth/2)
		g.storeLine(frame[row*videoWidth*2 : (row+1)*videoWidth*2])
	}
	return frame
}
