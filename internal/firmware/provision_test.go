package firmware

import (
	"bytes"
	"os"
	"testing"
)

const (
	dataStart = part + bootCount
	endSector = dataStart + dataCount
)

// The boot volume uses the existing fragmented FAT fixture. Model the
// unallocated region sparsely so tests don't need a 321 MiB allocation.
type sparseCard struct {
	*testCard
	image     []byte
	size      uint32
	failAfter int
	allowBoot bool
}

func newSD() *sparseCard {
	c := &sparseCard{testCard: newCard(), size: endSector, failAfter: -1}
	le.PutUint32(c.sectors[0][458:], bootCount)
	le.PutUint32(c.sectors[part][32:], bootCount)
	return c
}

func (c *sparseCard) read(lba uint32, p *sector) bool {
	if lba >= c.size {
		return false
	}
	if c.image != nil && lba < dataStart && c.sectors[lba] == nil {
		*p = sector(c.image[lba*pageBytes:])
		return true
	}
	if lba >= dataStart && c.sectors[lba] == nil {
		*p = sector{}
		return true
	}
	return c.testCard.read(lba, p)
}

func (c *sparseCard) write(lba uint32, p *sector) bool {
	if lba >= c.size || lba >= endSector || (lba != 0 && lba < dataStart && (!c.allowBoot || lba <= rootSector)) {
		panic("write outside allowed card regions")
	}
	if c.failAfter == len(c.writes) {
		return false
	}
	c.writes = append(c.writes, lba)
	b := *p
	c.sectors[lba] = &b
	return true
}

func TestLittleFSFirstBoot(t *testing.T) {
	c := newSD()
	c.sectors[rootSector][0] = 0 // No legacy settings.
	c.sectors[0][440] = 0x86
	want := *c.sectors[0]
	want[466] = 0xda
	le.PutUint32(want[470:], 133120)
	le.PutUint32(want[474:], 524288)

	p := bootPanel("mamebox=probe", c)
	if p.storageError != "" || !p.w.probe {
		t.Fatalf("boot: %q", p.storageError)
	}
	if *c.sectors[0] != want || c.writes[len(c.writes)-1] != 0 {
		t.Fatal("MBR must be committed last with only the second entry changed")
	}
	c.writes = nil
	if reason := saveMap(p.settings, testMap); reason != "" {
		t.Fatal(reason)
	}
	for _, lba := range c.writes {
		if lba == 0 {
			t.Fatal("save rewrote MBR")
		}
	}
	c.writes = nil
	p = bootPanel("mamebox=probe", c)
	if p.storageError != "" || p.w.pins != testMap || len(c.writes) != 0 {
		t.Fatalf("reboot: %q, pins %v, writes %v", p.storageError, p.w.pins, c.writes)
	}

	// A damaged existing filesystem must never trigger formatting.
	for i := range uint32(2 * eraseSize / pageBytes) {
		delete(c.sectors, dataStart+i)
	}
	p = bootPanel("mamebox=probe", c)
	if p.storageError == "" || !p.w.probe || len(c.writes) != 0 {
		t.Fatal("damaged LittleFS was not preserved")
	}
}

func TestLittleFSMigration(t *testing.T) {
	c := newSD()
	if reason := saveMap(fatMap{c.testCard, [2]uint32{firstSlot, nextSlot}}, testMap); reason != "" {
		t.Fatal(reason)
	}
	future := addFutureSetting(c.sectors[nextSlot])
	c.sectors[firstSlot][0] = 0 // The newest generation is still intact.
	c.writes = nil
	p := bootPanel("mamebox=probe", c)
	if p.storageError != "" || p.w.pins != testMap {
		t.Fatalf("import: %q, pins %v", p.storageError, p.w.pins)
	}
	second := testMap
	second[0], second[1] = second[1], second[0]
	if reason := saveMap(p.settings, second); reason != "" {
		t.Fatal(reason)
	}
	p = bootPanel("mamebox=probe", c)
	var f mapFile
	if p.storageError != "" || f.load(p.settings) != "" || f.version != 2 || f.pins != second {
		t.Fatalf("reboot used stale FAT settings: %q, %+v", p.storageError, f)
	}
	if !bytes.Equal(f.config.ProtoReflect().GetUnknown(), future) {
		t.Fatal("lost unknown field during FAT import or LittleFS save")
	}
}

func TestKeepLegacyCard(t *testing.T) {
	c := newSD()
	// A full-card FAT32 installation must not be shrunk to make space.
	le.PutUint32(c.sectors[0][458:], c.size-part)
	p := bootPanel("mamebox=probe", c)
	if _, ok := p.settings.(fatMap); !ok || p.storageError != "" || len(c.writes) != 0 {
		t.Fatalf("legacy FAT boot: %q, writes %v", p.storageError, c.writes)
	}
}

func TestInterruptedProvision(t *testing.T) {
	c := newSD()
	if _, reason := prepareCard(c); reason != "" {
		t.Fatal(reason)
	}
	for fail := range len(c.writes) {
		s := newSD()
		m := *s.sectors[0]
		s.failAfter = fail
		if _, reason := prepareCard(s); reason == "" || *s.sectors[0] != m {
			t.Fatalf("published incomplete partition at write %d", fail)
		}
		s.failAfter = -1
		if _, reason := prepareCard(s); reason != "" {
			t.Fatalf("retry after write %d: %s", fail, reason)
		}
	}
}

