package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	compiledCodeSize     = 32 << 20
	compiledBlockReserve = 32 << 10
	compiledCodeStart    = 16
	kseg0                = 0x80000000
	kseg1Bit             = 0x20000000
	memCommitReserve     = 0x3000
	pageExecuteReadWrite = 0x40
	systemCounter        = 0x04000048
)

const (
	rax = iota
	rcx
	rdx
)

const (
	regsOffset     = int(unsafe.Offsetof(CPU{}.Regs))
	hiOffset       = int(unsafe.Offsetof(CPU{}.HI))
	loOffset       = int(unsafe.Offsetof(CPU{}.LO))
	pcOffset       = int(unsafe.Offsetof(CPU{}.PC))
	fprOffset      = int(unsafe.Offsetof(CPU{}.FPR))
	cop0Offset     = int(unsafe.Offsetof(CPU{}.COP0))
	delayOffset    = int(unsafe.Offsetof(CPU{}.DelaySlot))
	delayPCOffset  = int(unsafe.Offsetof(CPU{}.DelayPC))
	branchPCOffset = int(unsafe.Offsetof(CPU{}.DelayBranchPC))
	cyclesOffset   = int(unsafe.Offsetof(CPU{}.StepCycles))
	endOffset      = int(unsafe.Offsetof(CPU{}.directEnd))
	romFromRAM     = uint32(unsafe.Offsetof(Bus{}.ROM) - unsafe.Offsetof(Bus{}.RAM))
)

type compiledCode struct {
	ready  bool
	memory []byte
	used   int
	table  []uint32
}

var guestCode compiledCode

func enterCompiled(entry uintptr, cpu *CPU, ram *byte, table *uint32, code unsafe.Pointer, steps uint64) uint64

func (g *compiledCode) prepare() {
	g.ready, g.used, g.table = true, compiledCodeStart, make([]uint32, RAM_SIZE/4)
	kernel, err := syscall.LoadLibrary("kernel32.dll")
	if err != nil {
		fmt.Fprintf(os.Stderr, "guest code compiler: %v\n", err)
		return
	}
	var allocate func(uintptr, uintptr, uint32, uint32) unsafe.Pointer
	purego.RegisterLibFunc(&allocate, uintptr(kernel), "VirtualAlloc")
	if memory := allocate(0, compiledCodeSize, memCommitReserve, pageExecuteReadWrite); memory != nil {
		g.memory = unsafe.Slice((*byte)(memory), compiledCodeSize)
	} else {
		fmt.Fprintln(os.Stderr, "guest code compiler: no executable memory")
	}
}

func compiledSlot(pc uint32) (uint32, bool) {
	return (pc - kseg0) >> 2, pc-kseg0 < RAM_SIZE && pc&3 == 0
}

func (c *CPU) runCompiled(limit uint64) uint64 {
	g := &guestCode
	if !g.ready {
		g.prepare()
	}
	remaining := limit
	for remaining != 0 && !c.DelaySlot {
		slot, ok := compiledSlot(c.PC)
		if !ok || g.table[slot] == 0 && !g.compile(c.Bus.RAM[:], c.PC) {
			break
		}
		base := unsafe.Pointer(unsafe.SliceData(g.memory))
		remaining = enterCompiled(uintptr(base)+uintptr(g.table[slot]), c, &c.Bus.RAM[0], &g.table[0], base, remaining)
		if slot, ok = compiledSlot(c.PC); !ok || g.table[slot] != 0 {
			break
		}
	}
	return limit - remaining
}

type blockExit struct {
	from   int
	done   int
	pc     uint32
	taken  bool
	fixed  bool
	target uint32
}

type romLoad struct {
	from, back, loaded int
	width              uint32
	exit               blockExit
}

type blockAssembler struct {
	code  []byte
	exits []blockExit
	roms  []romLoad
	here  blockExit
}

