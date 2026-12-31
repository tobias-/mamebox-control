package firmware

import (
	"bytes"
	"hash/crc32"
	"testing"

	"github.com/tobias-/mamebox-control/internal/configpb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func putSettings(s *sector, payload []byte) {
	le.PutUint16(s[16:], uint16(len(payload)))
	copy(s[18:508], payload)
	le.PutUint32(s[508:], crc32.ChecksumIEEE(s[:508]))
}

func addFutureSetting(s *sector) []byte {
	future := protowire.AppendTag(nil, 42, protowire.BytesType)
	future = protowire.AppendBytes(future, []byte("future setting"))
	payload := bytes.Clone(s[18 : 18+int(le.Uint16(s[16:]))])
	putSettings(s, append(payload, future...))
	return future
}

func TestSavePreservesFutureSettings(t *testing.T) {
	card := newCard()
	file, reason := prepareCard(card)
	if reason != "" {
		t.Fatal(reason)
	}
	if reason := saveMap(file, testMap); reason != "" {
		t.Fatal(reason)
	}
	future := addFutureSetting(card.sectors[nextSlot])

	changed := testMap
	changed[0], changed[1] = changed[1], changed[0]
	if reason := saveMap(file, changed); reason != "" {
		t.Fatal(reason)
	}
	var f mapFile
	if reason := f.load(file); reason != "" || f.version != 2 || f.pins != changed {
		t.Fatalf("reload after save failed: %s", reason)
	}
	if !bytes.Equal(f.config.ProtoReflect().GetUnknown(), future) {
		t.Fatal("lost unknown field on save")
	}
}

func TestBadSettingsUsePreviousGeneration(t *testing.T) {
	card := newCard()
	file, reason := prepareCard(card)
	if reason != "" {
		t.Fatal(reason)
	}
	for i := 0; i < 2; i++ {
		if reason := saveMap(file, testMap); reason != "" {
			t.Fatal(reason)
		}
	}
	for _, payload := range [][]byte{nil, {0xff}, {10, 1, 4}, make([]byte, settingsCapacity+1)} {
		putSettings(card.sectors[firstSlot], payload)
		var f mapFile
		if reason := f.load(file); reason != "" || f.version != 1 || f.pins != testMap {
			t.Fatalf("failed to recover after invalid payload of length %d: %s", len(payload), reason)
		}
	}
}

func namedSettings() *configpb.Settings {
	return &configpb.Settings{
		Player_1: &configpb.PlayerControls{Up: 14, Down: 4, Left: 15, Right: 18, Button_1: 17, Button_2: 27, Start: 23},
		Player_2: &configpb.PlayerControls{Up: 22, Down: 24, Left: 25, Right: 8, Button_1: 13, Button_2: 19, Start: 26},
	}
}

func settingsRecord(t *testing.T, c *configpb.Settings, generation uint64) sector {
	t.Helper()
	payload, err := proto.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var s sector
	copy(s[:], mapMagic)
	le.PutUint64(s[8:], generation)
	putSettings(&s, payload)
	return s
}

func TestNamedControls(t *testing.T) {
	for _, three := range []bool{false, true} {
		c, want := namedSettings(), testMap
		if three {
			c.Player_1.Button_3, c.Player_2.Button_3 = 2, 3
			want[6], want[14] = 2, 3
		}
		s := settingsRecord(t, c, 1)
		if f, ok := decodeSlot(&s); !ok || f.pins != want {
			t.Fatalf("named control order: %v", f.pins)
		}
		card := newCard()
		file, reason := prepareCard(card)
		if reason != "" {
			t.Fatal(reason)
		}
		if reason := saveMap(file, want); reason != "" {
			t.Fatal(reason)
		}
		c.Pins = want[:]
		c.ControlsGeneration = 1
		f, ok := decodeSlot(card.sectors[nextSlot])
		if !ok || !proto.Equal(f.config, c) {
			t.Fatalf("saved %v, want %v", f.config, c)
		}
	}
}

func TestInvalidNamedControls(t *testing.T) {
	for name, edit := range map[string]func(*configpb.Settings){
		"missing player":    func(c *configpb.Settings) { c.Player_2 = nil },
		"missing start":     func(c *configpb.Settings) { c.Player_1.Start = 0 },
		"duplicate":         func(c *configpb.Settings) { c.Player_1.Up = c.Player_2.Up },
		"overflow":          func(c *configpb.Settings) { c.Player_1.Up += 256 },
		"one third button":  func(c *configpb.Settings) { c.Player_2.Button_3 = 2 },
		"future generation": func(c *configpb.Settings) { c.ControlsGeneration = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			c := namedSettings()
			c.Pins = testMap[:]
			edit(c)
			s := settingsRecord(t, c, 1)
			if _, ok := decodeSlot(&s); ok {
				t.Fatal("accepted invalid named controls")
			}
		})
	}
}

func TestControlMigrationAndRollback(t *testing.T) {
	card := newCard()
	file, reason := prepareCard(card)
	if reason != "" {
		t.Fatal(reason)
	}
	*card.sectors[firstSlot] = settingsRecord(t, &configpb.Settings{Pins: testMap[:]}, 1)
	var f mapFile
	if f.load(file) != "" || f.pins != testMap || len(card.writes) != 0 {
		t.Fatal("legacy load")
	}
	if reason := saveMap(file, testMap); reason != "" {
		t.Fatal(reason)
	}
	if f.load(file) != "" || f.config.ControlsGeneration != 2 || f.config.Player_1.Up != 14 {
		t.Fatal("migration")
	}
	// Old code edits only field 1, carrying the named fields forward unchanged.
	changed := testMap
	changed[0], changed[1] = changed[1], changed[0]
	f.config.Pins = changed[:]
	future := protowire.AppendVarint(protowire.AppendTag(nil, 42, protowire.VarintType), 123)
	f.config.Player_2.ProtoReflect().SetUnknown(future)
	*card.sectors[firstSlot] = settingsRecord(t, f.config, 3)
	if f.load(file) != "" || f.pins != changed {
		t.Fatal("lost rollback edit")
	}
	if reason := saveMap(file, changed); reason != "" {
		t.Fatal(reason)
	}
	if f.load(file) != "" || f.config.ControlsGeneration != 4 || f.config.Player_1.Up != 4 ||
		!bytes.Equal(f.config.Player_2.ProtoReflect().GetUnknown(), future) {
		t.Fatal("failed to refresh controls or preserve nested fields")
	}
}
