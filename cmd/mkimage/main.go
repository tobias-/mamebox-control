// Command mkimage turns the linked TamaGo ELF into a flat Pi Zero boot image.
package main

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	"github.com/tobias-/mamebox-control/internal/firmwareimage"
	"github.com/tobias-/mamebox-control/internal/logging"
)

const load = firmwareimage.Load

var log = logging.New(os.Stderr)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if event := log.Error(); event.Enabled() {
			event.Err(err).Msg("Boot image creation failed")
		} else {
			// A failed build must remain visible with diagnostics disabled.
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	loader := len(args) > 0 && args[0] == "-loader"
	if loader {
		args = args[1:]
	}
	if len(args) != 2 {
		return errors.New("usage: mkimage [-loader] input.elf output.img")
	}
	f, err := elf.Open(args[0])
	if err != nil {
		return err
	}
	log.Debug().Str("input", args[0]).Uint64("entry", f.Entry).Msg("Opened firmware ELF")
	img, err := image(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	// Only application kernels can be installed over the serial port.
	if !loader {
		firmwareimage.SetBuild(img, os.Getenv("MAMEBOX_VERSION"), os.Getenv("MAMEBOX_REVISION"))
		firmwareimage.Seal(img)
		if !firmwareimage.Valid(img, nil) {
			return errors.New("invalid firmware image")
		}
	}
	if err := os.WriteFile(args[1], img, 0644); err != nil {
		return err
	}
	log.Info().Str("output", args[1]).Int("bytes", len(img)).Msg("Wrote Pi Zero boot image")
	return nil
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
		log.Trace().Uint64("address", p.Paddr).Uint64("file_bytes", p.Filesz).
			Uint64("memory_bytes", p.Memsz).Msg("Validating load segment")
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
	img := make([]byte, (end-load+3)&^3)           // Includes zero-filled BSS.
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
