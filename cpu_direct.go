package main

import (
	"encoding/binary"
	"math/bits"
)

const compiledBlockSteps = 64

func (b *Bus) directRAM() bool {
	return !b.PollEveryCycle && !b.TraceMemory && !b.Tracking && !b.TraceCPU && !b.TraceDeviceField && !b.SkipNullCleanup && !b.PersistModemDeviceStatus && !b.TracePage
}

func directAddress(addr, width uint32) (uint32, bool) {
	offset := addr & 0x1FFFFFFF
	return offset, addr>>30 == 2 && offset <= RAM_SIZE-width
}

func (b *Bus) directLoad(addr, width uint32) ([]byte, bool) {
	if offset, ok := directAddress(addr, width); ok {
		return b.RAM[offset : offset+width], true
	}
	if offset := addr&0x1FFFFFFF - ROM_BASE; addr>>30 == 2 && offset <= ROM_MAX-width {
		return b.ROM[offset : offset+width], true
	}
	return nil, false
}

func (c *CPU) directSteps(limit int) uint64 {
	a, cycles := c.Bus.Asic, c.StepCycles
	if limit <= 0 || !c.Bus.directRAM() || a.Cycles+cycles >= a.NextEvent || c.COP0[Cause]&c.COP0[Status]&0xFF00 != 0 && c.COP0[Status]&7 == 1 {
		return 0
	}
	steps := min(uint64(limit), (a.NextEvent-1-a.Cycles)/cycles)
	if compare, count := c.COP0[Compare], c.COP0[Count]; compare != 0 && c.COP0[Cause]&0x8000 == 0 {
		if count >= compare {
			return 0
		}
		steps = min(steps, uint64(compare-count-1)*2/cycles)
	}
	return steps
}

func (c *CPU) advanceDirect(steps uint64) {
	cycles, before := steps*c.StepCycles, c.Steps
	c.Steps += cycles
	c.Bus.Asic.Cycles += cycles
	c.COP0[Count] += uint32(c.Steps>>1 - before>>1)
	random, wired := uint64(c.COP0[Random]), uint64(c.COP0[Wired])
	if random >= wired && steps <= random-wired {
		c.COP0[Random] = uint32(random - steps)
		return
	}
	if random > wired {
		steps -= random - wired
	}
	period := uint64(1)
	if wired < NumTLB-1 {
		period = NumTLB - wired
	}
	c.COP0[Random] = uint32(NumTLB - 1 - (steps-1)%period)
}

func (c *CPU) runDirect(limit int) int {
	steps, done := c.directSteps(limit), uint64(0)
	c.directEnd = c.Bus.Asic.Cycles + steps*c.StepCycles
	for done < steps {
		done += c.runCompiled(steps - done)
		burst := steps - done
		if burst > compiledBlockSteps {
			burst = 1
		}
		interpreted := c.interpret(burst)
		if done += interpreted; interpreted == 0 {
			break
		}
	}
	if done != 0 {
		c.advanceDirect(done)
	}
	return int(done)
}