func (g *compiledCode) compile(ram []byte, pc uint32) bool {
	if len(g.memory) == 0 {
		return false
	}
	words, branch := scanBlock(ram, pc)
	if len(words) == 0 {
		return false
	}
	if g.used+compiledBlockReserve > len(g.memory) {
		clear(g.table)
		g.used = compiledCodeStart
	}
	a, count := &blockAssembler{}, len(words)
	a.emit(0x49, 0x83, 0xF8, byte(count))
	a.here = blockExit{pc: pc}
	a.leave(0x82)
	changed := []int{}
	offset := pc - kseg0
	for i := 0; i < count; i += 2 {
		at := offset + uint32(i)*4
		if i+1 < count {
			a.emit(0x48, 0xB8)
			a.code = append(a.code, ram[at:at+8]...)
			a.emit(0x48, 0x39, 0x86)
			a.imm(at)
		} else {
			a.emit(0x81, 0xBE)
			a.imm(at)
			a.code = append(a.code, ram[at:at+4]...)
		}
		changed = append(changed, a.jump(0x85))
	}
	plain := count
	if branch {
		plain -= 2
	}
	for i := 0; i < plain; i++ {
		a.here = blockExit{done: i, pc: pc + uint32(i)*4}
		a.instruction(words[i])
	}
	if branch {
		a.branch(words[plain], words[plain+1], pc+uint32(plain)*4, count)
	} else {
		a.chain(count, pc+uint32(count)*4)
	}
	a.finishROMLoads()
	for _, exit := range a.exits {
		a.land(exit.from)
		a.leaveAt(exit)
	}
	for _, from := range changed {
		a.land(from)
	}
	a.emit(0x41, 0xC7, 0x81)
	a.imm(offset)
	a.imm(0)
	a.leaveAt(blockExit{pc: pc})
	copy(g.memory[g.used:], a.code)
	g.table[offset>>2] = uint32(g.used)
	g.used += (len(a.code) + 15) &^ 15
	return true
}

func scanBlock(ram []byte, pc uint32) (words []uint32, branch bool) {
	fetch := func(pc uint32) (uint32, bool) {
		if pc-kseg0 > RAM_SIZE-4 || !fastStepPC(pc) {
			return 0, false
		}
		return binary.BigEndian.Uint32(ram[pc-kseg0:]), true
	}
	plain := func(inst uint32) bool { return (&blockAssembler{}).instruction(inst) }
	for len(words) < compiledBlockSteps-1 {
		inst, ok := fetch(pc)
		if !ok {
			break
		}
		if isBranch(inst) {
			if slot, ok := fetch(pc + 4); ok && plain(slot) {
				return append(words, inst, slot), true
			}
			break
		}
		if !plain(inst) {
			break
		}
		words, pc = append(words, inst), pc+4
	}
	return words, false
}

func isBranch(inst uint32) bool {
	op, function, rt := inst>>26, inst&0x3F, inst>>16&31
	return op == 0 && (function == 8 || function == 9) || op == 1 && (rt < 4 || rt == 0x10 || rt == 0x11) || op >= 2 && op < 8 || op >= 0x14 && op < 0x18
}

func (a *blockAssembler) emit(code ...byte) { a.code = append(a.code, code...) }

func (a *blockAssembler) imm(value uint32) { a.code = binary.LittleEndian.AppendUint32(a.code, value) }

func (a *blockAssembler) jump(condition byte) int {
	a.emit(0x0F, condition)
	a.imm(0)
	return len(a.code)
}

func (a *blockAssembler) land(from int) {
	binary.LittleEndian.PutUint32(a.code[from-4:], uint32(len(a.code)-from))
}

func (a *blockAssembler) leave(condition byte) {
	exit := a.here
	exit.from = a.jump(condition)
	a.exits = append(a.exits, exit)
}

func (a *blockAssembler) cpu(register, offset int, code ...byte) {
	a.emit(code...)
	if offset < 128 {
		a.emit(0x43|byte(register<<3), byte(offset))
	} else {
		a.emit(0x83 | byte(register<<3))
		a.imm(uint32(offset))
	}
}

func (a *blockAssembler) load64(register, offset int)     { a.cpu(register, offset, 0x48, 0x8B) }
func (a *blockAssembler) load32(register, offset int)     { a.cpu(register, offset, 0x8B) }
func (a *blockAssembler) loadSigned(register, offset int) { a.cpu(register, offset, 0x48, 0x63) }
func (a *blockAssembler) store64(register, offset int)    { a.cpu(register, offset, 0x48, 0x89) }
func (a *blockAssembler) store32(register, offset int)    { a.cpu(register, offset, 0x89) }
func (a *blockAssembler) signExtend()                     { a.emit(0x48, 0x98) }

