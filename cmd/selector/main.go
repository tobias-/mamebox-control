//go:build tamago && arm

// Command selector dispatches the selected FAT32 kernel on the Pi Zero.
package main

import "github.com/tobias-/mamebox-control/internal/firmware"

func main() { firmware.Boot() }
