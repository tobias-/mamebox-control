#!/usr/bin/env bash
set -euo pipefail
image=$1
device=$(realpath -e -- "${2:?Set DEVICE to the whole SD card}") || exit 1
[[ -f $image && $(stat -c %s "$image") == 68157440 ]]
validate() {
    [[ -b $device && $(lsblk -dnro TYPE "$device") == disk ]] || return 1
    [[ $(lsblk -dnro LOG-SEC "$device") == 512 ]] || return 1
    [[ $(lsblk -bdnro SIZE "$device") -ge 336592896 ]] || return 1
    [[ $(lsblk -dnro RM "$device") == 1 || $device =~ ^/dev/mmcblk[0-9]+$ ]] || return 1
    local mounts types
    mounts=$(lsblk -nr -o MOUNTPOINTS "$device") || return 1
    types=$(lsblk -nr -o TYPE "$device") || return 1
    [[ -z ${mounts//[[:space:]]/} && -n $types ]] || return 1
    ! grep -qvE '^(disk|part)$' <<< "$types"
}
validate || { echo "Need an unmounted, unused removable disk or MMC card with 512-byte sectors and at least 321 MiB." >&2; exit 1; }
lsblk -o NAME,MODEL,SIZE,TYPE,MOUNTPOINTS "$device"
printf 'This replaces the partition table and discards existing settings. Type %s to erase: ' "$device"
read -r answer </dev/tty
[[ $answer == "$device" ]] || exit 1
sudo -v
validate || exit 1
sudo dd if="$image" of="$device" bs=1M conv=fsync,nocreat status=progress
sudo cmp -n 68157440 "$image" "$device"
sudo blockdev --rereadpt "$device"
echo "Verified boot image. Eject the card and boot the Pi to initialize LittleFS."