func (a *blockAssembler) set32(offset int, value uint32) {
	a.cpu(0, offset, 0xC7)
	a.imm(value)
}

func (a *blockAssembler) set64(offset int, value uint32) {
	a.cpu(0, offset, 0x48, 0xC7)
	a.imm(value)
}

func (a *blockAssembler) spend(steps int) {
	if steps != 0 {
		a.emit(0x49, 0x83, 0xE8, byte(steps))
	}
}

func (a *blockAssembler) leaveAt(exit blockExit) {
	a.spend(exit.done)
	a.set32(pcOffset, exit.pc)
	if exit.taken {
		a.cpu(0, delayOffset, 0xC6)
		a.emit(1)
		a.set32(branchPCOffset, exit.pc-4)
		if exit.fixed {
			a.set32(delayPCOffset, exit.target)
		}
	}
	a.emit(0xC3)
}

func (a *blockAssembler) enterFound(missing ...int) {
	a.emit(0x85, 0xC9)
	missing = append(missing, a.jump(0x84))
	a.emit(0x4C, 0x01, 0xD1, 0xFF, 0xE1)
	for _, from := range missing {
		a.land(from)
	}
}

func (a *blockAssembler) chain(steps int, target uint32) {
	a.spend(steps)
	if _, ok := compiledSlot(target); ok {
		a.emit(0x41, 0x8B, 0x89)
		a.imm(target - kseg0)
		a.enterFound()
	}
	a.leaveAt(blockExit{pc: target})
}

func (a *blockAssembler) chainRegister(steps int) {
	a.spend(steps)
	a.load32(rax, delayPCOffset)
	a.store32(rax, pcOffset)
	a.emit(0x8D, 0x88)
	a.imm(kseg0)
	a.emit(0x81, 0xF9)
	a.imm(RAM_SIZE)
	outside := a.jump(0x83)
	a.emit(0xA8, 0x03)
	unaligned := a.jump(0x85)
	a.emit(0x41, 0x8B, 0x0C, 0x09)
	a.enterFound(outside, unaligned)
	a.emit(0xC3)
}

func (a *blockAssembler) branch(inst, slot, pc uint32, count int) {
	rs, rt, rd := guestRegister(inst>>21), guestRegister(inst>>16), inst>>11&31
	link := uint32(int32(pc + 8))
	target := pc + 4 + uint32(int32(int16(inst)))<<2
	delay := blockExit{done: count - 1, pc: pc + 4, taken: true, fixed: true, target: target}
	jumpTo := func(target uint32) {
		a.here = delay
		a.here.target = target
		a.instruction(slot)
		a.chain(count, target)
	}
	condition := byte(0)
	switch op := inst >> 26; op {
	case 0x00:
		a.load32(rax, rs)
		a.store32(rax, delayPCOffset)
		if inst&0x3F == 0x09 && rd != 0 {
			a.set64(guestRegister(rd), link)
		}
		a.here = delay
		a.here.fixed = false
		a.instruction(slot)
		a.chainRegister(count)
		return
	case 0x02, 0x03:
		if op == 0x03 {
			a.set64(guestRegister(31), link)
		}
		jumpTo(pc&0xF0000000 | inst&0x03FFFFFF<<2)
		return
	case 0x01:
		condition = 0x8C | byte(inst>>16&1)
		a.cpu(7, rs, 0x48, 0x83)
		a.emit(0)
		if inst>>16&0x10 != 0 {
			a.set64(guestRegister(31), link)
		}
	case 0x04, 0x05, 0x14, 0x15:
		condition = 0x84 | byte(op&1)
		a.load64(rax, rs)
		a.cpu(rax, rt, 0x48, 0x3B)
	default:
		condition = 0x8E | byte(op&1)
		a.cpu(7, rs, 0x48, 0x83)
		a.emit(0)
	}
	taken := a.jump(condition)
	if inst>>26 >= 0x14 || inst>>26 == 1 && inst>>16&0x12 == 2 {
		a.chain(count-1, pc+8)
	} else {
		a.here = blockExit{done: count - 1, pc: pc + 4}
		a.instruction(slot)
		a.chain(count, pc+8)
	}
	a.land(taken)
	jumpTo(target)
}

