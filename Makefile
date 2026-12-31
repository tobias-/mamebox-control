.DEFAULT_GOAL := build
BINARY ?= $(notdir $(shell go list -m))
VERSION ?= dev
REVISION := $(shell git rev-parse --verify HEAD 2>/dev/null | cut -c1-7)
TAMAGO ?= build/tamago
PI_GO = GOOS=tamago GOOSPKG=github.com/usbarmory/tamago GOARCH=arm GOARM=5 CGO_ENABLED=0 $(TAMAGO)
.PHONY: build clean fmt-check lint test vet vuln check tools release

build:
	mkdir -p build/boot
	go build -o build/tamago github.com/usbarmory/tamago/cmd/tamago
	$(PI_GO) vet ./cmd/mamebox
	$(PI_GO) build -trimpath -ldflags '-T 0x110000 -R 0x1000' -o build/mamebox.elf ./cmd/mamebox
	go run ./cmd/mkimage build/mamebox.elf build/boot/kernel.img
	cp config.txt cmdline.txt build/boot/
	for i in 1 2; do printf MAMEBOX1 | dd bs=512 count=1 conv=sync status=none; done > build/boot/MAMEBOX.CFG

clean:
	rm -rf build dist

fmt-check:
	@files=$$(gofmt -l .) || exit 1; \
	if test -n "$$files"; then printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; fi
	go mod tidy -diff

lint:
	golangci-lint run ./...

test:
	go test -race -cover ./...

vet:
	go vet ./...

vuln:
	govulncheck ./...

check: fmt-check vet lint test build vuln

tools:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
	go install golang.org/x/vuln/cmd/govulncheck@v1.11.0

release: build
	bash .github/scripts/release.sh "$(BINARY)" "$(VERSION)" "$(or $(REVISION),unknown)"

.PHONY: sd-image flash
sd-image: release
	bash .github/scripts/sd-image.sh "dist/$(BINARY)_$(VERSION)_pizero.zip" build/mamebox.img

export DEVICE
flash: sd-image
	bash .github/scripts/flash.sh build/mamebox.img "$$DEVICE"
