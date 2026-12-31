module github.com/tobias-/mamebox-control

go 1.27.2

toolchain go1.27.5

require (
	github.com/rs/zerolog v1.35.1
	github.com/soypat/lfs v0.2.2
	github.com/usbarmory/tamago v1.27.5
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

tool github.com/usbarmory/tamago/cmd/tamago
