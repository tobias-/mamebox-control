#!/usr/bin/env bash
set -euo pipefail

name=$1
version=$2
revision=$3
if [[ ! $name =~ ^[[:alnum:]][[:alnum:]_.-]*$ ||
      ! $version =~ ^(dev|v[0-9]+\.[0-9]+\.[0-9]+)$ ||
      ! $revision =~ ^([a-f0-9]{7}|unknown)$ ]]; then
    echo "Expected a binary name, dev or vMAJOR.MINOR.PATCH, and a Git revision" >&2
    exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/dist" "$work/card"
cp build/kernel.img "$work/dist/${name}_${version}_kernel.img"
cp build/boot/{loader.bin,kernel_[abc].img,config.txt,cmdline.txt,LFS.TXT,MAMEBOX.CFG} setup.html README.md "$work/card/"
cp "$(go env GOROOT)/LICENSE" "$work/card/LICENSE-Go.txt"
cp "$(go list -m -f '{{.Dir}}' github.com/usbarmory/tamago)/LICENSE" "$work/card/LICENSE-TamaGo.txt"
cp "$(go list -m -f '{{.Dir}}' github.com/soypat/lfs)/LICENSE" "$work/card/LICENSE-LittleFS.txt"
cp "$(go list -m -f '{{.Dir}}' google.golang.org/protobuf)/LICENSE" "$work/card/LICENSE-Protobuf.txt"
printf '%s %s (%s)\n' "$name" "$version" "$revision" > "$work/card/version.txt"
commit=5ae53961ff9a22870b45df22d8461469aedc939f
for file in LICENCE.broadcom bootcode.bin fixup.dat start.elf; do
    curl -fsSL --retry 3 "https://raw.githubusercontent.com/raspberrypi/firmware/$commit/boot/$file" \
        -o "$work/card/$file"
done
(
    cd "$work/card"
    sha256sum -c - <<'SUMS'
c7283ff51f863d93a275c66e3b4cb08021a5dd4d8c1e7acc47d872fbe52d3d6b  LICENCE.broadcom
3d04e3f6b3c62981c38a31429cae62aab14cfd99dedd56403c36216ac08bb16d  bootcode.bin
c7caece0c3c1e4ed316e24a96bd84baeed1aef31aa8bf99ef49a5d91683266e2  fixup.dat
1cc19e72afafccb2644e190114b4484b8e6bbec0b9e79e6e0249c9edfacdd3b6  start.elf
SUMS
    zip -q "../dist/${name}_${version}_pizero.zip" ./*
    unzip -tq ../dist/*.zip
)

# A 1 MiB gap and a 64 MiB FAT32 boot volume. The Pi adds LittleFS in
# unallocated space on the physical card, keeping the download small.
image="$work/${name}_${version}_pizero.img"
truncate -s 65M "$image"
sfdisk --quiet "$image" <<'MBR'
label: dos
unit: sectors

start=2048, size=131072, type=c, bootable
MBR
truncate -s 64M "$work/boot.fat"
mkfs.fat -F 32 -s 1 -S 512 -h 2048 -n MAMEBOX "$work/boot.fat"
# Keep the blank legacy settings file in the ZIP only. A FAT copy
# on the image would be stale after the first save to LittleFS.
rm "$work/card/MAMEBOX.CFG"
mcopy -i "$work/boot.fat" "$work/card/"* ::/
fsck.fat -n "$work/boot.fat"
dd if="$work/boot.fat" of="$image" bs=1M seek=1 conv=notrunc status=none
for file in loader.bin kernel_{a,b,c}.img config.txt LFS.TXT; do
    mcopy -i "$image@@1048576" "::/$file" "$work/$file"
    cmp "build/boot/$file" "$work/$file"
done
MAMEBOX_TEST_IMAGE="$image" MAMEBOX_TEST_KERNEL="$PWD/build/kernel.img" \
    go test -count=1 -run '^TestReleaseCard$' ./internal/firmware
gzip -nc "$image" > "$work/dist/${name}_${version}_pizero.img.gz"
(
    cd "$work/dist"
    gzip -t ./*.img.gz
    sha256sum ./*.zip ./*.img.gz ./*_kernel.img > SHA256SUMS
    sha256sum -c SHA256SUMS
)
rm -rf dist
mv "$work/dist" dist
