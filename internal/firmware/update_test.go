package firmware

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soypat/lfs"
	"github.com/tobias-/mamebox-control/internal/firmwareimage"
)

func testImage(id byte) []byte {
	img := make([]byte, firmwareimage.MinSize+1024)
	le.PutUint32(img, 0xe51ff004)
	le.PutUint32(img[4:], 0x110000)
	for i := range 1024 {
		img[len(img)-1-i] = byte(i) + id
	}
	firmwareimage.Seal(img)
	return img
}

func onCard(t *testing.T, card blockDevice) panel {
	t.Helper()
	p := bootPanel("mamebox=probe", card)
	if p.storageError != "" {
		t.Fatal(p.storageError)
	}
	return p
}

func bootTest(t *testing.T, card blockDevice) (panel, []byte) {
	t.Helper()
	p, img := startBoot(t, card)
	if p.boot.starting {
		confirmTest(t, &p)
	}
	return p, img
}

func startBoot(t *testing.T, card blockDevice) (panel, []byte) {
	t.Helper()
	img := bootImage(card)
	if img == nil {
		t.Fatal("boot selector did not find a valid kernel")
	}
	handoff := le.Uint32(img[firmwareimage.Handoff:])
	le.PutUint32(img[firmwareimage.Handoff:], 0)
	if !firmwareimage.Valid(img, nil) {
		t.Fatal("invalid handoff")
	}
	p := onCard(t, card)
	p.boot.attach(p.settings.(*volume), handoff)
	if p.boot.vol == nil {
		t.Fatal("application rejected handoff")
	}
	return p, img
}

