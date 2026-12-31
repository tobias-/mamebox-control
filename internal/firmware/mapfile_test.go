package firmware

import "testing"

var testMap = pinMap{14, 4, 15, 18, 17, 27, 0, 23, 22, 24, 25, 8, 13, 19, 0, 26}

type testCard struct {
	sectors            map[uint32]*sector
	writes             []uint32
	failWrite, corrupt bool
}

func (c *testCard) read(lba uint32, data *sector) bool {
	b := c.sectors[lba]
	if b == nil {
		return false
	}
	*data = *b
	return true
}
func (c *testCard) write(lba uint32, data *sector) bool {
	c.writes = append(c.writes, lba)
	if c.failWrite || c.sectors[lba] == nil {
		return false
	}
	*c.sectors[lba] = *data
	if c.corrupt {
		c.sectors[lba][24] ^= 1
	}
	return true
}

const (
	part       = 2048
	fat        = part + 32
	rootSector = fat + 2*1024
	firstSlot  = rootSector + 5
	nextSlot   = rootSector + 9
)

// Only populate the sectors used by the reader. Two FAT copies and a
// fragmented two-cluster file exercise noncontiguous storage.
func newCard() *testCard {
	c := &testCard{sectors: map[uint32]*sector{}}
	mbr := new(sector)
	mbr[450] = 0xc
	le.PutUint32(mbr[454:], part)
	le.PutUint32(mbr[458:], 120000)
	le.PutUint16(mbr[510:], 0xaa55)
	c.sectors[0] = mbr
	b := new(sector)
	b[0] = 0xeb
	le.PutUint16(b[11:], 512)
	b[13], b[16] = 1, 2
	le.PutUint16(b[14:], 32)
	le.PutUint32(b[32:], 120000)
	le.PutUint32(b[36:], 1024)
	le.PutUint32(b[44:], 2)
	le.PutUint16(b[510:], 0xaa55)
	c.sectors[part] = b
	for _, lba := range []uint32{fat, fat + 1024} {
		f := new(sector)
		le.PutUint32(f[2*4:], 0x0fffffff)
		le.PutUint32(f[7*4:], 11)
		le.PutUint32(f[11*4:], 0x0fffffff)
		c.sectors[lba] = f
	}
	dir := new(sector)
	copy(dir[:], "MAMEBOX CFG")
	dir[11] = 0x20
	le.PutUint16(dir[26:], 7)
	le.PutUint32(dir[28:], 1024)
	c.sectors[rootSector] = dir
	for _, lba := range []uint32{firstSlot, nextSlot} {
		c.sectors[lba] = new(sector)
		copy(c.sectors[lba][:], mapMagic)
	}
	return c
}

func TestMapGenerations(t *testing.T) {
	card := newCard()
	file, reason := prepareCard(card)
	if reason != "" {
		t.Fatal(reason)
	}
	var f mapFile
	if f.load(file) != "" || f.version != 0 {
		t.Fatal("blank map")
	}
	if reason := saveMap(file, testMap); reason != "" {
		t.Fatal(reason)
	}
	second := testMap
	second[0], second[1] = second[1], second[0]
	if reason := saveMap(file, second); reason != "" {
		t.Fatal(reason)
	}
	if f.load(file) != "" || f.pins != second || f.version != 2 {
		t.Fatal("did not select latest generation")
	}
	card.corrupt = true
	if saveMap(file, testMap) == "" {
		t.Fatal("accepted failed readback")
	}
	if f.load(file) != "" || f.pins != second || f.version != 2 {
		t.Fatal("no recovery from interrupted write")
	}
	if len(card.writes) != 3 || card.writes[0] != nextSlot || card.writes[1] != firstSlot || card.writes[2] != nextSlot {
		t.Fatalf("unexpected writes: %v", card.writes)
	}
}

func TestRefuseUnsafeWrites(t *testing.T) {
	for name, damage := range map[string]func(*testCard){
		"wrong partition size": func(c *testCard) { le.PutUint32(c.sectors[0][458:], 80) },
		"sector size":          func(c *testCard) { le.PutUint16(c.sectors[part][11:], 4096) },
		"missing":              func(c *testCard) { c.sectors[rootSector][0] = 0 },
		"directory":            func(c *testCard) { c.sectors[rootSector][11] = 0x10 },
		"read only":            func(c *testCard) { c.sectors[rootSector][11] = 1 },
		"size":                 func(c *testCard) { le.PutUint32(c.sectors[rootSector][28:], 512) },
		"mismatched FAT":       func(c *testCard) { le.PutUint32(c.sectors[fat][28:], 12) },
		"bad chain": func(c *testCard) {
			for _, lba := range []uint32{fat, fat + 1024} {
				le.PutUint32(c.sectors[lba][28:], 2)
			}
		},
		"unreadable":        func(c *testCard) { delete(c.sectors, nextSlot) },
		"unexpected target": func(c *testCard) { c.sectors[nextSlot][0] = 0 },
		"bad signatures":    func(c *testCard) { c.sectors[firstSlot][0] = 0; c.sectors[nextSlot][0] = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			card := newCard()
			damage(card)
			file, reason := prepareCard(card)
			if (reason == "" && saveMap(file, testMap) == "") || len(card.writes) != 0 {
				t.Fatal("unsafe write")
			}
		})
	}
	for _, bad := range []pinMap{{}, {14, 14}, {32}, {1}} {
		if saveMap(nil, bad) == "" {
			t.Fatal("invalid GPIO map")
		}
	}
}