func guestRegister(index uint32) int { return regsOffset + int(index&31)*8 }

func (a *blockAssembler) address(rs int, immediate, width uint32, rom bool) {
	a.load32(rax, rs)
	a.emit(0x05)
	a.imm(immediate + kseg0)
	a.emit(0x25)
	a.imm(^uint32(kseg1Bit))
	a.emit(0x3D)
	a.imm(RAM_SIZE - width)
	if !rom {
		a.leave(0x87)
		return
	}
	from := a.jump(0x87)
	a.roms = append(a.roms, romLoad{from: from, back: len(a.code), width: width, exit: a.here})
}

func (a *blockAssembler) finishROMLoads() {
	for _, load := range a.roms {
		a.land(load.from)
		if load.loaded != 0 {
			a.emit(0x3D)
			a.imm(systemCounter)
			other := a.jump(0x85)
			a.emit(0x49, 0x8D, 0x40, byte(-1-load.exit.done))
			a.cpu(rax, cyclesOffset, 0x48, 0x0F, 0xAF)
			a.load64(rcx, endOffset)
			a.emit(0x48, 0x29, 0xC1, 0x48, 0xD1, 0xE9, 0x48, 0x63, 0xC1)
			a.jumpBack(load.loaded)
			a.land(other)
		}
		a.emit(0x8D, 0x88)
		a.imm(^uint32(ROM_BASE) + 1)
		a.emit(0x81, 0xF9)
		a.imm(ROM_MAX - load.width)
		a.here = load.exit
		a.leave(0x87)
		a.emit(0x8D, 0x81)
		a.imm(romFromRAM)
		a.jumpBack(load.back)
	}
}

func (a *blockAssembler) jumpBack(to int) {
	a.emit(0xE9)
	a.imm(uint32(to - len(a.code) - 4))
}

func (a *blockAssembler) aligned() {
	a.emit(0xA8, 0x03)
	a.leave(0x85)
}

func (a *blockAssembler) floatUsable() {
	a.cpu(0, cop0Offset+Status*4, 0xF7)
	a.imm(statusCU1)
	a.leave(0x84)
}

func (a *blockAssembler) flag(condition byte) { a.emit(0x0F, condition, 0xC0, 0x0F, 0xB6, 0xC0) }

func (a *blockAssembler) product() {
	a.emit(0x48, 0x63, 0xC8)
	a.store64(rcx, loOffset)
	a.emit(0x48, 0xC1, 0xF8, 0x20)
	a.store64(rax, hiOffset)
}

