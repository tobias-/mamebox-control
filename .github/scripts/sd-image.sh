#!/usr/bin/env bash
set -euo pipefail
archive=$1
image=$2
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
unzip -q "$archive" -d "$work/boot"
for file in bootcode.bin fixup.dat start.elf kernel.img config.txt cmdline.txt; do
    test -s "$work/boot/$file"
done
# This card stores MAMEBOX.CFG on LittleFS. Leave no stale copy on FAT.
rm -f "$work/boot/MAMEBOX.CFG"
truncate -s 64M "$work/fat"
mkfs.fat -F 32 -s 1 -S 512 -h 2048 -n MAMEBOX "$work/fat"
mcopy -i "$work/fat" "$work/boot/"* ::/
fsck.fat -n "$work/fat"
# 1 MiB gap, one FAT32 LBA entry (start 2048, length 131072).
# The firmware consumes byte 32 when it publishes partition two.
truncate -s 1M "$work/image"
put() {
    printf '%b' "$2" | dd of="$work/image" bs=1 seek="$1" conv=notrunc status=none
}
put 0 'MAMEBOX-SD-v1'
put 32 '\x01'
put 446 '\x00\x20\x21\x00\x0c\xfe\xff\xff\x00\x08\x00\x00\x00\x00\x02\x00'
put 510 '\x55\xaa'
cat "$work/fat" >> "$work/image"
test "$(stat -c %s "$work/image")" = 68157440
mv -fT "$work/image" "$image"
