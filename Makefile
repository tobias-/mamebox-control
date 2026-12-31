.DEFAULT_GOAL := build
BINARY ?= $(notdir $(shell go list -m))
VERSION ?= dev
REVISION := $(shell git rev-parse --verify HEAD 2>/dev/null | cut -c1-7)
FIRMWARE := $(shell go list -m)/internal/firmware
TAMAGO ?= build/tamago
PI_GO = GOOS=tamago GOOSPKG=github.com/usbarmory/tamago GOARCH=arm GOARM=5 CGO_ENABLED=0 $(TAMAGO)
.PHONY: build clean fmt-check lint test vet vuln check tools release

build:
	mkdir -p build/boot
	go build -o build/tamago github.com/usbarmory/tamago/cmd/tamago
	$(PI_GO) vet ./cmd/mamebox
	$(PI_GO) vet -tags bootselector ./cmd/selector
	$(PI_GO) build -tags bootselector -trimpath -ldflags '-T 0x110000 -R 0x1000' -o build/selector.elf ./cmd/selector
	go run ./cmd/mkimage -loader build/selector.elf build/boot/loader.bin
	$(PI_GO) build -trimpath -ldflags '-T 0x110000 -R 0x1000 -X $(FIRMWARE).buildVersion=$(VERSION) -X $(FIRMWARE).buildRevision=$(or $(REVISION),unknown)' -o build/mamebox.elf ./cmd/mamebox
	MAMEBOX_VERSION="$(VERSION)" MAMEBOX_REVISION="$(or $(REVISION),unknown)" go run ./cmd/mkimage build/mamebox.elf build/kernel.img
	rm -f build/boot/kernel.img
	for slot in a b c; do \
		file="build/boot/kernel_$$slot.img"; \
		truncate -s 0 "$$file" && truncate -s 16M "$$file" && \
		printf 'KERNEL_%sIMG' "$$slot" | tr a-z A-Z | dd of="$$file" bs=512 seek=32767 conv=notrunc status=none || exit 1; \
	done
	dd if=build/kernel.img of=build/boot/kernel_a.img bs=1M conv=notrunc status=none
	cp config.txt cmdline.txt LFS.TXT build/boot/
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
