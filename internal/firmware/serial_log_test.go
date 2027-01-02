package firmware

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func TestSerialLogLevels(t *testing.T) {
	for _, name := range []string{"off", "error", "warn", "info", "debug", "trace", ""} {
		var q serialLogger
		cmdline := "mamebox=probe"
		if name != "" {
			cmdline += " log_level=" + name
		}
		q.configure(cmdline)
		q.Trace().Msg("trace")
		q.Debug().Msg("debug")
		q.Info().Msg("info")
		q.Warn().Msg("warn")
		q.Error().Msg("error")
		want := map[string]int{"off": 0, "error": 1, "warn": 2, "info": 3, "debug": 4, "trace": 5, "": 3}[name]
		if q.count != want || q.dropped != 0 {
			t.Fatalf("level %s retained %d events, wanted %d", name, q.count, want)
		}
		for i := range q.count {
			if q.queue[i].level != logLevel(want-i) {
				t.Fatal("wrong severity order")
			}
		}
	}
	var q serialLogger
	q.configure("log_level=invalid")
	if q.level != logInfo || q.count != 1 || q.queue[0].level != logWarn {
		t.Fatal("bad log level should fall back to info with a warning")
	}
}

func TestSerialLogEncoding(t *testing.T) {
	const msg = `USB "test" \\ message`
	var host bytes.Buffer
	z := zerolog.New(&host)
	z.Info().Uint8("address", 42).Uint16("length", 512).Uint32("time", 0xffffffff).
		Int("delta", -12).Bool("active", true).Msg(msg)
	var q serialLogger
	q.configure("")
	q.Info().Uint8("address", 42).Uint16("length", 512).Uint32("time", 0xffffffff).
		Int("delta", -12).Bool("active", true).Msg(msg)
	var buf [256]byte
	n := q.queue[0].encode(&buf)
	want := strings.TrimSuffix(host.String(), "\n") + "\r\n"
	if string(buf[:n]) != want {
		t.Fatalf("serial %q, want %q", buf[:n], want)
	}
	q.pop()
	const empty = `{"level":"error","message":""}` + "\r\n"
	msgLimit := len(buf) - len(empty)
	q.Error().Msg(strings.Repeat("x", msgLimit))
	if n := q.queue[q.head].encode(&buf); n != len(buf) || !bytes.HasSuffix(buf[:n], []byte("\r\n")) {
		t.Fatalf("full log line did not fit with CRLF: %d bytes", n)
	}
	q.pop()
	// The final quote needs an extra byte for escaping.
	q.Error().Msg(strings.Repeat("x", msgLimit-1) + `"`)
	if q.queue[q.head].encode(&buf) != 0 {
		t.Fatal("oversized event produced a partial line")
	}
}

func TestSerialAllocations(t *testing.T) {
	useLogger(t, zerolog.Nop())
	d := serialFixture(t, 0)
	q := d.logs
	q.configure("log_level=trace")
	d.setDTR(t, 1)
	d.event(in2, complete)
	var i uint32
	if n := testing.AllocsPerRun(1000, func() {
		i++
		q.Trace().Uint32("at_us", i).Bool("pending", true).Msg("Submitted HID report")
		d.update(report{byte(i)})
		d.poll(i)
		d.event(in1, complete)
		d.poll(micros())
		d.event(in3, complete)
		d.event(in3, complete)
	}); n != 0 || q.count != 0 {
		t.Fatalf("streaming: %f allocations, %d queued", n, q.count)
	}
	for range len(q.queue) {
		q.Info().Msg("fill")
	}
	d.poll(i)
	d.poll(i)
	if n := testing.AllocsPerRun(1000, func() {
		i++
		q.Trace().Uint32("at_us", i).Msg("drop")
		d.poll(i)
	}); n != 0 || q.dropped == 0 {
		t.Fatalf("stalled: %f allocations, %d dropped", n, q.dropped)
	}
}
