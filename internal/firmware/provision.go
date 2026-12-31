package firmware

import "github.com/soypat/lfs"

const (
	partitionTable = 446
	entrySize      = 16
	lfsType        = 0xda // Non-FAT data, so hosts leave the volume alone.
	settingsName   = "MAMEBOX.CFG"
)

// prepareCard runs before USB startup. Only a sole 64 MiB FAT32 primary
// partition can trigger provisioning. Never resize a boot filesystem.
func prepareCard(card blockDevice) (mapStore, string) {
	var mbr sector
	if !card.read(0, &mbr) || le.Uint16(mbr[510:]) != 0xaa55 {
		return nil, "Cannot read SD partition table."
	}
	p := mbr[partitionTable:510]
	boot := le.Uint32(p[8:])
	superfloppy := (mbr[0] == 0xeb || mbr[0] == 0xe9) && le.Uint16(mbr[11:]) == pageBytes
	if superfloppy || (p[4] != 0xb && p[4] != 0xc) || le.Uint32(p[12:]) != bootCount {
		return legacySettings(card)
	}
	second := p[entrySize : 2*entrySize]
	fresh := [entrySize]byte(second) == [entrySize]byte{}
	if !fresh && second[4] != lfsType {
		return legacySettings(card)
	}
	if [2 * entrySize]byte(p[2*entrySize:]) != [2 * entrySize]byte{} {
		if !fresh {
			return nil, "Extra partitions beside LittleFS. Settings disabled."
		}
		return legacySettings(card)
	}
	if (p[0] != 0 && p[0] != 0x80) || boot == 0 || boot > ^uint32(0)-bootCount-dataCount {
		return nil, "Invalid SD boot partition."
	}
	start := boot + bootCount
	if !fresh && (second[0] != 0 || le.Uint32(second[8:]) != start || le.Uint32(second[12:]) != dataCount) {
		return nil, "Unexpected LittleFS partition. Settings disabled."
	}

	// Check the address range with a read before any format or MBR write.
	var check sector
	if !card.read(start+dataCount-1, &check) {
		return nil, "Cannot access 256 MiB after the boot partition."
	}
	v := &volume{card: card, start: start}
	if fresh {
		if !card.read(boot, &check) || le.Uint16(check[19:]) != 0 || le.Uint32(check[32:]) != bootCount {
			return nil, "FAT32 size does not match the boot partition."
		}
		if reason := v.provision(); reason != "" {
			return nil, reason
		}
		// Commit last. A reset during formatting leaves the original
		// one-partition layout so that the next boot can retry.
		if !card.read(0, &check) || check != mbr {
			return nil, "SD partition table changed."
		}
		second[4] = lfsType
		le.PutUint32(second[8:], start)
		le.PutUint32(second[12:], dataCount)
		if !card.write(0, &mbr) || !card.read(0, &check) || check != mbr {
			return nil, "Cannot verify SD partition table."
		}
		log.Info().Msg("Created 256 MiB LittleFS settings partition")
	} else if v.fs.Mount(v, pageBytes, eraseSize, lfs.ModeRW) != nil {
		return nil, "LittleFS mount failed. Check the SD card."
	}
	log.Debug().Msg("Mounted LittleFS settings partition")
	return v, ""
}

func legacySettings(card blockDevice) (mapStore, string) {
	slots, ok := locateMap(card)
	if !ok || slots == [2]uint32{} {
		return nil, "Cannot find a safe 1024-byte MAMEBOX.CFG on the FAT32 boot volume."
	}
	return fatMap{card, slots}, ""
}

func (v *volume) provision() string {
	// Validate the FAT32 geometry and root directory. Import a legacy
	// settings file if present, leaving the original boot files untouched.
	slots, ok := locateMap(v.card)
	if !ok {
		return "Cannot verify the FAT32 boot volume."
	}
	var seed [2 * pageBytes]byte
	if slots == [2]uint32{} {
		copy(seed[:], mapMagic)
		copy(seed[pageBytes:], mapMagic)
	} else {
		// Copy good generations byte-for-byte. A damaged slot can be
		// replaced in the new file without changing the original.
		valid := false
		for i, lba := range slots {
			slot := (*sector)(seed[i*pageBytes:])
			if !v.card.read(lba, slot) {
				return "Cannot read the FAT32 settings file."
			}
			if _, _, ok := decodeSlot(slot); ok {
				valid = true
			} else {
				*slot = sector{}
				copy(slot[:], mapMagic)
			}
		}
		if !valid {
			return "Invalid FAT32 MAMEBOX.CFG. Repair the file before provisioning."
		}
	}
	var formatter lfs.Formatter
	if formatter.Format(v, pageBytes, eraseSize, dataCount*pageBytes/eraseSize, lfs.FormatParams{}) != nil {
		return "LittleFS format failed."
	}
	if v.fs.Mount(v, pageBytes, eraseSize, lfs.ModeRW) != nil {
		return "Cannot mount new LittleFS partition."
	}
	var file lfs.File
	if v.fs.OpenFile(&file, settingsName, lfs.Create|lfs.Excl|lfs.WriteOnly) != nil {
		return "Cannot create LittleFS settings file."
	}
	n, err := file.Write(seed[:])
	if file.Close() != nil || err != nil || n != len(seed) {
		return "Cannot initialize LittleFS settings."
	}
	// Reopen through a fresh mount before publishing the new partition.
	if v.fs.Unmount() != nil || v.fs.Mount(v, pageBytes, eraseSize, lfs.ModeRW) != nil {
		return "Cannot remount new LittleFS partition."
	}
	for i := range 2 {
		var got sector
		if !v.readSlot(i, &got) || got != sector(seed[i*pageBytes:]) {
			return "LittleFS settings verification failed."
		}
	}
	return ""
}
