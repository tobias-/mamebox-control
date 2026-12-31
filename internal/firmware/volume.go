package firmware

import (
	"errors"

	"github.com/soypat/lfs"
)

const (
	bootCount = 64 * 2048
	dataCount = 256 * 2048
	pageBytes = 512
	eraseSize = 4096
)

var errSD = errors.New("SD transfer failed or outside settings partition")

type volume struct {
	card  blockDevice
	start uint32
	fs    lfs.FS
}

func (v *volume) transfer(buf []byte, start int64, write bool) (int, error) {
	if start < 0 || start > dataCount || len(buf)%pageBytes != 0 || int64(len(buf)/pageBytes) > dataCount-start {
		return 0, errSD
	}
	for i := 0; i < len(buf); i += pageBytes {
		lba := v.start + uint32(start) + uint32(i/pageBytes)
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
		if !v.card.write(v.start+uint32(start+i), &erased) {
			return errSD
		}
	}
	return nil
}

func (v *volume) readSlot(i int, data *sector) bool {
	return v.accessSlot(i, data, lfs.ReadOnly)
}

func (v *volume) writeSlot(i int, data *sector) bool {
	return v.accessSlot(i, data, lfs.ReadWrite)
}

func (v *volume) accessSlot(i int, data *sector, mode lfs.OpenFlags) bool {
	var file lfs.File
	if i < 0 || i > 1 || v.fs.OpenFile(&file, settingsName, mode) != nil {
		return false
	}
	var n int
	var err error
	if file.Size() == 2*pageBytes {
		if mode == lfs.ReadOnly {
			n, err = file.ReadAt(data[:], int64(i)*pageBytes)
		} else {
			n, err = file.WriteAt(data[:], int64(i)*pageBytes)
		}
	}
	return file.Close() == nil && err == nil && n == pageBytes
}
