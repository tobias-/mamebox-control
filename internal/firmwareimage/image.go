// Package firmwareimage defines the Pi Zero boot and update file format.
// The FAT kernel and the serial update are the same flat ARM image.
package firmwareimage

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
)

// Load and size bounds describe the flat BCM2835 image.
const (
	Load    = 0x8000
	MaxSize = 0x1000000 - Load
	MinSize = 0x110000 - Load + 4
	// Handoff is zero on disk. Only the loader sets it in the RAM copy.
	Handoff = 20
	magic   = "MBOXPI03" // FAT32 kernel slots and MBBOOT03 boot selection
	digest  = 24
)

var le = binary.LittleEndian

// Seal writes the board, boot ABI, size and digest into the unused gap
// between the entry stub and the ELF segments. It is not a signature.
func Seal(img []byte) {
	copy(img[8:], magic)
	le.PutUint32(img[16:], uint32(len(img)))
	le.PutUint32(img[Handoff:], 0)
	sum := checksum(img, nil)
	copy(img[digest:], sum[:])
}

func checksum(img []byte, poll func()) [sha256.Size]byte {
	h := sha256.New()
	h.Write(img[:digest])
	for data := img[digest+sha256.Size:]; len(data) > 0; {
		n := min(1024, len(data))
		h.Write(data[:n])
		data = data[n:]
		if poll != nil {
			poll()
		}
	}
	return [sha256.Size]byte(h.Sum(nil))
}

// Size returns the logical kernel length from the first sector of a
// preallocated boot file. Reject malformed headers before allocating RAM.
func Size(header []byte) int {
	if len(header) < digest+sha256.Size || le.Uint32(header) != 0xe51ff004 ||
		string(header[8:16]) != magic || le.Uint32(header[Handoff:]) != 0 {
		return 0
	}
	n := le.Uint32(header[16:])
	if n < MinSize || n > MaxSize || n%4 != 0 {
		return 0
	}
	return int(n)
}

// Valid rejects wrong targets, truncated files and invalid entry points.
// An optional poll callback keeps the USB keyboard responsive while hashing.
func Valid(img []byte, poll func()) bool {
	if len(img) == 0 || Size(img) != len(img) {
		return false
	}
	entry := le.Uint32(img[4:])
	return entry >= 0x110000 && entry%4 == 0 && entry <= Load+uint32(len(img))-4 &&
		[sha256.Size]byte(img[digest:]) == checksum(img, poll)
}

// SetBuild stores optional diagnostic labels in the unused gap before
// sealing. Older selectors already cover this region with the digest.
func SetBuild(img []byte, version, revision string) {
	if len(img) < MinSize || len(version) > 24 || len(revision) > 24 {
		return
	}
	clear(img[64:112])
	copy(img[64:88], version)
	copy(img[88:112], revision)
}

// Build returns empty labels for older, zero-filled images.
func Build(img []byte) (string, string) {
	if len(img) < MinSize {
		return "", ""
	}
	return string(bytes.TrimRight(img[64:88], "\x00")), string(bytes.TrimRight(img[88:112], "\x00"))
}
