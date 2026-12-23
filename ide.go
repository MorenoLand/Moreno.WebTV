package main

import (
	"encoding/binary"
	"fmt"
	"os"
)

const (
	ATA_STAT_BSY  = 0x80
	ATA_STAT_DRDY = 0x40
	ATA_STAT_DRQ  = 0x08
	ATA_STAT_ERR  = 0x01

	ATA_CMD_IDENTIFY         = 0xEC
	ATA_CMD_READ             = 0x20
	ATA_CMD_READ_DMA         = 0xC8
	ATA_CMD_WRITE            = 0x30
	ATA_CMD_READ_MULTIPLE    = 0xC4
	ATA_CMD_WRITE_MULTIPLE   = 0xC5
	ATA_CMD_SET_MULTIPLE     = 0xC6
	ATA_CMD_IDLE_IMMEDIATE   = 0xE1
	ATA_CMD_READ_SECTORS_EXT = 0x24
	ATA_CMD_SET_FEATURES     = 0xEF
	ATA_CMD_READ_NATIVE_MAX  = 0xF8
	ATA_CMD_IDLE_NEW         = 0xE3
	ATA_CMD_CHECK_POWER      = 0xE5
	ATA_CMD_IDLE             = 0x97
	ATA_CMD_STANDBY          = 0x96
	ATA_CMD_INIT_DEV_PARAMS  = 0x91

	BUS_INT_RIO_DEVICE1 = 1 << 3
)

const ideMaxMultiple = 16

type IDEController struct {
	File      *os.File
	FileSize  int64
	Asic      *SoloASIC
	ReadCount int64

	Status      uint8
	Error       uint8
	SectorCount uint8
	LBA         uint32
	DevHead     uint8
	Features    uint8

	DataBuf  []byte
	DataPos  int
	Writing  bool
	Block    int
	Multiple int
	Modified map[int64][]byte

	IdentifyData [512]byte
}

func NewIDEController(asic *SoloASIC) *IDEController {
	return &IDEController{
		Status:   ATA_STAT_DRDY,
		Asic:     asic,
		Modified: map[int64][]byte{},
	}
}

func (ide *IDEController) Open(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	ide.File = f
	ide.FileSize = fi.Size()
	ide.buildIdentify()
	fmt.Printf("IDE: disk %d sectors (%d MB)\n", fi.Size()/512, fi.Size()/(1024*1024))
	return nil
}

func (ide *IDEController) buildIdentify() {
	id := ide.IdentifyData[:]
	binary.LittleEndian.PutUint16(id[0:], 0x0040)
	binary.LittleEndian.PutUint16(id[2:], 16383)
	binary.LittleEndian.PutUint16(id[6:], 16)
	binary.LittleEndian.PutUint16(id[12:], 63)
	copy(id[20:40], "WTVDISK001          ")
	copy(id[46:54], "1.0     ")
	copy(id[54:94], "WebTV HDD                               ")
	swap16(id[20:40])
	swap16(id[46:94])
	binary.LittleEndian.PutUint16(id[94:], 0x8000|ideMaxMultiple)
	binary.LittleEndian.PutUint16(id[98:], 0x0F00)
	total := uint32(ide.FileSize / 512)
	binary.LittleEndian.PutUint16(id[120:], uint16(total))
	binary.LittleEndian.PutUint16(id[122:], uint16(total>>16))
	binary.LittleEndian.PutUint16(id[166:], 0x0400)
	binary.LittleEndian.PutUint16(id[172:], 0x0400)
	binary.LittleEndian.PutUint16(id[200:], uint16(total))
	binary.LittleEndian.PutUint16(id[202:], uint16(total>>16))
	binary.LittleEndian.PutUint16(id[204:], 0)
	binary.LittleEndian.PutUint16(id[206:], 0)
}

func (ide *IDEController) irq() {
	if ide.Asic != nil {
		ide.Asic.RIOIntStat |= BUS_INT_RIO_DEVICE1
		ide.Asic.assertBusIRQ()
	}
}

func (ide *IDEController) Read32(off uint32) uint32 {
	switch off {
	case 0x00:
		return ide.readData()
	case 0x04:
		return uint32(ide.Error)
	case 0x08:
		return uint32(ide.SectorCount)
	case 0x0C:
		return uint32(ide.LBA & 0xFF)
	case 0x10:
		return uint32((ide.LBA >> 8) & 0xFF)
	case 0x14:
		return uint32((ide.LBA >> 16) & 0xFF)
	case 0x18:
		return uint32(ide.DevHead)
	case 0x1C:
		return uint32(ide.Status)
	case 0x400018:
		return uint32(ide.Status)
	default:
		return 0
	}
}

func (ide *IDEController) Write32(off, val uint32) {
	switch off {
	case 0x00:
		ide.writeData(uint16(val))
	case 0x04:
		ide.Features = uint8(val)
	case 0x08:
		ide.SectorCount = uint8(val)
	case 0x0C:
		ide.LBA = (ide.LBA &^ 0xFF) | (val & 0xFF)
	case 0x10:
		ide.LBA = (ide.LBA &^ 0xFF00) | ((val & 0xFF) << 8)
	case 0x14:
		ide.LBA = (ide.LBA &^ 0xFF0000) | ((val & 0xFF) << 16)
	case 0x18:
		ide.DevHead = uint8(val)
		ide.LBA = (ide.LBA & 0xFFFFFF) | ((val & 0x0F) << 24)
	case 0x1C:
		ide.execCommand(uint8(val))
	case 0x400018:
		if val&0x04 != 0 {
			ide.Status = ATA_STAT_DRDY
			ide.Error = 0
		}
	}
}

