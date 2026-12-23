package main

import "math"

const (
	statusCU1          = 1 << 29
	floatCondition     = 1 << 23
	floatFlush         = 1 << 24
	floatUnimplemented = 1 << 17
	floatNaN           = 0x7FBFFFFF
	floatRevision      = 0x2200
)

func (c *CPU) multiplyAdd(rsv, rtv uint64, unsigned bool) {
	sum, product := c.HI<<32|c.LO&0xFFFFFFFF, uint64(int64(int32(rsv))*int64(int32(rtv)))
	if unsigned {
		product = uint64(uint32(rsv)) * uint64(uint32(rtv))
	}
	sum += product
	c.LO, c.HI = uint64(int32(sum)), uint64(int64(sum)>>32)
}

func (c *CPU) floatUsable(pc uint32) bool {
	if c.COP0[Status]&statusCU1 != 0 {
		return true
	}
	c.COP0[Cause] = c.COP0[Cause]&^0x30000000 | 0x10000000
	c.exception(pc, 0x0B)
	return false
}

func (c *CPU) floatUnimplemented(pc uint32) {
	if c.floatUsable(pc) {
		c.FCR31 |= floatUnimplemented
		c.exception(pc, 0x0F)
	}
}

func (c *CPU) execFloatTransfer(pc, addr, rt uint32, store bool) {
	if !c.floatUsable(pc) {
		return
	}
	if addr&3 != 0 {
		c.COP0[BadVAddr] = addr
		if store {
			c.exception(pc, 0x05)
		} else {
			c.exception(pc, 0x04)
		}
		return
	}
	if store {
		c.Bus.Write32(addr, c.FPR[rt])
	} else if value := c.Bus.Read32(addr); !c.tlbMiss {
		c.FPR[rt] = value
	}
}

func (c *CPU) execCOP1(pc, inst uint32) {
	if !c.floatUsable(pc) {
		return
	}
	rt, fs := inst>>16&31, inst>>11&31
	switch inst >> 21 & 31 {
	case 0x00:
		c.setReg32(rt, c.FPR[fs])
	case 0x02:
		value := uint32(0)
		if fs == 0 {
			value = floatRevision
		} else if fs == 31 {
			value = c.FCR31
		}
		c.setReg32(rt, value)
	case 0x04:
		c.FPR[fs] = uint32(c.Regs[rt])
	case 0x06:
		if fs == 31 {
			c.FCR31 = uint32(c.Regs[rt]) & 0x0183FFFF
		}
	case 0x08:
		if rt > 3 {
			c.floatUnimplemented(pc)
		} else if c.FCR31&floatCondition != 0 == (rt&1 != 0) {
			c.branch(pc, pc+4+uint32(int32(int16(inst)))<<2)
		} else if rt&2 != 0 {
			c.PC = pc + 8
		}
	default:
		if !c.floatOperate(inst) {
			c.floatUnimplemented(pc)
		}
	}
}

func (c *CPU) floatOperate(inst uint32) bool {
	fs, fd, function := c.FPR[inst>>11&31], inst>>6&31, inst&0x3F
	if format := inst >> 21 & 31; format == 0x14 && function == 0x20 {
		c.FPR[fd] = math.Float32bits(float32(int32(fs)))
		return true
	} else if format != 0x10 {
		return false
	}
	ft := c.FPR[inst>>16&31]
	a, b := math.Float32frombits(fs), math.Float32frombits(ft)
	result := float32(0)
	switch function {
	case 0x00:
		result = a + b
	case 0x01:
		result = a - b
	case 0x02:
		result = a * b
	case 0x03:
		result = a / b
	case 0x04:
		result = float32(math.Sqrt(float64(a)))
	case 0x05:
		c.FPR[fd] = fs &^ 0x80000000
		return true
	case 0x06:
		c.FPR[fd] = fs
		return true
	case 0x07:
		c.FPR[fd] = fs ^ 0x80000000
		return true
	case 0x0C, 0x0D, 0x0E, 0x0F:
		c.FPR[fd] = floatToWord(a, function&3)
		return true
	case 0x24:
		c.FPR[fd] = floatToWord(a, c.FCR31&3)
		return true
	default:
		if function < 0x30 {
			return false
		}
		if a < b && function&4 != 0 || a == b && function&2 != 0 || (a != a || b != b) && function&1 != 0 {
			c.FCR31 |= floatCondition
		} else {
			c.FCR31 &^= floatCondition
		}
		return true
	}
	value := math.Float32bits(result)
	if result != result {
		value = floatNaN
	} else if c.FCR31&floatFlush != 0 && value&0x7F800000 == 0 {
		value &= 0x80000000
	}
	c.FPR[fd] = value
	return true
}

func floatToWord(value float32, mode uint32) uint32 {
	wide := float64(value)
	switch mode {
	case 0:
		wide = math.RoundToEven(wide)
	case 1:
		wide = math.Trunc(wide)
	case 2:
		wide = math.Ceil(wide)
	case 3:
		wide = math.Floor(wide)
	}
	if !(wide >= math.MinInt32 && wide <= math.MaxInt32) {
		return math.MaxInt32
	}
	return uint32(int32(wide))
}
