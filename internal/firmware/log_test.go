package firmware

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/rs/zerolog"
)

func useLogger(t *testing.T, logger zerolog.Logger) {
	t.Helper()
	prev := log
	log = logger
	t.Cleanup(func() { log = prev })
}

func TestDiagnostics(t *testing.T) {
	var out bytes.Buffer
	useLogger(t, zerolog.New(&out).Level(zerolog.TraceLevel))
	type event struct {
		Level, Message string
		Changed        uint32
	}
	expect := func(level string) event {
		t.Helper()
		var e event
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatalf("missing %s event: %v", level, err)
		}
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("expected a %s event: %v", level, err)
		}
		if e.Level != level || e.Message == "" {
			t.Fatalf("got %+v, want %s", e, level)
		}
		return e
	}

	registers = map[uint32]uint32{}
	w, ok := parseWiring("mamebox=probe")
	if !ok {
		t.Fatal("invalid probe fixture")
	}
	expect("debug")
	setupGPIO(&w)
	expect("info")
	expect("debug")

	var d controller
	var s scanner
	// A held switch should produce only one transition across repeated scans.
	for now := uint32(0); now < 3000; now++ {
		s.sample(&w, w.mask&^(1<<14), now)
		d.poll(now)
	}

	if change := expect("trace"); change.Changed != 1<<14 || out.Len() != 0 {
		t.Fatalf("expected a single GPIO14 change, got %+v and %q", change, out.String())
	}

	d.control(setup{0, 9, 1, 0, 0})
	expect("info")
	d.poll(micros())
	expect("trace")
	d.event(in1, 1<<3) // recoverable timeout, resubmit
	expect("warn")
	expect("trace")
	d.event(in1, complete)
	expect("trace")
	if d.busy || d.pending {
		t.Fatal("HID retry did not complete")
	}
	if _, ok := parseWiring("mamebox=invalid secret=private"); ok {
		t.Fatal("accepted invalid mapping")
	}
	if bytes.Contains(out.Bytes(), []byte("private")) {
		t.Fatal("logged raw command line")
	}
	expect("error")
}
