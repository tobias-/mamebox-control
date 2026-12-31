package firmware

import (
	"bytes"
	"errors"
	"io/fs"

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
	poll  func()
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

const (
	uploadTemp = "/tmp/upload.img"
	configTemp = "/tmp/settings"
	bootTemp   = "/tmp/boot"
)

func (v *volume) prepareTemp() bool {
	var info lfs.FileInfo
	if err := v.fs.Stat("/tmp", &info); errors.Is(err, fs.ErrNotExist) {
		return v.fs.Mkdir("/tmp") == nil
	} else if err != nil || !info.IsDir() {
		return false
	}
	for _, path := range []string{uploadTemp, configTemp, bootTemp} {
		if err := v.fs.Stat(path, &info); !errors.Is(err, fs.ErrNotExist) &&
			(err != nil || info.IsDir() || v.fs.Remove(path) != nil) {
			return false
		}
	}
	return true
}

func (v *volume) readSmall(path string, buf []byte) (int, bool) {
	var f lfs.File
	if v.fs.OpenFile(&f, path, lfs.ReadOnly) != nil {
		return 0, false
	}
	size := f.Size()
	var n int
	var err error
	if size > 0 && size <= int64(len(buf)) {
		n, err = f.Read(buf[:size])
	}
	return n, f.Close() == nil && err == nil && n > 0 && int64(n) == size
}

// No other file may be open during this transaction. SD writes wait for
// transfer completion and DAT0 ready. LittleFS commits directory changes
// in Rename, without a separate FS.Sync. Remount to bypass its caches.
func (v *volume) atomicWrite(tmp, path string, data []byte) bool {
	var f lfs.File
	if v.fs.OpenFile(&f, tmp, lfs.Create|lfs.WriteOnly|lfs.Truncate) != nil {
		return false
	}
	n, err := f.Write(data)
	synced := err == nil && n == len(data) && f.Sync() == nil
	if f.Close() != nil || !synced {
		return false
	}
	var check sector
	if n, ok := v.readSmall(tmp, check[:len(data)]); !ok || n != len(data) || !bytes.Equal(check[:len(data)], data) {
		return false
	}
	if v.fs.Rename(tmp, path) != nil || v.fs.Unmount() != nil ||
		v.fs.Mount(v, pageBytes, eraseSize, lfs.ModeRW) != nil {
		return false
	}
	n, ok := v.readSmall(path, check[:])
	return ok && bytes.Equal(check[:n], data)
}

func (v *volume) readSettings(records *[2]sector) (int, bool) {
	var raw [2 * pageBytes]byte
	n, ok := v.readSmall(settingsName, raw[:])
	if !ok || (n != pageBytes && n != len(raw)) {
		return 0, false
	}
	records[0] = sector(raw[:])
	if n == len(raw) {
		records[1] = sector(raw[pageBytes:])
		i := newest(records[:]).current
		if i < 0 || !v.atomicWrite(configTemp, settingsName, records[i][:]) {
			return 0, false
		}
		records[0] = records[i]
	}
	return 1, true
}

func (v *volume) replaceSettings(_ int, data *sector) string {
	if !v.atomicWrite(configTemp, settingsName, data[:]) {
		return "LittleFS write or verification failed."
	}
	return ""
}
