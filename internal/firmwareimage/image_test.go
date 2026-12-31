package firmwareimage

import "testing"

func TestManifest(t *testing.T) {
	img := make([]byte, MinSize+16)
	le.PutUint32(img, 0xe51ff004)
	le.PutUint32(img[4:], 0x110000)
	Seal(img)
	polls := 0
	if !Valid(img, func() { polls++ }) || polls == 0 {
		t.Fatal("valid image rejected or USB not serviced")
	}
	for _, off := range []int{0, 4, 8, 16, Handoff, digest, len(img) - 1} {
		img[off] ^= 1
		if Valid(img, nil) {
			t.Fatalf("corruption accepted at byte %d", off)
		}
		img[off] ^= 1
	}
	if Valid(img[:len(img)-4], nil) || Valid(nil, nil) {
		t.Fatal("truncation accepted")
	}
	for _, entry := range []uint32{0x8000, 0x110001, Load + uint32(len(img))} {
		le.PutUint32(img[4:], entry)
		Seal(img)
		if Valid(img, nil) {
			t.Fatalf("accepted invalid entry %x", entry)
		}
	}
}