func (ide *IDEController) readData() uint32 {
	if ide.Writing || ide.DataPos+2 > len(ide.DataBuf) {
		return 0xFFFF
	}
	value := binary.LittleEndian.Uint16(ide.DataBuf[ide.DataPos:])
	ide.DataPos += 2
	if ide.DataPos >= len(ide.DataBuf) {
		ide.DataBuf = nil
		ide.Status = ATA_STAT_DRDY
	} else if ide.DataPos%ide.Block == 0 {
		ide.irq()
	}
	return uint32(value)
}

func (ide *IDEController) writeData(value uint16) {
	if !ide.Writing || ide.DataPos+2 > len(ide.DataBuf) {
		return
	}
	binary.LittleEndian.PutUint16(ide.DataBuf[ide.DataPos:], value)
	ide.DataPos += 2
	if ide.DataPos < len(ide.DataBuf) {
		if ide.DataPos%ide.Block == 0 {
			ide.irq()
		}
		return
	}
	for i := 0; i < len(ide.DataBuf); i += 512 {
		ide.Modified[int64(ide.LBA&0x0FFFFFFF)+int64(i/512)] = ide.DataBuf[i : i+512]
	}
	ide.DataBuf, ide.Writing = nil, false
	ide.Status = ATA_STAT_DRDY
	ide.irq()
}

func (ide *IDEController) sectorCount() int64 {
	if ide.SectorCount == 0 {
		return 256
	}
	return int64(ide.SectorCount)
}

func (ide *IDEController) addressInRange() bool {
	if (int64(ide.LBA&0x0FFFFFFF)+ide.sectorCount())*512 <= ide.FileSize {
		return true
	}
	ide.Error = 0x10
	ide.Status = ATA_STAT_DRDY | ATA_STAT_ERR
	ide.irq()
	return false
}

func (ide *IDEController) execCommand(cmd uint8) {
	ide.Writing, ide.Block = false, 512
	switch cmd {
	case ATA_CMD_IDENTIFY:
		ide.DataBuf = ide.IdentifyData[:]
		ide.DataPos = 0
		ide.Status = ATA_STAT_DRDY | ATA_STAT_DRQ
		ide.irq()

	case ATA_CMD_READ, ATA_CMD_READ_DMA:
		ide.doReadSectors()

	case ATA_CMD_READ_MULTIPLE:
		if ide.multipleReady() {
			ide.doReadSectors()
		}

	case ATA_CMD_SET_MULTIPLE:
		if ide.SectorCount > ideMaxMultiple || ide.SectorCount&(ide.SectorCount-1) != 0 {
			ide.abort()
			return
		}
		ide.Multiple = int(ide.SectorCount)
		binary.LittleEndian.PutUint16(ide.IdentifyData[118:], 0x0100|uint16(ide.Multiple))
		ide.Status = ATA_STAT_DRDY
		ide.irq()

	case ATA_CMD_WRITE, ATA_CMD_WRITE_MULTIPLE:
		if cmd == ATA_CMD_WRITE_MULTIPLE && !ide.multipleReady() {
			return
		}
		if ide.addressInRange() {
			ide.DataBuf, ide.DataPos, ide.Writing = make([]byte, ide.sectorCount()*512), 0, true
			ide.Status = ATA_STAT_DRDY | ATA_STAT_DRQ
		}

	case ATA_CMD_SET_FEATURES:
		ide.Status = ATA_STAT_DRDY
		ide.irq()

	case ATA_CMD_READ_NATIVE_MAX:
		ide.Status = ATA_STAT_DRDY
		maxLBA := uint32(ide.FileSize/512 - 1)
		ide.LBA = maxLBA & 0x0FFFFFFF
		ide.DevHead = uint8((maxLBA>>24)&0x0F) | 0xE0
		ide.irq()

	case ATA_CMD_IDLE_IMMEDIATE, ATA_CMD_IDLE, ATA_CMD_IDLE_NEW, ATA_CMD_STANDBY:
		ide.Status = ATA_STAT_DRDY
		ide.irq()

	case ATA_CMD_CHECK_POWER:
		ide.SectorCount = 0xFF
		ide.Status = ATA_STAT_DRDY
		ide.irq()

	case ATA_CMD_INIT_DEV_PARAMS:
		ide.Status = ATA_STAT_DRDY
		ide.irq()

	default:
		fmt.Printf("IDE: unhandled cmd 0x%02X\n", cmd)
		ide.abort()
	}
}

func (ide *IDEController) abort() {
	ide.Error = 0x04
	ide.Status = ATA_STAT_DRDY | ATA_STAT_ERR
	ide.irq()
}

func (ide *IDEController) multipleReady() bool {
	if ide.Multiple == 0 {
		ide.abort()
		return false
	}
	ide.Block = ide.Multiple * 512
	return true
}

func (ide *IDEController) doReadSectors() {
	if !ide.addressInRange() {
		return
	}
	ide.ReadCount++
	lba, buf := int64(ide.LBA&0x0FFFFFFF), make([]byte, ide.sectorCount()*512)
	if ide.File != nil {
		if _, err := ide.File.ReadAt(buf, lba*512); err != nil {
			ide.Error = 0x40
			ide.Status = ATA_STAT_DRDY | ATA_STAT_ERR
			ide.irq()
			return
		}
	}
	for i := int64(0); i < ide.sectorCount(); i++ {
		if data, ok := ide.Modified[lba+i]; ok {
			copy(buf[i*512:], data)
		}
	}
	ide.DataBuf = buf
	ide.DataPos = 0
	ide.Status = ATA_STAT_DRDY | ATA_STAT_DRQ
	ide.irq()
}
