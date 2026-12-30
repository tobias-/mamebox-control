// Command mkimage turns the linked TamaGo ELF into a flat Pi Zero boot image.
package main

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"log"
	"os"
)

const load = 0x8000

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: mkimage firmware.elf kernel.img")
	}
	f, err := elf.Open(os.Args[1])
	check(err)
	defer func() { check(f.Close()) }()
	img, err := image(f)
	check(err)
	check(os.WriteFile(os.Args[2], img, 0644))
}

func image(f *elf.File) ([]byte, error) {
	if f.Type != elf.ET_EXEC || f.Machine != elf.EM_ARM || f.Data != elf.ELFDATA2LSB || f.Entry%4 != 0 {
		return nil, errors.New("expected a little-endian ARM executable")
	}

	// 0x100000..0x10efff is reserved for the runtime's vectors and MMU.
	end := uint64(0)
	entryOK := false
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		if p.Paddr < 0x10f000 || p.Paddr != p.Vaddr || p.Filesz > p.Memsz ||
			p.Paddr+p.Memsz > 0x1000000 || p.Paddr+p.Memsz < p.Paddr {
			return nil, errors.New("unexpected load segment")
		}
		if p.Flags&elf.PF_X != 0 && p.Paddr <= f.Entry && f.Entry < p.Paddr+p.Filesz {
			entryOK = true
		}
		end = max(end, p.Paddr+p.Memsz)
	}
	if !entryOK {
		return nil, errors.New("invalid entry point")
	}
	img := make([]byte, end-load)                  // Includes zero-filled BSS.
	binary.LittleEndian.PutUint32(img, 0xe51ff004) // LDR pc, [pc, #-4]
	binary.LittleEndian.PutUint32(img[4:], uint32(f.Entry))
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD {
			if _, err := p.ReadAt(img[p.Paddr-load:p.Paddr-load+p.Filesz], 0); err != nil {
				return nil, err
			}
		}
	}
	return img, nil
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