func (a *blockAssembler) instruction(inst uint32) bool {
	rs, rt, rd, shift := guestRegister(inst>>21), guestRegister(inst>>16), guestRegister(inst>>11), byte(inst>>6&31)
	immediate, unsigned := uint32(int32(int16(inst))), inst&0xFFFF
	op := inst >> 26
	result, target := inst>>16&31, rt
	if op == 0 || op == 0x1C {
		result, target = inst>>11&31, rd
	}
	switch op {
	case 0x00:
		switch function := inst & 0x3F; function {
		case 0x00, 0x02, 0x03:
			a.load32(rax, rt)
			a.emit(0xC1, []byte{0xE0, 0, 0xE8, 0xF8}[function], shift)
			a.signExtend()
		case 0x04, 0x06, 0x07:
			a.load32(rcx, rs)
			a.load32(rax, rt)
			a.emit(0xD3, []byte{0xE0, 0, 0xE8, 0xF8}[function-4])
			a.signExtend()
		case 0x0A, 0x0B:
			a.load64(rax, rs)
			a.load64(rcx, rd)
			a.cpu(7, rt, 0x48, 0x83)
			a.emit(0, 0x48, 0x0F, 0x45-byte(function&1), 0xC1)
		case 0x10:
			a.load64(rax, hiOffset)
		case 0x12:
			a.load64(rax, loOffset)
		case 0x11, 0x13:
			a.load64(rax, rs)
			a.store64(rax, map[uint32]int{0x11: hiOffset, 0x13: loOffset}[function])
			return true
		case 0x18, 0x19:
			if function == 0x18 {
				a.loadSigned(rax, rs)
				a.loadSigned(rcx, rt)
			} else {
				a.load32(rax, rs)
				a.load32(rcx, rt)
			}
			a.emit(0x48, 0x0F, 0xAF, 0xC1)
			a.product()
			return true
		case 0x1A, 0x1B:
			if function == 0x1A {
				a.loadSigned(rax, rs)
				a.loadSigned(rcx, rt)
			} else {
				a.load32(rax, rs)
				a.load32(rcx, rt)
			}
			a.emit(0x85, 0xC9)
			a.leave(0x84)
			if function == 0x1A {
				a.emit(0x48, 0x99, 0x48, 0xF7, 0xF9)
			} else {
				a.emit(0x31, 0xD2, 0xF7, 0xF1)
			}
			a.signExtend()
			a.store64(rax, loOffset)
			a.emit(0x48, 0x63, 0xD2)
			a.store64(rdx, hiOffset)
			return true
		case 0x1D:
			a.load64(rax, rs)
			a.cpu(4, rt, 0x48, 0xF7)
			a.store64(rax, loOffset)
			a.store64(rdx, hiOffset)
			return true
		case 0x20, 0x21, 0x22, 0x23:
			a.load32(rax, rs)
			a.cpu(rax, rt, []byte{0x03, 0x2B}[function>>1&1])
			a.signExtend()
		case 0x24, 0x25, 0x26, 0x27:
			a.load64(rax, rs)
			a.cpu(rax, rt, 0x48, []byte{0x23, 0x0B, 0x33, 0x0B}[function&3])
			if function == 0x27 {
				a.emit(0x48, 0xF7, 0xD0)
			}
		case 0x2A:
			a.load32(rax, rs)
			a.cpu(rax, rt, 0x3B)
			a.flag(0x9C)
		case 0x2B:
			a.load64(rax, rs)
			a.cpu(rax, rt, 0x48, 0x3B)
			a.flag(0x92)
		case 0x2C, 0x2D, 0x2E, 0x2F:
			a.load64(rax, rs)
			a.cpu(rax, rt, 0x48, []byte{0x03, 0x2B}[function>>1&1])
		case 0x38, 0x3A, 0x3B, 0x3C, 0x3E, 0x3F:
			a.load64(rax, rt)
			a.emit(0x48, 0xC1, []byte{0xE0, 0, 0xE8, 0xF8}[function&3], shift+byte(function>>2&1)*32)
		default:
			return false
		}
	case 0x08, 0x09:
		a.load32(rax, rs)
		a.emit(0x05)
		a.imm(immediate)
		a.signExtend()
	case 0x0A, 0x0B:
		a.load32(rax, rs)
		a.emit(0x3D)
		a.imm(immediate)
		a.flag([]byte{0x9C, 0x92}[op&1])
	case 0x0C, 0x0D, 0x0E:
		a.load32(rax, rs)
		a.emit([]byte{0x25, 0x0D, 0x35}[op-0x0C])
		a.imm(unsigned)
		a.signExtend()
	case 0x0F:
		if result != 0 {
			a.set64(target, inst<<16)
		}
		return true
	case 0x10:
		if register := inst >> 11 & 31; inst>>21&31 != 0 || register == Count || register == Random {
			return false
		} else {
			a.loadSigned(rax, cop0Offset+int(register)*4)
		}
	case 0x11:
		switch float := fprOffset + int(inst>>11&31)*4; inst >> 21 & 31 {
		case 0x00:
			a.floatUsable()
			a.loadSigned(rax, float)
		case 0x04:
			a.floatUsable()
			a.load32(rax, rt)
			a.store32(rax, float)
			return true
		default:
			return false
		}
	case 0x18, 0x19:
		a.load64(rax, rs)
		a.emit(0x48, 0x05)
		a.imm(immediate)
	case 0x1C:
		switch inst & 0x3F {
		case 0x00, 0x01:
			if inst&1 == 0 {
				a.loadSigned(rax, rs)
				a.loadSigned(rcx, rt)
			} else {
				a.load32(rax, rs)
				a.load32(rcx, rt)
			}
			a.emit(0x48, 0x0F, 0xAF, 0xC1)
			a.load64(rdx, hiOffset)
			a.emit(0x48, 0xC1, 0xE2, 0x20)
			a.load32(rcx, loOffset)
			a.emit(0x48, 0x09, 0xCA, 0x48, 0x01, 0xD0)
			a.product()
			a.emit(0x48, 0x89, 0xC8)
		case 0x02:
			a.load32(rax, rs)
			a.cpu(rax, rt, 0x0F, 0xAF)
			a.signExtend()
		default:
			return false
		}
	case 0x20:
		a.address(rs, immediate, 1, true)
		a.emit(0x48, 0x0F, 0xBE, 0x04, 0x06)
	case 0x24:
		a.address(rs, immediate, 1, true)
		a.emit(0x0F, 0xB6, 0x04, 0x06)
	case 0x21, 0x25:
		a.address(rs, immediate, 2, true)
		a.emit(0x0F, 0xB7, 0x04, 0x06, 0x66, 0xC1, 0xC0, 0x08)
		if op == 0x21 {
			a.emit(0x48, 0x0F, 0xBF, 0xC0)
		}
	case 0x23:
		a.address(rs, immediate, 4, true)
		a.aligned()
		a.emit(0x8B, 0x04, 0x06, 0x0F, 0xC8)
		a.signExtend()
		a.roms[len(a.roms)-1].loaded = len(a.code)
	case 0x22, 0x26:
		a.load32(rax, rs)
		a.emit(0x05)
		a.imm(immediate + kseg0)
		a.emit(0x25)
		a.imm(^uint32(kseg1Bit))
		a.emit(0x89, 0xC1, 0x83, 0xE1, 0x03, 0x83, 0xE0, 0xFC, 0x3D)
		a.imm(RAM_SIZE - 4)
		a.leave(0x87)
		a.emit(0x8B, 0x04, 0x06, 0x0F, 0xC8)
		if op == 0x22 {
			a.emit(0xC1, 0xE1, 0x03, 0xD3, 0xE0, 0xBA)
			a.imm(1)
			a.emit(0xD3, 0xE2, 0xFF, 0xCA)
		} else {
			a.emit(0x83, 0xF1, 0x03, 0xC1, 0xE1, 0x03, 0xD3, 0xE8, 0xBA)
			a.imm(0xFFFFFFFF)
			a.emit(0xD3, 0xEA, 0xF7, 0xD2)
		}
		a.cpu(rdx, rt, 0x23)
		a.emit(0x09, 0xD0)
		a.signExtend()
	case 0x37:
		a.address(rs, immediate, 8, false)
		a.emit(0x48, 0x8B, 0x04, 0x06, 0x48, 0x0F, 0xC8)
	case 0x28:
		a.address(rs, immediate, 1, false)
		a.load32(rcx, rt)
		a.emit(0x88, 0x0C, 0x06)
		return true
	case 0x29:
		a.address(rs, immediate, 2, false)
		a.load32(rcx, rt)
		a.emit(0x66, 0xC1, 0xC1, 0x08, 0x66, 0x89, 0x0C, 0x06)
		return true
	case 0x2B:
		a.address(rs, immediate, 4, false)
		a.aligned()
		a.load32(rcx, rt)
		a.emit(0x0F, 0xC9, 0x89, 0x0C, 0x06)
		return true
	case 0x3F:
		a.address(rs, immediate, 8, false)
		a.load64(rcx, rt)
		a.emit(0x48, 0x0F, 0xC9, 0x48, 0x89, 0x0C, 0x06)
		return true
	case 0x2F:
		return true
	case 0x31, 0x39:
		a.address(rs, immediate, 4, false)
		a.aligned()
		a.floatUsable()
		if float := fprOffset + int(inst>>16&31)*4; op == 0x31 {
			a.emit(0x8B, 0x04, 0x06, 0x0F, 0xC8)
			a.store32(rax, float)
		} else {
			a.load32(rcx, float)
			a.emit(0x0F, 0xC9, 0x89, 0x0C, 0x06)
		}
		return true
	default:
		return false
	}
	if result != 0 {
		a.store64(rax, target)
	}
	return true
}
