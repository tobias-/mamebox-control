package firmware

import (
	"os"
	"testing"
)

type sparseSD struct {
	blocks map[uint32]sector
	writes int
}

func (s *sparseSD) read(lba uint32, p *sector) bool {
	*p = s.blocks[lba]
	return lba < dataStart+dataCount
}

func (s *sparseSD) write(lba uint32, p *sector) bool {
	s.writes++
	if lba != 0 && (lba < dataStart || lba >= dataStart+dataCount) {
		panic("out-of-partition write")
	}
	s.blocks[lba] = *p
	return true
}

func flashFixture() *sparseSD {
	var m, b sector
	copy(m[:], cardTag)
	m[32], m[450] = 1, 0x0c
	le.PutUint32(m[454:], bootStart)
	le.PutUint32(m[458:], bootCount)
	le.PutUint16(m[510:], 0xaa55)
	le.PutUint16(b[510:], 0xaa55)
	le.PutUint16(b[11:], pageBytes)
	le.PutUint32(b[32:], bootCount)
	copy(b[82:], "FAT32   ")
	return &sparseSD{blocks: map[uint32]sector{0: m, bootStart: b}}
}

func TestLittleFSReboot(t *testing.T) {
	s := flashFixture()
	card, reason := prepareCard(s)
	if reason != "" {
		t.Fatal(reason)
	}
	if reason = saveMap(card, testMap); reason != "" {
		t.Fatal(reason)
	}
	s.writes = 0
	card, reason = prepareCard(s)
	if reason != "" {
		t.Fatal(reason)
	}
	var f mapFile
	if reason = f.load(card); reason != "" || f.pins != testMap || s.writes != 0 {
		t.Fatalf("reboot: %q, pins %v, writes %d", reason, f.pins, s.writes)
	}
	for i := range uint32(2 * eraseSize / pageBytes) {
		delete(s.blocks, dataStart+i)
	}
	if _, reason = prepareCard(s); reason == "" || s.writes != 0 {
		t.Fatal("damaged volume must be preserved")
	}
}

func TestProvisionGuards(t *testing.T) {
	legacy := newCard()
	if card, reason := prepareCard(legacy); reason != "" || card != legacy || len(legacy.writes) != 0 {
		t.Fatal("changed legacy card")
	}
	for _, offset := range []int{32, 450, 454, 458, 466, 482, 498, 510} {
		s := flashFixture()
		m := s.blocks[0]
		m[offset] ^= 1
		s.blocks[0] = m
		if _, reason := prepareCard(s); reason == "" || s.writes != 0 {
			t.Fatalf("unsafe layout accepted at byte %d", offset)
		}
	}
	s := flashFixture()
	v := volume{card: s}
	if _, err := v.WriteBlocks(make([]byte, 1024), dataCount-1); err == nil || s.writes != 0 {
		t.Fatal("partial write across partition boundary")
	}
}

func TestBootImage(t *testing.T) {
	f, err := os.Open("../../build/mamebox.img")
	if os.IsNotExist(err) {
		t.Skip("run make sd-image to test the packaged boot image")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	s := &sparseSD{blocks: make(map[uint32]sector)}
	for _, lba := range []uint32{0, bootStart} {
		var b sector
		if _, err := f.ReadAt(b[:], int64(lba)*pageBytes); err != nil {
			t.Fatal(err)
		}
		s.blocks[lba] = b
	}
	card, reason := prepareCard(s)
	if _, ok := card.(*volume); !ok || reason != "" {
		t.Fatalf("image not provisioned: %q", reason)
	}
}
