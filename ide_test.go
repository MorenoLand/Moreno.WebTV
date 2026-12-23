package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestIDECheckPowerModeReportsActive(t *testing.T) {
	ide := NewIDEController(nil)

	ide.execCommand(ATA_CMD_CHECK_POWER)

	if ide.Status != ATA_STAT_DRDY {
		t.Fatalf("Check Power Mode status=0x%02X, want DRDY", ide.Status)
	}
	if ide.Error != 0 {
		t.Fatalf("Check Power Mode error=0x%02X, want 0", ide.Error)
	}
	if ide.SectorCount != 0xFF {
		t.Fatalf("Check Power Mode sector count=0x%02X, want 0xFF active/idle", ide.SectorCount)
	}
}

func TestIDENewIdleCommandCompletesReady(t *testing.T) {
	ide := NewIDEController(nil)

	ide.execCommand(ATA_CMD_IDLE_NEW)

	if ide.Status != ATA_STAT_DRDY {
		t.Fatalf("Idle status=0x%02X, want DRDY", ide.Status)
	}
	if ide.Error != 0 {
		t.Fatalf("Idle error=0x%02X, want 0", ide.Error)
	}
}

func testDisk(t *testing.T) (*IDEController, string, []byte) {
	t.Helper()
	data := make([]byte, 8*512)
	for i := range data {
		data[i] = byte(i*7 + i>>8)
	}
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ide := NewIDEController(nil)
	if err := ide.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ide.File.Close() })
	return ide, path, data
}

func readGuestSector(ide *IDEController) []byte {
	sector := make([]byte, 0, 512)
	for ide.Read32(0x1C)&ATA_STAT_DRQ != 0 {
		value := ide.Read32(0)
		sector = append(sector, byte(value>>8), byte(value))
	}
	return sector
}

func TestIDEDataPortTransfersSixteenBitWords(t *testing.T) {
	ide, _, data := testDisk(t)
	ide.Write32(0x1C, ATA_CMD_IDENTIFY)
	id := readGuestSector(ide)
	if len(id) != 512 || uint32(id[122])<<24|uint32(id[123])<<16|uint32(id[120])<<8|uint32(id[121]) != 8 || string(id[54:63]) != "WebTV HDD" {
		t.Fatalf("identify length %d capacity % X model %q", len(id), id[120:124], id[54:63])
	}
	ide.Write32(0x08, 1)
	ide.Write32(0x0C, 3)
	ide.Write32(0x1C, ATA_CMD_READ)
	want := append([]byte(nil), data[3*512:4*512]...)
	swap16(want)
	if !bytes.Equal(readGuestSector(ide), want) {
		t.Fatal("sector data or word order differs")
	}
}

func TestIDEWritesStayOutOfTheImage(t *testing.T) {
	ide, path, data := testDisk(t)
	ide.Write32(0x08, 1)
	ide.Write32(0x0C, 2)
	ide.Write32(0x1C, ATA_CMD_WRITE)
	for i := uint32(0); i < 256; i++ {
		if ide.Read32(0x1C)&ATA_STAT_DRQ == 0 {
			t.Fatalf("DRQ cleared after %d words", i)
		}
		ide.Write32(0, i)
	}
	ide.Write32(0x1C, ATA_CMD_READ)
	for i := uint32(0); i < 256; i++ {
		if got := ide.Read32(0); got != i {
			t.Fatalf("word %d read back as %d", i, got)
		}
	}
	if image, err := os.ReadFile(path); err != nil || !bytes.Equal(image, data) {
		t.Fatalf("image changed: %v", err)
	}
	ide.Write32(0x0C, 8)
	if ide.Write32(0x1C, ATA_CMD_READ); ide.Read32(0x1C)&ATA_STAT_ERR == 0 {
		t.Fatal("read past the end succeeded")
	}
}

func TestIDEMultipleTransfersInterruptPerBlock(t *testing.T) {
	ide, _, data := testDisk(t)
	ide.Asic = NewSoloASIC()
	ide.Write32(0x08, 8)
	ide.Write32(0x1C, ATA_CMD_READ_MULTIPLE)
	if ide.Read32(0x1C)&ATA_STAT_ERR == 0 {
		t.Fatal("read multiple ran before a block size was set")
	}
	ide.Write32(0x08, 4)
	ide.Write32(0x1C, ATA_CMD_SET_MULTIPLE)
	ide.Write32(0x08, 8)
	ide.Asic.RIOIntStat = 0
	ide.Write32(0x1C, ATA_CMD_READ_MULTIPLE)
	interrupts, got := 0, make([]byte, 0, len(data))
	for ide.Read32(0x1C)&ATA_STAT_DRQ != 0 {
		if ide.Asic.RIOIntStat&BUS_INT_RIO_DEVICE1 != 0 {
			interrupts++
			ide.Asic.RIOIntStat = 0
		}
		value := ide.Read32(0)
		got = append(got, byte(value), byte(value>>8))
	}
	if interrupts != 2 || !bytes.Equal(got, data) {
		t.Fatalf("interrupts=%d, data matches=%t", interrupts, bytes.Equal(got, data))
	}
}

func TestIDEAddressRegistersKeepAllBits(t *testing.T) {
	registers := []struct{ offset, value uint32 }{{0x0C, 0x39}, {0x10, 0x16}, {0x14, 0xF6}, {0x18, 0xE5}}
	for first := range registers {
		ide := NewIDEController(nil)
		for i := range registers {
			register := registers[(first+i)%len(registers)]
			ide.Write32(register.offset, register.value)
		}
		if ide.LBA != 0x05F61639 {
			t.Fatalf("address written from register %d became 0x%08X", first, ide.LBA)
		}
	}
}
