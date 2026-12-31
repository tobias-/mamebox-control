package firmware

import (
	"bytes"
	"hash/crc32"
	"testing"

	"github.com/soypat/lfs"
)

const slotCluster = 128

// Interleave all three files. A write that assumes contiguity will hit
// another image even when all files are exactly the same size.
func newUpdateCard() *sparseCard {
	c := newSD()
	c.allowBoot = true
	dir := c.sectors[rootSector]
	for id := slotA; id <= slotC; id++ {
		e := dir[int(id)*32:]
		copy(e, id.shortName())
		e[11] = 0x20
		head := slotCluster + uint32(id-slotA)
		le.PutUint16(e[26:], uint16(head))
		le.PutUint32(e[28:], slotBytes)
		for j := range uint32(slotBytes / pageBytes) {
			cluster := head + 3*j
			next := cluster + 3
			if j == slotBytes/pageBytes-1 {
				next = 0x0fffffff
				var marker sector
				copy(marker[:], id.shortName())
				c.sectors[rootSector+cluster-2] = &marker
			}
			for _, lba := range []uint32{fat + cluster/128, fat + 1024 + cluster/128} {
				if c.sectors[lba] == nil {
					c.sectors[lba] = new(sector)
				}
				le.PutUint32(c.sectors[lba][cluster%128*4:], next)
			}
		}
	}
	for off, img := 0, testImage(0); off < len(img); off += pageBytes {
		var b sector
		copy(b[:], img[off:])
		c.sectors[rootSector+slotCluster-2+3*uint32(off/pageBytes)] = &b
	}
	return c
}

type corruptSlotCard struct {
	*sparseCard
	bad uint32
}

func (c corruptSlotCard) write(lba uint32, data *sector) bool {
	if !c.sparseCard.write(lba, data) {
		return false
	}
	if lba == c.bad {
		c.sectors[lba][0] ^= 1
	}
	return true
}

func TestFATReadbackFailure(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	a, b := testImage(1), testImage(2)
	for _, img := range [][]byte{a, b} {
		stage(t, &p.boot, img)
		p, _ = bootTest(t, c)
		confirmTest(t, &p)
	}
	v := p.boot.vol
	target := v.kernelSectors(slotA, false)
	v.card = corruptSlotCard{c, target[12]}
	stage(t, &p.boot, testImage(3))
	p, got := bootTest(t, c)
	if !bytes.Equal(got, b) || p.boot.trial || p.boot.next != noSlot ||
		!bytes.Equal(p.boot.vol.readKernel(p.boot.previous), a) {
		t.Fatal("bad copy displaced a retained image")
	}
}

func TestLittleFSBootChoiceDoesNotSelectFAT(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	stage(t, &p.boot, testImage(1))
	var old [16]byte
	copy(old[:], "MBBOOT01")
	old[8], old[9], old[10] = byte(slotB), 0, 4
	le.PutUint32(old[12:], crc32.ChecksumIEEE(old[:12]))
	if !p.boot.vol.atomicWrite(bootTemp, bootName, old[:]) {
		t.Fatal("legacy selection")
	}
	p, got := bootTest(t, c)
	if !bytes.Equal(got, testImage(0)) || p.boot.active != slotA || p.boot.previous != noSlot || p.boot.vol == nil {
		t.Fatal("reused incompatible slot IDs")
	}
}

func TestFATGenerations(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	var previous []byte
	current := testImage(0)
	for n := byte(1); n <= 5; n++ {
		want := testImage(n)
		before := p.boot.selection
		spare := before.spare()
		c.writes = nil
		if msg := stage(t, &p.boot, want); p.boot.next != spare {
			t.Fatal(msg)
		}
		var info lfs.FileInfo
		if p.boot.vol.fs.Stat(spare.name(), &info) == nil || p.boot.vol.fs.Stat(uploadTemp, &info) == nil {
			t.Fatal("kernel left on LittleFS")
		}
		count := 0
		for _, lba := range c.writes {
			if lba >= dataStart {
				continue
			}
			count++
			if lba < rootSector+slotCluster-2 || (lba-rootSector-slotCluster+2)%3 != uint32(spare-slotA) {
				t.Fatalf("unexpected FAT write to %d", lba)
			}
		}
		if count != (len(want)+pageBytes-1)/pageBytes {
			t.Fatal("wrong number of kernel writes")
		}
		for id, img := range map[slot][]byte{before.active: current, before.previous: previous, spare: want} {
			if img != nil && !bytes.Equal(p.boot.vol.readKernel(id), img) {
				t.Fatalf("generation %d: changed %s", n, id.name())
			}
		}
		p, _ = bootTest(t, c)
		confirmTest(t, &p)
		previous, current = current, want
	}
}

func TestRejectUnsafeBootSlot(t *testing.T) {
	for name, damage := range map[string]func(*sparseCard){
		"missing":         func(c *sparseCard) { c.sectors[rootSector][64] = 0xe5 },
		"read only":       func(c *sparseCard) { c.sectors[rootSector][64+11] = 1 },
		"wrong size":      func(c *sparseCard) { c.sectors[rootSector][64+28] = 1 },
		"bad signature":   func(c *sparseCard) { c.sectors[rootSector+slotCluster-1+3*(slotBytes/pageBytes-1)][0] = 0 },
		"mirror mismatch": func(c *sparseCard) { c.sectors[fat+1025][4] ^= 1 },
		"loop": func(c *sparseCard) {
			for _, lba := range []uint32{fat + 1, fat + 1025} {
				le.PutUint32(c.sectors[lba][4:], slotCluster+1)
			}
		},
		"cross link": func(c *sparseCard) { le.PutUint16(c.sectors[rootSector][96+26:], slotCluster+4) },
		"cross link to selector": func(c *sparseCard) {
			e := c.sectors[rootSector][128:]
			copy(e, "LOADER  BIN")
			le.PutUint16(e[26:], slotCluster+7)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newUpdateCard()
			p, _ := bootTest(t, c)
			damage(c)
			c.writes = nil
			stage(t, &p.boot, testImage(7))
			if p.boot.next != noSlot {
				t.Fatal("bad boot slot selected")
			}
			for _, lba := range c.writes {
				if lba < dataStart {
					t.Fatalf("wrote FAT at %d", lba)
				}
			}
		})
	}
}