func TestProvisionGuards(t *testing.T) {
	for name, damage := range map[string]func(*sparseCard){
		"short card":      func(c *sparseCard) { c.size-- },
		"invalid MBR":     func(c *sparseCard) { c.sectors[0][510] = 0 },
		"GPT":             func(c *sparseCard) { c.sectors[0][450] = 0xee },
		"boot flag":       func(c *sparseCard) { c.sectors[0][446] = 1 },
		"wrapped LBA":     func(c *sparseCard) { le.PutUint32(c.sectors[0][454:], ^uint32(0)-bootCount) },
		"overlapping MBR": func(c *sparseCard) { le.PutUint32(c.sectors[0][454:], 0) },
		"foreign second":  func(c *sparseCard) { c.sectors[0][466] = 0x83 },
		"partial entry":   func(c *sparseCard) { c.sectors[0][470] = 1 },
		"wrong geometry":  func(c *sparseCard) { c.sectors[0][466] = lfsType },
		"third":           func(c *sparseCard) { c.sectors[0][482] = 0x05 },
		"fourth":          func(c *sparseCard) { c.sectors[0][498] = 0x0f },
		"bad FAT":         func(c *sparseCard) { c.sectors[part][13] = 0 },
		"short FAT":       func(c *sparseCard) { le.PutUint32(c.sectors[part][32:], 120000) },
		"unreadable root": func(c *sparseCard) { delete(c.sectors, rootSector) },
		"invalid settings": func(c *sparseCard) {
			c.sectors[firstSlot][0], c.sectors[nextSlot][0] = 0, 0
		},
		"missing sector": func(c *sparseCard) { delete(c.sectors, nextSlot) },
	} {
		t.Run(name, func(t *testing.T) {
			c := newSD()
			damage(c)
			prepareCard(c)
			if len(c.writes) != 0 {
				t.Fatalf("unexpected writes: %v", c.writes)
			}
		})
	}
}

func TestLittleFSBounds(t *testing.T) {
	c := newSD()
	v := volume{card: c, start: dataStart}
	for _, offset := range []int64{-1, dataCount - 1, dataCount, 1 << 62} {
		var pair [2 * pageBytes]byte
		if _, err := v.WriteBlocks(pair[:], offset); err == nil {
			t.Fatal("out-of-range write")
		}
		if _, err := v.ReadBlocks(pair[:], offset); err == nil || v.EraseBlocks(offset, 2) == nil {
			t.Fatal("out-of-range read or erase")
		}
	}
	if _, err := v.WriteBlocks([]byte{1}, 0); err == nil || v.EraseBlocks(0, -1) == nil || len(c.writes) != 0 {
		t.Fatal("invalid block operation")
	}
}

// Exercise the exact FAT and MBR emitted by the release script on a
// simulated larger card. Only the sparse overlay receives writes.
func TestReleaseCard(t *testing.T) {
	path := os.Getenv("MAMEBOX_TEST_IMAGE")
	if path == "" {
		t.Skip("run make release to test the packaged SD image")
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(image) != 65<<20 || le.Uint32(image[454:]) != part || le.Uint32(image[458:]) != bootCount ||
		[48]byte(image[462:]) != [48]byte{} {
		t.Fatal("expected 1 MiB gap and one 64 MiB boot partition")
	}
	c := newSD()
	c.sectors = make(map[uint32]*sector)
	c.image = image
	p, initial := bootTest(t, c)
	if p.storageError != "" || c.sectors[0] == nil || c.sectors[0][466] != lfsType {
		t.Fatalf("image not provisioned: %q", p.storageError)
	}
	if reason := saveMap(p.settings, testMap); reason != "" {
		t.Fatal(reason)
	}
	c.writes = nil
	if p, _ = bootTest(t, c); p.w.pins != testMap || len(c.writes) != 0 {
		t.Fatalf("reboot: %q, pins %v, writes %v", p.storageError, p.w.pins, c.writes)
	}

	// Exercise all three FAT reservations in the actual release layout.
	// Only the sparse overlay changes. The packaged A stays intact and B and C stay blank.
	kernel, err := os.ReadFile(os.Getenv("MAMEBOX_TEST_KERNEL"))
	if err != nil {
		t.Fatal(err)
	}
	c.allowBoot = true
	if !bytes.Equal(initial, kernel) || p.boot.active != slotA || p.boot.previous != noSlot {
		t.Fatal("invalid initial firmware")
	}
	for _, id := range []slot{slotB, slotC, slotA} {
		if msg := stage(t, &p.boot, kernel); p.boot.next != id {
			t.Fatalf("install %s: %s", id.name(), msg)
		}
		var got []byte
		p, got = bootTest(t, c)
		if !bytes.Equal(kernel, got) || !p.boot.trial || p.boot.running != id || p.w.pins != testMap {
			t.Fatalf("trial %s failed", id.name())
		}
		confirmTest(t, &p)
	}
}