// Run the real sender through simulated EP3 DMA, including packet splits,
// OUT backpressure and the same foreground loop as the Pi.
func sendFirmware(t *testing.T, p *panel, path string, prompt bool, checkStorage func()) {
	t.Helper()
	sz, err := exec.LookPath("sz")
	if err != nil {
		t.Skip("install lrzsz for interoperability tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	args := []string{"-bq", path}
	speed := uint32(0)
	if prompt {
		args = append([]string{"-o"}, args...)
		speed = 2
	}
	cmd := exec.CommandContext(ctx, sz, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	d := serialFixture(t, speed)
	p.w = testMap.wiring(0)
	registers[levels] = header
	d.setDTR(t, 1)
	d.event(in2, complete)
	s := &d.serial
	var messages strings.Builder
	var pressed, released bool
	resumed := false
	// Service USB while verifying the staged image, as on hardware.
	p.boot.vol.poll = func() {
		p.serviceIO(d, micros())
		if s.flight > 0 {
			if !s.sendingReply && s.z == nil && s.installing && p.boot.next == noSlot {
				resumed = true
			}
			messages.Write(dmaBytes(logAddr, s.flight))
			d.event(in3, complete)
		}
	}
	defer func() { p.boot.vol.poll = nil }()
	tick := func() {
		clock += 5
		registers[levels] = header
		if p.transfer != nil && p.transfer.image != nil && !pressed {
			registers[levels] &^= 1 << testMap[0]
			d.logs.Info().Msg("queued during upload")
		}
		d.poll(p.scan(d, clock))
		if p.transfer != nil {
			checkStorage()
		}
		if d.busy {
			if p.transfer != nil && p.transfer.image != nil {
				if d.current != (report{}) {
					pressed = true
				} else if pressed {
					released = true
				}
			}
			d.event(in1, complete)
		}
		if s.flight > 0 {
			if s.z != nil && !s.sendingReply {
				t.Fatal("log mixed into ZMODEM data")
			}
			response := dmaBytes(logAddr, s.flight)
			if bytes.HasPrefix(response, []byte("**")) {
				if _, err := in.Write(response); err != nil {
					t.Fatal(err)
				}
			} else {
				messages.Write(response)
			}
			d.event(in3, complete)
		}
	}
	sendBytes := func(b []byte) {
		for len(b) > 0 {
			packet := b[:min(len(b), int(d.bulkSize()))]
			for i := 0; i < len(packet); i += 4 {
				var word [4]byte
				copy(word[:], packet[i:])
				registers[commandAddr+uint32(i)] = le.Uint32(word[:])
			}
			registers[out3+epSize] = d.bulkSize() - uint32(len(packet))
			d.event(out3, complete)
			for i := 0; s.rearmOUT || i < 2; i++ {
				if i > 4096 {
					t.Fatal("OUT wedged")
				}
				tick()
			}
			tick()
			b = b[len(packet):]
		}
	}
	if prompt {
		sendBytes([]byte("upload\r\n"))
	}
	buf := make([]byte, 8192)
	for {
		n, err := out.Read(buf)
		sendBytes(buf[:n])
		if err != nil {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		t.Fatalf("%v %q", err, messages.String())
	}
	for range 10 {
		tick()
	}
	if p.boot.next == noSlot || p.boot.restarting || !strings.Contains(messages.String(), "next boot") {
		t.Fatalf("no selection or premature reboot: %q %+v", messages.String(), p.boot)
	}
	if !pressed || !released {
		t.Fatal("HID press or release missed during upload")
	}
	if !resumed || !strings.Contains(messages.String(), "queued during upload") {
		t.Fatalf("logs did not resume during installation: %q", messages.String())
	}
}

func TestUploadPreemptsLogs(t *testing.T) {
	for _, prefix := range []string{"upload\r", "**\x18B"} {
		for _, inFlight := range []bool{false, true} {
			d := serialFixture(t, 0)
			d.setDTR(t, 1)
			d.event(in2, complete)
			d.logs.Info().Msg(strings.Repeat("x", 140))
			d.poll(micros()) // formatted
			if inFlight {
				d.poll(micros())
				d.event(in3, complete) // second fragment in DMA
			}
			s := &d.serial
			if s.size == 0 || (s.flight > 0) != inFlight {
				t.Fatal("log fixture")
			}
			for _, b := range []byte(prefix[:len(prefix)-1]) {
				s.feed(b)
			}
			registers[commandAddr] = uint32(prefix[len(prefix)-1])
			registers[out3+epSize] = d.bulkSize() - 1
			d.event(out3, complete)
			if s.size != 0 || s.flight != 0 || read32(in3)&enable != 0 || d.logs.count != 1 {
				t.Fatal("stale log at upload detection")
			}
			for range 4 {
				d.poll(micros())
			}
			if s.restart != 0 || s.size != 0 || s.flight != 0 || (s.cmd != cmdUpload && s.z == nil) {
				t.Fatal("logs resumed during handshake or endpoint stalled")
			}
		}
	}
}

func TestDebounceAcrossStoragePoll(t *testing.T) {
	d := serialFixture(t, 0)
	p := panel{w: testMap.wiring(2500)}
	start := clock
	clock += 50
	registers[levels] = header &^ (1 << testMap[0])
	p.serviceIO(d, clock)
	registers[levels] = header // contact bounces before the outer scan resumes
	now := p.scan(d, start)
	if d.current == (report{}) || !d.prioritizeHID(now) {
		t.Fatal("resuming the scan skipped debounce or the HID priority interval")
	}
	p.scan(d, start+2550)
	if d.current != (report{}) {
		t.Fatal("switch stayed pressed past the debounce interval")
	}
}

func TestUploadBuffer(t *testing.T) {
	var u upload
	for _, size := range []uint32{0, firmwareimage.MinSize - 4, firmwareimage.MinSize + 1, firmwareimage.MaxSize + 4} {
		if u.begin(size) {
			t.Fatalf("accepted size %d", size)
		}
	}
	img := testImage(7)
	if u.add(img) || !u.begin(uint32(len(img))) || u.begin(uint32(len(img))) {
		t.Fatal("unexpected upload state")
	}
	chunk := bytes.Clone(img[:17])
	if !u.add(chunk) {
		t.Fatal("first subpacket rejected")
	}
	clear(chunk)
	if u.add(img) || !u.add(img[17:]) || u.add([]byte{1}) || !bytes.Equal(u.image, img) {
		t.Fatal("subpacket alias or buffer overflow")
	}
}

func TestSerialFirmware(t *testing.T) {
	for _, prompt := range []bool{false, true} {
		c := newUpdateCard()
		p, _ := bootTest(t, c)
		want := testImage(9)
		path := filepath.Join(t.TempDir(), "kernel.img")
		if err := os.WriteFile(path, want, 0600); err != nil {
			t.Fatal(err)
		}
		writes := len(c.writes)
		sendFirmware(t, &p, path, prompt, func() {
			if len(c.writes) != writes {
				t.Fatal("SD write during ZMODEM reception")
			}
		})
		if p.boot.running != slotA || p.boot.active != slotA {
			t.Fatal("live firmware changed")
		}
		var info lfs.FileInfo
		if p.boot.vol.fs.Stat(uploadTemp, &info) == nil {
			t.Fatal("stale upload")
		}
		q, got := bootTest(t, c)
		if !q.boot.trial || !bytes.Equal(got, want) {
			t.Fatal("trial did not start")
		}
	}
}

func stage(t *testing.T, m *bootManager, img []byte) string {
	t.Helper()
	return m.install(img)
}

func confirmTest(t *testing.T, p *panel) {
	t.Helper()
	d := &controller{}
	d.configuration = 1
	p.scan(d, 1)
	p.scan(d, 4000000)
	if !p.boot.confirming() {
		t.Fatal("unacknowledged keyboard confirmed boot")
	}
	d.hidOK = true
	p.scan(d, 4000001)
	p.scan(d, 7000001)
	if p.boot.confirming() || p.boot.active != p.boot.running {
		t.Fatal("healthy startup was not committed")
	}
}

func TestConfirmedBootFailure(t *testing.T) {
	for _, failure := range []string{"bad file", "before entry", "before HID"} {
		t.Run(failure, func(t *testing.T) {
			card := newUpdateCard()
			p, first := bootTest(t, card)
			stage(t, &p.boot, testImage(1))
			p, _ = bootTest(t, card)
			confirmTest(t, &p)
			p, _ = bootTest(t, card) // successful normal boot preserves previous
			if p.boot.active != slotB || p.boot.previous != slotA {
				t.Fatal("lost rollback choice")
			}
			switch failure {
			case "bad file":
				sectors := p.boot.vol.kernelSectors(slotB, false)
				card.sectors[sectors[3]][0] ^= 1
			case "before entry":
				img := bootImage(card)
				if img == nil || le.Uint32(img[firmwareimage.Handoff:])&watchdogFlag == 0 {
					t.Fatal("ordinary boot missing watchdog")
				}
			case "before HID":
				q, _ := startBoot(t, card)
				q.scan(&controller{}, 4000000)
				if !q.boot.starting || q.boot.trial {
					t.Fatal("cleared boot attempt early")
				}
			}
			for range 2 {
				q, got := bootTest(t, card)
				if !bytes.Equal(got, first) || q.boot.active != slotA || q.boot.previous != noSlot {
					t.Fatal("failed to stay on previous kernel")
				}
			}
		})
	}
}

func TestTrialRollback(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	a, b := testImage(1), testImage(2)
	if msg := stage(t, &p.boot, a); p.boot.next != slotB {
		t.Fatal(msg)
	}
	// Simulate a reset before the trial firmware has entered Go.
	if handed := bootImage(c); handed == nil {
		t.Fatal("trial not loaded")
	}
	p, got := bootTest(t, c)
	if !bytes.Equal(got, testImage(0)) || p.boot.active != slotA || p.boot.trial {
		t.Fatal("did not recover from failure before entry")
	}
	stage(t, &p.boot, a)
	p, _ = bootTest(t, c)
	confirmTest(t, &p)
	stage(t, &p.boot, b)
	p, got = bootTest(t, c)
	if !bytes.Equal(got, b) || !p.boot.trial {
		t.Fatal("second trial failed")
	}
	p, got = bootTest(t, c)
	if !bytes.Equal(got, a) || p.boot.trial {
		t.Fatal("failed trial did not return to first image")
	}
	stage(t, &p.boot, b)
	p, _ = bootTest(t, c)
	confirmTest(t, &p)
	p, got = bootTest(t, c)
	if !bytes.Equal(got, b) || p.boot.previous != slotB {
		t.Fatal("confirmation not durable")
	}
	d := &controller{}
	command := func(line string) string {
		for _, c := range []byte(line + "\r") {
			d.serial.feed(c)
		}
		p.scan(d, 100)
		return d.serial.reply
	}
	if msg := command("rollback"); p.boot.next != slotB || p.boot.restarting || p.boot.running != slotC {
		t.Fatal(msg)
	}
	if msg := command("version"); !strings.Contains(msg, "running=kernel_c.img") || !strings.Contains(msg, "next=kernel_b.img") {
		t.Fatal(msg)
	}
	command("cancel")
	if p.boot.next != noSlot {
		t.Fatal("cancel failed")
	}
	command("rollback")
	p, got = bootTest(t, c)
	if !p.boot.trial || !bytes.Equal(got, a) {
		t.Fatal("manual rollback did not try previous")
	}
	confirmTest(t, &p)
	command("rollback")
	p, got = bootTest(t, c)
	if !p.boot.trial || !bytes.Equal(got, b) {
		t.Fatal("could not return to second firmware")
	}
}

func TestRollbackToInitialBuild(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	stage(t, &p.boot, testImage(3))
	p, _ = bootTest(t, c)
	confirmTest(t, &p)
	s := serialPort{}
	s.cmd = cmdRollback
	p.updates(&s, 1)
	if p.boot.next != slotA || p.boot.running != slotB {
		t.Fatal(s.reply)
	}
	p, img := bootTest(t, c)
	if !bytes.Equal(img, testImage(0)) || !p.boot.trial || p.boot.running != slotA {
		t.Fatal("slotA trial missing")
	}
	confirmTest(t, &p)
	p, _ = bootTest(t, c)
	if p.boot.active != slotA || p.boot.previous != slotB {
		t.Fatal("slotA selection lost")
	}
}

func TestRejectInvalidAndInterruptedUpdate(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	bad := testImage(5)
	bad[len(bad)-1] ^= 1
	stage(t, &p.boot, bad)
	var info lfs.FileInfo
	if c.sectors[rootSector+slotCluster-1] != nil || p.boot.vol.fs.Stat(slotB.name(), &info) == nil || p.boot.next != noSlot {
		t.Fatal("invalid staging image reached a slot")
	}
	img := testImage(3)
	stage(t, &p.boot, img)
	p, _ = bootTest(t, c)
	confirmTest(t, &p)
	// Interrupt copying the next image before selection is changed.
	c.failAfter = len(c.writes) + 20
	p.boot.install(testImage(8))
	c.failAfter = -1
	p, got := bootTest(t, c)
	if !bytes.Equal(got, img) || p.boot.trial || p.boot.next != noSlot {
		t.Fatal("partial copy selected")
	}
	if p.boot.vol.fs.Stat(uploadTemp, &info) == nil {
		t.Fatal("orphaned temporary image")
	}
}

func TestAtomicSettings(t *testing.T) {
	first := testMap
	other := first
	other[0], other[1] = other[1], other[0]
	fresh := func() *sparseCard {
		c := newUpdateCard()
		p, _ := bootTest(t, c)
		if reason := saveMap(p.settings, first); reason != "" {
			t.Fatal(reason)
		}
		return c
	}
	c := fresh()
	p, _ := bootTest(t, c)
	before := len(c.writes)
	if reason := saveMap(p.settings, other); reason != "" {
		t.Fatal(reason)
	}
	for cut := range len(c.writes) - before {
		s := fresh()
		q, _ := bootTest(t, s)
		s.failAfter = len(s.writes) + cut
		saveMap(q.settings, other)
		s.failAfter = -1
		q, _ = bootTest(t, s)
		if q.w.pins != first && q.w.pins != other {
			t.Fatalf("lost settings at write %d", cut)
		}
		var info lfs.FileInfo
		if q.boot.vol.fs.Stat(settingsName, &info) != nil || info.Size() != 512 || q.boot.vol.fs.Stat(configTemp, &info) == nil {
			t.Fatalf("unexpected settings files after write %d", cut)
		}
	}
}

func TestUpgradeSettings(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	old := newCard()
	file, reason := legacySettings(old)
	if reason != "" || saveMap(file, testMap) != "" {
		t.Fatal("cannot make legacy settings")
	}
	future := addFutureSetting(old.sectors[nextSlot])
	var f lfs.File
	if err := p.boot.vol.fs.OpenFile(&f, settingsName, lfs.WriteOnly|lfs.Truncate); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(old.sectors[firstSlot][:], old.sectors[nextSlot][:]...)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	p, _ = bootTest(t, c)
	var cfg mapFile
	var info lfs.FileInfo
	if p.boot.vol.fs.Stat(settingsName, &info) != nil || info.Size() != 512 || cfg.load(p.settings) != "" || cfg.pins != testMap || !bytes.Equal(cfg.config.ProtoReflect().GetUnknown(), future) {
		t.Fatal("old config not migrated")
	}
}

func TestUploadCancellation(t *testing.T) {
	for _, how := range []string{"DTR", "timeout", "reset", "cancel"} {
		t.Run(how, func(t *testing.T) {
			c := newUpdateCard()
			p, _ := bootTest(t, c)
			d := serialFixture(t, 0)
			d.logs = nil
			d.setDTR(t, 1)
			s := &d.serial
			s.cmd = cmdUpload
			p.scan(d, clock)
			p.scan(d, clock)
			if p.transfer == nil || s.z == nil {
				t.Fatal("no session")
			}
			v := p.boot.vol
			if !p.transfer.begin(firmwareimage.MinSize) || !p.transfer.add([]byte("partial image")) {
				t.Fatal("cannot start partial upload")
			}
			switch how {
			case "DTR":
				d.setDTR(t, 0)
			case "timeout":
				clock += 60000001
			case "reset":
				d.reset()
			case "cancel":
				s.z.Feed(3)
			}
			p.scan(d, clock)
			var info lfs.FileInfo
			if p.transfer != nil || v.fs.Stat(uploadTemp, &info) == nil || p.boot.next != noSlot {
				t.Fatal("did not clean up cancelled transfer")
			}
		})
	}
}

func TestCleanOwnedTempFilesOnly(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	for _, path := range []string{bootTemp, configTemp, uploadTemp, "/tmp/unrelated"} {
		var f lfs.File
		if err := p.boot.vol.fs.OpenFile(&f, path, lfs.WriteOnly|lfs.Create); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	p, _ = bootTest(t, c)
	var info lfs.FileInfo
	for _, path := range []string{bootTemp, configTemp, uploadTemp} {
		if p.boot.vol.fs.Stat(path, &info) == nil {
			t.Fatal("left over " + path)
		}
	}
	if p.boot.vol.fs.Stat("/tmp/unrelated", &info) != nil {
		t.Fatal("removed unrelated file")
	}
}

func TestRecheckImageAtBoot(t *testing.T) {
	c := newUpdateCard()
	p, _ := bootTest(t, c)
	stage(t, &p.boot, testImage(1))
	sectors := p.boot.vol.kernelSectors(slotB, false)
	if len(sectors) < 9 {
		t.Fatal("missing FAT boot slot")
	}
	c.sectors[sectors[8]][0] ^= 1
	p, img := bootTest(t, c)
	if !bytes.Equal(img, testImage(0)) || p.boot.trial || p.boot.running != slotA || p.boot.next != noSlot {
		t.Fatal("ran damaged image")
	}
}
