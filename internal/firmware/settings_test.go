package firmware

import (
	"bytes"
	"hash/crc32"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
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
