package firmware

import (
	"strconv"
	"strings"
	"testing"

	"github.com/tobias-/mamebox-control/internal/firmwareimage"
)

func TestUpgradeHistory(t *testing.T) {
	card := newUpdateCard()
	p, _ := bootTest(t, card)
	img := testImage(4)
	firmwareimage.SetBuild(img, "v1.2.3", "abcdef0")
	firmwareimage.Seal(img)
	stage(t, &p.boot, img)
	if got := p.boot.history(); !strings.Contains(got, "target=v1.2.3@abcdef0 pending") {
		t.Fatal(got)
	}
	p, _ = bootTest(t, card)
	confirmTest(t, &p)
	p.boot.queue(slotA)
	p.boot.queue(noSlot)
	stage(t, &p.boot, testImage(5))
	if bootImage(card) == nil {
		t.Fatal("expected trial")
	}
	p, _ = bootTest(t, card)
	got := p.boot.history()
	for _, want := range []string{"confirmed", "rollback", "cancelled", "unconfirmed (", "kernel_a.img->kernel_b.img"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestHistoryLimitAndCommand(t *testing.T) {
	card := newUpdateCard()
	p, _ := bootTest(t, card)
	for i := range 18 {
		p.boot.attempt(slotB, "upload", "failure-"+strconv.Itoa(i))
	}
	p, _ = bootTest(t, card)
	d := &controller{}
	for _, c := range []byte("history\r") {
		d.serial.feed(c)
	}
	p.scan(d, 1)
	rows := strings.Split(strings.TrimSuffix(d.serial.reply, "\r\n"), "\r\n")
	if len(rows) != 16 || !strings.HasSuffix(rows[0], "failure-17") || !strings.HasSuffix(rows[15], "failure-2") {
		t.Fatal(rows)
	}
}
