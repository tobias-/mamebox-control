package main

import (
	"bytes"
	"debug/elf"
	"testing"
)

func TestImage(t *testing.T) {
	const text = 0x110000
	code := []byte{1, 2, 3, 4}
	p := &elf.Prog{
		ProgHeader: elf.ProgHeader{Type: elf.PT_LOAD, Flags: elf.PF_X, Paddr: text, Vaddr: text, Filesz: 4, Memsz: 8},
		ReaderAt:   bytes.NewReader(code),
	}
	f := &elf.File{FileHeader: elf.FileHeader{Type: elf.ET_EXEC, Machine: elf.EM_ARM, Data: elf.ELFDATA2LSB, Entry: text}, Progs: []*elf.Prog{p}}
	img, err := image(f)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img[:8], []byte{4, 0xf0, 0x1f, 0xe5, 0, 0, 0x11, 0}) {
		t.Fatalf("bad entry stub %x", img[:8])
	}
	if !bytes.Equal(img[text-load:], []byte{1, 2, 3, 4, 0, 0, 0, 0}) {
		t.Fatal("bad code or BSS")
	}
	f.Entry += 4
	if _, err = image(f); err == nil {
		t.Fatal("entry in BSS")
	}
	f.Entry = text
	p.Memsz = 3
	if _, err = image(f); err == nil {
		t.Fatal("segment overflow")
	}
}