func (c *CPU) interpret(steps uint64) uint64 {
	regs, ram := &c.Regs, &c.Bus.RAM
	pc, delay, target, branchPC := c.PC, c.DelaySlot, c.DelayPC, c.DelayBranchPC
	done := uint64(0)
run:
	for done < steps {
		offset := pc & 0x1FFFFFFF
		if pc>>30 != 2 || offset > RAM_SIZE-4 || pc == 0x80221AB8 || pc == 0x8024C098 {
			break
		}
		inst := binary.BigEndian.Uint32(ram[offset : offset+4])
		rs, rt, rd, shamt := inst>>21&31, inst>>16&31, inst>>11&31, inst>>6&31
		rsv, rtv := regs[rs], regs[rt]
		immediate := uint32(int32(int16(inst)))
		next, branch := pc+4, false
		if delay {
			next = target
		}
		switch inst >> 26 {
		case 0x00:
			switch inst & 0x3F {
			case 0x00:
				regs[rd] = uint64(int32(uint32(rtv) << shamt))
			case 0x02:
				regs[rd] = uint64(int32(uint32(rtv) >> shamt))
			case 0x03:
				regs[rd] = uint64(int32(rtv) >> shamt)
			case 0x04:
				regs[rd] = uint64(int32(uint32(rtv) << (rsv & 31)))
			case 0x06:
				regs[rd] = uint64(int32(uint32(rtv) >> (rsv & 31)))
			case 0x07:
				regs[rd] = uint64(int32(rtv) >> (rsv & 31))
			case 0x08:
				branch, target = true, uint32(rsv)
			case 0x09:
				regs[rd] = uint64(int32(pc + 8))
				branch, target = true, uint32(rsv)
			case 0x0A:
				if rtv == 0 {
					regs[rd] = rsv
				}
			case 0x0B:
				if rtv != 0 {
					regs[rd] = rsv
				}
			case 0x10:
				regs[rd] = c.HI
			case 0x11:
				c.HI = rsv
			case 0x12:
				regs[rd] = c.LO
			case 0x13:
				c.LO = rsv
			case 0x18:
				result := int64(int32(rsv)) * int64(int32(rtv))
				c.LO, c.HI = uint64(int32(result)), uint64(int32(result>>32))
			case 0x19:
				result := uint64(uint32(rsv)) * uint64(uint32(rtv))
				c.LO, c.HI = uint64(int32(result)), uint64(int32(result>>32))
			case 0x1A:
				if uint32(rtv) == 0 {
					break run
				}
				c.LO, c.HI = uint64(int32(rsv)/int32(rtv)), uint64(int32(rsv)%int32(rtv))
			case 0x1B:
				if uint32(rtv) == 0 {
					break run
				}
				c.LO, c.HI = uint64(int32(uint32(rsv)/uint32(rtv))), uint64(int32(uint32(rsv)%uint32(rtv)))
			case 0x1D:
				c.HI, c.LO = bits.Mul64(rsv, rtv)
			case 0x20, 0x21:
				regs[rd] = uint64(int32(uint32(rsv) + uint32(rtv)))
			case 0x22, 0x23:
				regs[rd] = uint64(int32(uint32(rsv) - uint32(rtv)))
			case 0x24:
				regs[rd] = rsv & rtv
			case 0x25:
				regs[rd] = rsv | rtv
			case 0x26:
				regs[rd] = rsv ^ rtv
			case 0x27:
				regs[rd] = ^(rsv | rtv)
			case 0x2A:
				regs[rd] = 0
				if int32(rsv) < int32(rtv) {
					regs[rd] = 1
				}
			case 0x2B:
				regs[rd] = 0
				if rsv < rtv {
					regs[rd] = 1
				}
			case 0x2C, 0x2D:
				regs[rd] = rsv + rtv
			case 0x2E, 0x2F:
				regs[rd] = rsv - rtv
			case 0x38:
				regs[rd] = rtv << shamt
			case 0x3A:
				regs[rd] = rtv >> shamt
			case 0x3B:
				regs[rd] = uint64(int64(rtv) >> shamt)
			case 0x3C:
				regs[rd] = rtv << (shamt + 32)
			case 0x3E:
				regs[rd] = rtv >> (shamt + 32)
			case 0x3F:
				regs[rd] = uint64(int64(rtv) >> (shamt + 32))
			default:
				break run
			}
		case 0x01:
			switch rt {
			case 0x00:
				branch = int64(rsv) < 0
			case 0x01:
				branch = int64(rsv) >= 0
			case 0x02:
				if branch = int64(rsv) < 0; !branch {
					next = pc + 8
				}
			case 0x03:
				if branch = int64(rsv) >= 0; !branch {
					next = pc + 8
				}
			case 0x10:
				regs[31], branch = uint64(int32(pc+8)), int64(rsv) < 0
			case 0x11:
				regs[31], branch = uint64(int32(pc+8)), int64(rsv) >= 0
			default:
				break run
			}
			if branch {
				target = pc + 4 + immediate<<2
			}
		case 0x02:
			branch, target = true, pc&0xF0000000|inst&0x03FFFFFF<<2
		case 0x03:
			regs[31] = uint64(int32(pc + 8))
			branch, target = true, pc&0xF0000000|inst&0x03FFFFFF<<2
		case 0x04:
			if rsv == rtv {
				branch, target = true, pc+4+immediate<<2
			}
		case 0x05:
			if rsv != rtv {
				branch, target = true, pc+4+immediate<<2
			}
		case 0x06:
			if int64(rsv) <= 0 {
				branch, target = true, pc+4+immediate<<2
			}
		case 0x07:
			if int64(rsv) > 0 {
				branch, target = true, pc+4+immediate<<2
			}
		case 0x14:
			if rsv == rtv {
				branch, target = true, pc+4+immediate<<2
			} else {
				next = pc + 8
			}
		case 0x15:
			if rsv != rtv {
				branch, target = true, pc+4+immediate<<2
			} else {
				next = pc + 8
			}
		case 0x16:
			if int64(rsv) <= 0 {
				branch, target = true, pc+4+immediate<<2
			} else {
				next = pc + 8
			}
		case 0x17:
			if int64(rsv) > 0 {
				branch, target = true, pc+4+immediate<<2
			} else {
				next = pc + 8
			}
		case 0x08, 0x09:
			regs[rt] = uint64(int32(uint32(rsv) + immediate))
		case 0x0A:
			regs[rt] = 0
			if int32(rsv) < int32(immediate) {
				regs[rt] = 1
			}
		case 0x0B:
			regs[rt] = 0
			if uint32(rsv) < immediate {
				regs[rt] = 1
			}
		case 0x0C:
			regs[rt] = rsv & uint64(inst&0xFFFF)
		case 0x0D:
			regs[rt] = uint64(int32(uint32(rsv) | inst&0xFFFF))
		case 0x0E:
			regs[rt] = uint64(int32(uint32(rsv) ^ inst&0xFFFF))
		case 0x0F:
			regs[rt] = uint64(int32(inst << 16))
		case 0x10:
			if rs != 0 || rd == Count || rd == Random {
				break run
			}
			regs[rt] = uint64(int32(c.COP0[rd]))
		case 0x11:
			if c.COP0[Status]&statusCU1 == 0 {
				break run
			}
			switch rs {
			case 0x00:
				regs[rt] = uint64(int32(c.FPR[rd]))
			case 0x04:
				c.FPR[rd] = uint32(rtv)
			case 0x08:
				if rt > 3 {
					break run
				}
				if branch = c.FCR31&floatCondition != 0 == (rt&1 != 0); branch {
					target = pc + 4 + immediate<<2
				} else if rt&2 != 0 {
					next = pc + 8
				}
			default:
				if !c.floatOperate(inst) {
					break run
				}
			}
		case 0x18, 0x19:
			regs[rt] = rsv + uint64(int32(immediate))
		case 0x1C:
			switch inst & 0x3F {
			case 0x00, 0x01:
				c.multiplyAdd(rsv, rtv, inst&1 != 0)
				regs[rd] = c.LO
			case 0x02:
				regs[rd] = uint64(int32(uint32(rsv) * uint32(rtv)))
			default:
				break run
			}
		case 0x20:
			p, ok := c.Bus.directLoad(uint32(rsv)+immediate, 1)
			if !ok {
				break run
			}
			regs[rt] = uint64(int8(p[0]))
		case 0x21:
			p, ok := c.Bus.directLoad(uint32(rsv)+immediate, 2)
			if !ok {
				break run
			}
			regs[rt] = uint64(int16(binary.BigEndian.Uint16(p)))
		case 0x22:
			addr := uint32(rsv) + immediate
			p, ok := directAddress(addr&^3, 4)
			if !ok {
				break run
			}
			shift := addr & 3 * 8
			regs[rt] = uint64(int32(uint32(rtv)&(1<<shift-1) | binary.BigEndian.Uint32(ram[p:p+4])<<shift))
		case 0x23:
			addr := uint32(rsv) + immediate
			p, ok := c.Bus.directLoad(addr, 4)
			if !ok || addr&3 != 0 {
				break run
			}
			regs[rt] = uint64(int32(binary.BigEndian.Uint32(p)))
		case 0x24:
			p, ok := c.Bus.directLoad(uint32(rsv)+immediate, 1)
			if !ok {
				break run
			}
			regs[rt] = uint64(p[0])
		case 0x25:
			p, ok := c.Bus.directLoad(uint32(rsv)+immediate, 2)
			if !ok {
				break run
			}
			regs[rt] = uint64(binary.BigEndian.Uint16(p))
		case 0x26:
			addr := uint32(rsv) + immediate
			p, ok := directAddress(addr&^3, 4)
			if !ok {
				break run
			}
			shift := (3 - addr&3) * 8
			regs[rt] = uint64(int32(uint32(rtv)&^(0xFFFFFFFF>>shift) | binary.BigEndian.Uint32(ram[p:p+4])>>shift))
		case 0x28:
			p, ok := directAddress(uint32(rsv)+immediate, 1)
			if !ok {
				break run
			}
			ram[p] = byte(rtv)
		case 0x29:
			p, ok := directAddress(uint32(rsv)+immediate, 2)
			if !ok {
				break run
			}
			binary.BigEndian.PutUint16(ram[p:p+2], uint16(rtv))
		case 0x2B:
			addr := uint32(rsv) + immediate
			p, ok := directAddress(addr, 4)
			if !ok || addr&3 != 0 {
				break run
			}
			binary.BigEndian.PutUint32(ram[p:p+4], uint32(rtv))
		case 0x2F:
		case 0x31, 0x39:
			addr := uint32(rsv) + immediate
			p, ok := directAddress(addr, 4)
			if !ok || addr&3 != 0 || c.COP0[Status]&statusCU1 == 0 {
				break run
			}
			if inst>>26 == 0x31 {
				c.FPR[rt] = binary.BigEndian.Uint32(ram[p : p+4])
			} else {
				binary.BigEndian.PutUint32(ram[p:p+4], c.FPR[rt])
			}
		case 0x37:
			p, ok := directAddress(uint32(rsv)+immediate, 8)
			if !ok {
				break run
			}
			regs[rt] = binary.BigEndian.Uint64(ram[p : p+8])
		case 0x3F:
			p, ok := directAddress(uint32(rsv)+immediate, 8)
			if !ok {
				break run
			}
			binary.BigEndian.PutUint64(ram[p:p+8], rtv)
		default:
			break run
		}
		regs[0] = 0
		if branch {
			branchPC = pc
		}
		pc, delay = next, branch
		done++
	}
	if done != 0 {
		c.PC, c.DelaySlot, c.DelayPC, c.DelayBranchPC = pc, delay, target, branchPC
	}
	return done
}
