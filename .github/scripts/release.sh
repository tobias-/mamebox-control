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
cp build/boot/{kernel.img,config.txt,cmdline.txt,MAMEBOX.CFG} setup.html README.md "$work/card/"
cp "$(go env GOROOT)/LICENSE" "$work/card/LICENSE-Go.txt"
cp "$(go list -m -f '{{.Dir}}' github.com/usbarmory/tamago)/LICENSE" "$work/card/LICENSE-TamaGo.txt"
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
    cd ../dist
    unzip -tq ./*.zip
    sha256sum ./*.zip > SHA256SUMS
    sha256sum -c SHA256SUMS
)
rm -rf dist
mv "$work/dist" dist
