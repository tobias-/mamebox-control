package firmware

import (
	"errors"

	"github.com/soypat/lfs"
)

const (
	bootStart = 2048
	bootCount = 64 * 2048
	dataStart = bootStart + bootCount
	dataCount = 256 * 2048
	pageBytes = 512
	eraseSize = 4096
)

var errSD = errors.New("SD transfer failed or outside settings partition")

type volume struct {
	card blockDevice
	fs   lfs.FS
}

func (v *volume) transfer(buf []byte, start int64, write bool) (int, error) {
	if start < 0 || start > dataCount || len(buf)%pageBytes != 0 || int64(len(buf)/pageBytes) > dataCount-start {
		return 0, errSD
	}
	for i := 0; i < len(buf); i += pageBytes {
		lba := dataStart + uint32(start) + uint32(i/pageBytes)
		p := (*sector)(buf[i:])
		if write {
			if !v.card.write(lba, p) {
				return i, errSD
			}
		} else if !v.card.read(lba, p) {
			return i, errSD
		}
	}
	return len(buf), nil
}

func (v *volume) ReadBlocks(buf []byte, start int64) (int, error) {
	return v.transfer(buf, start, false)
}

func (v *volume) WriteBlocks(buf []byte, start int64) (int, error) {
	return v.transfer(buf, start, true)
}

// SD allows sector overwrites. Explicitly clearing reused metadata also
// keeps stale directory commits from surviving a fresh format.
func (v *volume) EraseBlocks(start, count int64) error {
	if start < 0 || start > dataCount || count < 0 || count > dataCount-start {
		return errSD
	}
	var erased sector
	for i := range erased {
		erased[i] = 0xff
	}
	for i := int64(0); i < count; i++ {
		if !v.card.write(dataStart+uint32(start+i), &erased) {
			return errSD
		}
	}
	return nil
}
