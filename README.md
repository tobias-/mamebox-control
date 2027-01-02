# MAMEbox

A bare-metal USB keyboard for an original Raspberry Pi Zero v1.3 (BCM2835, ARMv6). The daughterboard has 14 signal wires and a ground. The default assumes four direction switches, two action buttons and Start per player. A single HID report represents everything held by both players. The Pi boots straight into Go firmware using [TamaGo](https://github.com/usbarmory/tamago). No Raspberry Pi OS installation is needed.

**Hardware validation is still pending.** The firmware builds and its switch logic, reports and simulated USB exchanges pass host tests. Enumeration and SD writes on a real Zero, the daughterboard wiring and end-to-end latency need a bench test.

## First boot and wiring test

1. **Check the daughterboard with power disconnected.** Check that the black wire at physical pin 6 is the common ground and each normally open switch connects its signal to that ground when pressed. A continuity meter can check this with the board disconnected. Look for controller chips or a scanned matrix before using this direct switch configuration. Never connect 5 V to a GPIO. See the [Pi Zero v1.3 schematic](https://datasheets.raspberrypi.com/rpizero/raspberry-pi-zero-reduced-schematics.pdf) and [GPIO reference](https://www.raspberrypi.com/documentation/computers/raspberry-pi.html#gpio).
2. For a new card, download the Pi Zero `*.img.gz` release, decompress it and write the `.img` to the **whole microSD card** with a disk imaging tool. **This replaces the partition table and any existing installation.** Leave the 64 MiB FAT32 volume at its original size. Safely eject the card. For an upgrade, see [SD card settings](#sd-card-settings).
3. For an initial USB check, you can leave the daughterboard off. With the card installed, connect a normal data-capable micro-USB cable to the [port marked USB closest to HDMI](https://pip-assets.raspberrypi.com/categories/685-app-notes-guides-whitepapers/documents/RP-009276-WP-1-Using%20OTG%20mode%20on%20Raspberry%20Pi%20SBCs.pdf). Leave PWR IN empty. The host should see the **MAMEbox** keyboard and a USB serial port on the same cable. A steady green ACT light means the host selected the USB configuration.
4. Unplug the Pi before fitting the verified daughterboard. Reconnect it with the joysticks centered and all buttons released. Open the **USB serial port** in a terminal that asserts DTR. On Linux with [pySerial](https://pyserial.readthedocs.io/en/latest/tools.html), use the command below, replacing the device name if needed.

   ```sh
   python3 -m serial.tools.miniterm /dev/ttyACM0 115200
   ```

5. Type **`setup`** and press Enter. Commands work even when logging is off. The Pi echoes commands as you type. Leave local echo off in picocom to avoid double characters. The Pi releases keyboard keys and prompts for each control. Press one direction or button, hold it briefly and release it before the next prompt. The default covers Up, Down, Left, Right, Button 1, Button 2 and Start for each player. Use `setup 3` only for a board with three action buttons per player and 16 distinct inputs.
6. Review the GPIO numbers printed for both players. Type **`save`** and press Enter. Wait for **Saved and verified MAMEBOX.CFG** before unplugging. The new mapping works immediately and loads on subsequent boots. No SD card removal or reboot is needed.

Use `undo` to repeat the previous assignment, `cancel` to discard the candidate, or `help` for a reminder. A serial disconnect or two minutes of inactivity before saving cancels setup. A duplicate switch or diagonal requires release and a retry. The wizard waits for 15 ms of stable press and release. A failed write leaves the live mapping unchanged and lets you retry or cancel.

### SD card settings

Use an SD v2 or newer card with 512-byte sectors and at least 321 MiB of space. The 65 MiB image contains a standard MBR, a 1 MiB gap and one 64 MiB FAT32 boot partition. On first boot the Pi creates a 256 MiB [LittleFS](https://github.com/soypat/lfs) volume immediately after FAT32. Any remaining space stays unallocated.

| Partition | Sectors in the release layout | Contents |
| --- | --- | --- |
| 1 · FAT32 (0x0C) | 2,048–133,119 | Pi boot files, boot selector `loader.bin`, `kernel_a.img`, `kernel_b.img`, `kernel_c.img` and `cmdline.txt` |
| 2 · LittleFS (0xDA) | 133,120–657,407 | Shared `MAMEBOX.CFG`, boot selection, history and temporary metadata |

**Keep power connected until USB comes up on first boot.** The firmware checks the FAT32 structure and reads the last sector of the proposed volume before formatting. It mounts the new filesystem, initializes the settings file, remounts it and verifies the contents before writing and checking the second MBR entry. A failed format can retry on reboot. Power loss during the MBR write itself can still damage the partition table.

The same process runs on a manually prepared card with exactly one 64 MiB FAT32 partition in the first MBR slot (type 0x0B or 0x0C). Leave at least 256 MiB of free space **outside** that partition. The firmware will format that region even if it still contains old data. You can copy the ZIP contents to FAT32 and include your existing protobuf `MAMEBOX.CFG` in the root directory before first boot to import a saved mapping. Subsequent saves go to LittleFS. If your computer offers to format the second partition, decline.

**Shared settings.** All image slots use one 512-byte `MAMEBOX.CFG` on LittleFS. The firmware migrates the newest valid record from an older two-record file on first use. Saving reads the current [protobuf Settings](internal/configpb/settings.proto), changes the pins and retains unknown fields. It writes, syncs, closes and checks `/tmp/settings`, then atomically renames it over `MAMEBOX.CFG`. LittleFS commits the rename synchronously. The firmware remounts the volume and reads back the result before applying the mapping. A record contains an 8-byte signature, little-endian uint64 generation and uint16 payload length, up to 490 protobuf bytes and a CRC32 over the first 508 bytes.

The protobuf groups named controls under `player_1` and `player_2`. Each value is a BCM GPIO number. For example, `player_1 { up: 14 down: 4 left: 15 right: 18 button_1: 17 button_2: 27 start: 23 }` describes one player on a two-button panel. Omit `button_3` for both players when unused. The former positional `pins` field is reserved. Records containing only that field are invalid and are not migrated. Use a fresh settings file when moving from the positional format, then run `setup` to map the controls.

**Upgrading an existing card.** On a 64 MiB + 256 MiB card without this selector, install `loader.bin`, `kernel_a.img`, `kernel_b.img`, `kernel_c.img` and `config.txt` from the ZIP on FAT32 once. Copy `config.txt` last so the Pi only starts the selector once its files are present. Keep the partition table, `cmdline.txt` and LittleFS intact. The old `kernel.img` is no longer used. Use [serial updates](#update-firmware-over-usb) after that. **Do not copy the initial slot files over an existing installation of this selector.** If you tested a pre-selector build of the updater, its boot choices and firmware images are incompatible. This installation starts from A and keeps the existing mapping. Older firmware that requires two settings records cannot read migrated single-record settings.

The selector requires the 64 MiB FAT32 layout. To switch a FAT-only card to LittleFS, copy its protobuf settings to your computer, flash the new image and restore the file to FAT32 before first boot. For a legacy installation without serial updates, the standalone kernel still supports the preallocated 1,024-byte settings file when started directly as `kernel.img` with `kernel=kernel.img` in `config.txt`.

Earlier experimental fixed-layout mappings are unsupported. If you have one, keep a copy on your computer and run `setup` again. For a fresh image, leave the old file off the boot volume. For a FAT-only installation, use the blank file from the ZIP.

The firmware never shrinks FAT32 or reformats an existing partition. If LittleFS fails to mount, setup reports a storage error and the Pi uses `cmdline.txt`. A valid saved mapping overrides the pin assignments in that file. Debounce and logging options still come from it. The [BCM2835 EMMC controller](https://datasheets.raspberrypi.com/bcm2835/bcm2835-peripherals.pdf) stays idle during ordinary gameplay.

### Optional offline browser setup

With no saved mapping and `mamebox=probe`, open **setup.html** from the unpacked release on your computer. Click **Start mapping**, follow the prompts, check the wiring table and download `cmdline.txt`. Replace that file on the card with the Pi unplugged, eject the card and reboot. The browser uses physical key codes, so avoid typing on your regular keyboard during this method.

### Daughterboard wiring

The supplied J8 connections are listed in **setup.html**. The black wire runs from F02 to F03, physical pin 6 (GND). The grey wire runs from V05 to V04, physical pin 37 (GPIO26). Wire colors repeat, so use the holes and physical pins to distinguish them.

- `mamebox=probe` configures only BCM **4, 8, 13, 14, 15, 17, 18, 19, 22, 23, 24, 25, 26, 27** as switch inputs. The UART is off to free GPIO14 and GPIO15. The internal pull-ups stay enabled. Released reads high and pressed reads low.
- Setup accepts one stable contact at a time and waits for release. Diagnostic keys A through Z correspond to GPIO2 through GPIO27. For example, grounding GPIO26 sends Y. The page uses physical key codes, independent of the typed character. The 15 ms stability check only applies during setup.
- A duplicate GPIO warning means two assignments would use the same signal. Undo an incorrect step or check the wiring. Two switches sharing one GPIO cannot be distinguished independently by firmware.
- If the cabinet turns out to have three action buttons **plus** Start per player, locate two additional independent wires. For that layout use `mamebox=probe-all` to scan BCM2 through BCM27 with pull-ups and choose **3** in the setup page. GPIO0 and GPIO1 remain reserved.

The downloaded line has 16 slots. An L prefix means a grounded switch with an internal pull-up. A dash in each unused Button 3 slot keeps both Start keys in their original positions. Use the order discovered by pressing the controls. The following **example** uses table order only to illustrate the format.

```text
mamebox=L14,L4,L15,L18,L17,L27,-,L23,L22,L24,L25,L8,L13,L19,-,L26
```

Manual H entries for other boards still request active-high inputs with pull-downs, except on GPIO2 and GPIO3. The setup page always generates L entries for this board.

The first eight entries are Player 1, then eight for Player 2. Within each player, use the order below. Key assignments follow [MAME's default arcade controls](https://docs.mamedev.org/usingmame/defaultkeys.html#default-arcade-game-controls).

| Switch | Player 1 | Player 2 |
| --- | --- | --- |
| Up | Up arrow | R |
| Down | Down arrow | F |
| Left | Left arrow | D |
| Right | Right arrow | G |
| Button 1 | Left Ctrl | A |
| Button 2 | Left Alt | S |
| Button 3 (optional) | Space | Q |
| Start | 1 | 2 |

**Sleep shortcut.** Hold both mapped Start buttons together continuously for five seconds to send one USB HID System Sleep request. Release both to rearm. The host decides whether to suspend. Ordinary Start keys remain active throughout the hold. The shortcut is inactive in probe mode, setup and monitor, or if either Start is unassigned.

Start uses the number row. Coin insertion remains on the host keyboard. Keep MAME focused while playing. Ctrl and Alt are real keyboard modifiers, so the desktop may intercept some shortcuts before MAME receives them.

## Test simultaneous keys

On Linux, use `lsusb -t` to see the negotiated speed and `sudo evtest --grab` to select the MAMEbox keyboard for an exclusive input test. Use your regular keyboard to exit with Ctrl+C. A text editor cannot show the complete held state.

Keep the following test under five seconds to avoid requesting sleep. Hold Player 1 up-right, Player 2 down-left, all four action buttons and both Starts. Expect 10 keys down if both sticks allow diagonals. Release one control at a time. Each release should affect only that key. With four-way gates, use one direction per player for eight held keys. For a raw HID capture the 10-key example gives this 16-byte input report, with no report ID.

```text
05 90 02 40 c0 00 00 00 00 00 80 04 00 00 00 00
```

### Rollover and timing

- One GPIO bank read samples both players. Each switch has an independent 2,500 µs lockout after an accepted transition. The first edge passes through immediately. An opposite edge during lockout is reported at expiry if still present. Tune by appending e.g. ` debounce_us=4000` to the mapping line. Range 0 through 20000, with 0 disabling debounce.
- The [HID bitmap](https://docs.kernel.org/hid/hidintro.html) uses a modifier byte followed by 119 bits indexed by keyboard usage and one Generic Desktop System Sleep bit. No ordering, direction suppression or six-key limit is imposed. The interface requires a host that understands HID report descriptors. Boot-only BIOS and some KVM inputs may be incompatible.
- The DWC2 controller requests [one interrupt poll per USB service interval](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/usbspec/ns-usbspec-_usb_endpoint_descriptor), 125 µs at high speed and 1 ms at full speed. That is a request to the host. Actual input latency also includes switch behavior, host scheduling and the game. The firmware leaves a packet in flight intact and sends the latest complete state as soon as the endpoint is free. Changes too short to span a host poll can merge.

## Update firmware over USB

Use the release asset ending in **`_kernel.img`** or a local `build/kernel.img`. The compressed SD image is for initial card installation. Only send trusted builds from an authorized computer. Anyone with write access to the serial port can install firmware. The target header and SHA-256 digest check integrity, with no signature or host authentication.

1. Open the CDC port (usually `/dev/ttyACM0`) with DTR asserted. Type `version` and press Enter to check the running build. Finish or cancel any ongoing setup.
2. In a ZMODEM-capable terminal, choose **Send file → ZMODEM** directly. Alternatively, type `upload` and press Enter. The Pi sends [ZRINIT](https://github.com/TeraTermProject/teraterm/wiki/ZMODEM-Protocol). Terminals with ZMODEM auto-detection may open a file picker. Otherwise start the send manually. Send one binary image with its size. Ctrl+C cancels while waiting for a sender. An idle transfer times out after 60 seconds.
3. **Keep the Pi powered after the sender finishes.** Command echo and logging pause when the Pi detects `upload` or the ZMODEM handshake. Both resume immediately after the final ZMODEM `OO`, while the Pi verifies and copies the image. Resumed logs alone do not indicate a successful installation. Wait for `Selected … for next boot` or check `version` for the new `next` slot. The running firmware stays active. A failed transfer can be retried from the beginning.
4. Type `reboot` when convenient, or power cycle later. Reconnect and check `version`. Keep the Pi connected to a USB host while testing a new image.

On Linux, close any other terminal using the port. With `lrzsz` installed, you can send directly from a shell. Leave `cat` open until the selection message appears, then press Ctrl+C.

```sh
(
    exec 3<>/dev/ttyACM0
    stty raw -echo -ixon -ixoff <&3
    sz -b build/kernel.img <&3 >&3 && cat <&3
)
```

| Command | Effect |
| --- | --- |
| `monitor` or `stat+` | Watch BCM GPIO2–27 outside setup. The first edge prints immediately, e.g. `GPIO 14 LOW`. Further edges on that pin restart a quiet interval (`debounce_us`, default 2500 µs). Once quiet, the final level prints only if it differs from the last reported level. Set `debounce_us=0` for raw changes. Keyboard buttons and background log output pause. Serial echo stays on. Submit any command to stop and run it, or press Ctrl+C or Escape to stop. Release held controls to resume gameplay. The queue holds 128 changes and warns on overflow. The `stat` baseline stays independent. |
| `stat` | Show BCM GPIO2–27 in ascending physical J8 pin order, with HIGH/LOW, instantaneous pressed/released state and assigned name (e.g. Player 1 Up). The `Changed` column shows `YES` when the raw level differs from the previous `stat`, including on unmapped pins. `-` means unchanged or the first reading after boot. A press and release between readings will not show up. Inactive pins show `-` for state. During setup, names reflect assignments made so far. |
| `version` | Show running version, Git revision, slot, trial status, confirmed image, previous image and next boot. |
| `history` | Show the last 16 upload and rollback attempts, newest first. |
| `upload` | Request a ZMODEM send from the host. |
| `rollback` | Schedule the previous image for one trial on the next boot. Available after the first successful update. |
| `cancel` | Clear a pending boot choice, or cancel the current setup wizard. |
| `reboot` | Restart the Pi explicitly. |

The USB serial command `history` reads `history.log` on LittleFS. Each entry identifies the source build and slots. New uploads include target version and Git revision when available. Older images may show unknown labels. A queued trial stays pending until confirmation, cancellation or a return to the original slot. An unconfirmed trial can mean a skipped image, reset or power loss. The selector cannot distinguish all causes. History is best effort. A power cut, storage failure or older firmware can leave a missing or stale entry. Boot selection never depends on the log.

For read-only Linux access after first boot, see [LFS.TXT](LFS.TXT) on the FAT32 partition or in the release ZIP. Existing cards can use the instructions without reflashing.

### Trial boot and rollback

The Pi starts `loader.bin` from FAT32. This selector verifies a kernel and transfers control to it. It contains no keyboard application. A new card starts with the firmware in `kernel_a.img` and the other two files empty. There is no separate recovery kernel.

The current and previous kernels both live on the **FAT32 boot partition**. A third file provides space for the next update while protecting both retained images against a failed copy. All three files rotate through these roles. `version` shows which file is running, confirmed, previous and next. The first update tries B, leaving A available for rollback. A later update can reuse A. Cancel or try a pending trial before uploading another image.

The receiver copies CRC-checked subpackets into a single RAM buffer sized to the declared kernel length. After the transfer finishes, it verifies the length, Pi Zero header, entry point and digest in RAM. It writes the verified image to the spare FAT32 slot and compares every byte on read-back before publishing the next boot choice. An incomplete transfer must be sent again. LittleFS still holds boot metadata and history. Startup cleans up leftover `/tmp/upload.img` files from earlier firmware.

Each FAT file reserves 16 MiB. The kernel starts at byte zero, its header records the actual length, and the final sector identifies the slot. The selector follows FAT cluster chains and verifies the kernel on each boot. Installation writes only the spare file's data sectors, leaving FAT tables, directory entries and the selector untouched. Use the standalone update file for ZMODEM.

- **Trial boot.** The selector clears the one-shot request before starting the trial. A bad image is skipped. A hang or reset before confirmation returns to the confirmed kernel. The same rules apply to `rollback`.
- **Later boots.** When a previous kernel exists, the selector records the startup attempt in LittleFS. A damaged current image or a reset before confirmation makes the previous kernel active. The failed slot is retired from automatic selection to avoid a reset loop.
- **Confirmation.** Protected boots arm a 15-second BCM2835 watchdog. The application must load settings and sustain three seconds of healthy USB operation following an acknowledged keyboard report. Keep the Pi connected to a USB host. Power loss during confirmation also triggers fallback.
- **No usable alternate.** Before the first update only A has firmware. An unreadable boot record or a failure to load either usable kernel produces one long green ACT flash followed by six short flashes. Check the SD card and restore boot files from a known good package.

Settings are shared across switches. The Pi keeps polling the keyboard during SD transfers and image hashing. Hardware latency during uploads still needs measurement.

## Read the USB serial log

The Pi exposes a [CDC ACM serial port](https://docs.kernel.org/usb/acm.html) next to the keyboard. It uses the same USB data cable and leaves GPIO14 and GPIO15 available for switches. Outside setup and uploads the port sends one JSON event per line. Type `setup` and press Enter for interactive prompts. Prompts pause the log stream and work with `log_level=off`.

Open the port in a serial terminal that asserts DTR. The initial setting is 115200 baud, 8N1. The virtual baud rate has no effect on USB throughput. On Linux, select the new `/dev/ttyACM*` device. On macOS look for `/dev/cu.usbmodem*`, and on Windows select the new COM port. For example, with [pySerial](https://pyserial.readthedocs.io/en/latest/tools.html) installed on Linux, run

```sh
python3 -m serial.tools.miniterm /dev/ttyACM0 115200
```

The default level is `info`. Add `log_level=debug` to the **same line** in `cmdline.txt` for pin mapping and USB setup details. Use `trace` for switch changes and HID transfers during play. Use `off` to silence the serial log. Reboot after edits. For example, to identify switches during setup, use

```text
mamebox=probe log_level=debug
```

The keyboard works with the port closed. The Pi holds up to 128 events, including startup messages, and drops new events when the queue is full. At `warn` or more verbose levels, an overflow warning reports the dropped count when space returns.

**Keyboard traffic has priority outside ZMODEM uploads.** During an active upload, the receiver processes up to one USB packet per poll (512 bytes at high speed, 64 at full speed), stopping for protocol events and replies. The Pi scans the switches before servicing USB, including between formatting a log line and submitting its first packet. Outside uploads it defers new serial traffic until a keyboard report completes or one requested HID poll interval has elapsed (125 µs at high speed, 1 ms at full speed). A newer key change queued behind that report keeps serial traffic paused until the keyboard catches up. Sustained input can delay or drop logs. USB control requests and completions still run, and the Pi never waits on the terminal.

Each pass submits at most one short serial IN packet of up to 63 bytes. The [USB host schedules bulk log transfers](https://learn.microsoft.com/en-us/windows-hardware/drivers/usbcon/usb-bulk-and-interrupt-transfer) using bandwidth left after periodic transfers such as keyboard interrupts. The firmware leaves packets already in flight intact.

To test on hardware, open the port at `trace`, pause the reader, and repeat the simultaneous key test above. Check that releases still reach the host. Resume the reader to check for queued events. A fresh mapping downloaded from `setup.html` restores the default log level.

### Troubleshooting

Each MAMEbox fault code starts with **one second of steady green**, then half a second of darkness. **Count only the short flashes** that follow. After a longer dark pause, the whole sequence repeats. For example, one long light followed by three short flashes means the USB power request failed. The Pi's own boot firmware can flash the LED before MAMEbox starts.

| ACT light after boot | Check |
| --- | --- |
| Off | Check boot files, cable, port and host enumeration. |
| Long + 2 short | Missing or invalid mapping. Run `setup` on the serial port, or restore `mamebox=probe` in cmdline.txt. |
| Long + 3 short | VideoCore USB power request failed. Check power and the matched boot files. |
| Long + 4 short | DWC2 reset, mode switch or FIFO initialization timed out. |
| Long + 5 short | USB control or keyboard DMA error. Power cycle and record the host USB log. |
| Long + 6 short | The selector could not start a kernel. Check the SD card, boot record and kernel files. |
| Steady, no response | Confirm probe versus play mode. Reboot with all contacts open, then check wiring and polarity. |

## Development

The layout and checks are adapted from [SourceForgery/template-golang](https://github.com/SourceForgery/template-golang/tree/d0b75d97085c49af7045779889f4f147448ea839). The bare-metal entry point replaces its OS CLI, signal handling and tracing. The module path is `github.com/tobias-/mamebox-control`.

Use Go 1.27.5, Make and Git. The first build downloads and compiles the matching TamaGo toolchain. To reuse an installed TamaGo compiler, pass `TAMAGO=/path/to/tamago-go/bin/go` to Make. The Pi Zero uses GOARM=5 for [software floating point on ARMv6](https://pkg.go.dev/github.com/usbarmory/tamago/board/raspberrypi). The ARM assembly covers MMIO, ARMv6 paging and the image handoff. The handoff copies a short loop to 0x4000, disables caches and the MMU, copies the checked image to 0x8000 and jumps to its entry stub.

```sh
make build
make tools
export PATH="$(go env GOPATH)/bin:$PATH"
make check
make release
(cd dist && sha256sum -c SHA256SUMS)
```

`make build` produces the linked ELF and firmware under `build/`. For `make release` on Linux, install Bash, curl, zip, unzip, gzip, sha256sum, sfdisk, dosfstools and mtools. On Debian or Ubuntu, `sudo apt install fdisk dosfstools mtools` adds the SD image tools. Packaging checks the [pinned Raspberry Pi boot files](https://github.com/raspberrypi/firmware/tree/5ae53961ff9a22870b45df22d8461469aedc939f/boot) by SHA-256, checks the FAT volume and tests the image on a simulated card through first boot, save, reboot and a trial in each FAT kernel slot.

- `dist/mamebox-control_dev_kernel.img` is the standalone ZMODEM update.
- `dist/mamebox-control_dev_pizero.img.gz` contains the flashable image for a new card.
- `dist/mamebox-control_dev_pizero.zip` contains individual boot files, the initial A image, blank B and C slots, a blank legacy settings file and the offline setup page.

### Source layout and tests

- `cmd/selector` starts the selected kernel. `cmd/mamebox` enters the keyboard firmware. `cmd/mkimage` flattens ELF load segments, clears BSS and adds a jump at 0x8000. Runtime vectors start at 0x100000 and text at 0x110000.
- `internal/firmware` contains the Go board hooks, [VideoCore mailbox](https://github.com/raspberrypi/firmware/wiki/Mailbox-property-interface), GPIO and USB drivers. The ARM image polls hardware registers directly. Host tests use a register model to exercise USB control, interrupt and bulk transfers.
- Install `lrzsz` to run the real `sz` transfer tests. CI runs both ZMODEM handshakes against simulated USB DMA.
- `go test ./...` covers all 16,384 two-button states and 65,536 three-button states, pull-ups, bounce, timer wrap, USB enumeration, reconnect, endpoint backpressure and image layout. The simulator cannot verify the PHY or actual switch wiring. The [test USB ID 1209:0001](https://pid.codes/1209/0001/) is for personal development. Obtain an appropriate ID before distributing hardware.

### Logging

The Pi queues the fields used by the firmware’s Zerolog calls in fixed storage. Formatting happens after the keyboard has been serviced. The ACT light still reports faults that prevent USB startup. The host simulator and `mkimage` use `zerolog.Nop()` by default. Set `MAMEBOX_LOG` to enable JSON diagnostics on stderr for these tools. Build errors remain visible with host logging off.

```sh
MAMEBOX_LOG=info make build
MAMEBOX_LOG=debug go test -count=1 -v -run TestEnumerationAndRollover ./internal/firmware
MAMEBOX_LOG=trace go test -count=1 -v -run TestIndependentDebounceAndTimerWrap ./internal/firmware
```

| Level | Events |
| --- | --- |
| `error` | Invalid wiring, controller failures and image build errors |
| `warn` | Recoverable USB timeouts and retries |
| `info` | GPIO readiness, USB configuration and completed images |
| `debug` | Pin assignments, probe results, USB setup requests and ELF details |
| `trace` | Accepted switch changes, HID transfers and ELF segments |

On the host, use focused tests at `trace`. The exhaustive rollover tests generate thousands of switch transitions. Idle polling produces no events. Set `MAMEBOX_LOG=off` or unset it to disable diagnostics.
