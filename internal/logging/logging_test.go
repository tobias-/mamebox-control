package logging

import (
	"bytes"
	"testing"

	"github.com/rs/zerolog"
)

func TestHostLevels(t *testing.T) {
	for _, tt := range []struct {
		name string
		want zerolog.Level
	}{
		{"", zerolog.Disabled},
		{"off", zerolog.Disabled},
		{"error", zerolog.ErrorLevel},
		{"warn", zerolog.WarnLevel},
		{"info", zerolog.InfoLevel},
		{"debug", zerolog.DebugLevel},
		{"trace", zerolog.TraceLevel},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAMEBOX_LOG", tt.name)
			var out bytes.Buffer
			log := New(&out)
			for level := zerolog.TraceLevel; level <= zerolog.ErrorLevel; level++ {
				event := log.WithLevel(level)
				if event.Enabled() != (level >= tt.want) {
					t.Fatalf("unexpected filtering for %s", level)
				}
				event.Msg("test")
			}
			if tt.want == zerolog.Disabled && out.Len() != 0 {
				t.Fatalf("unexpected output %q", out.String())
			}
		})
	}
}

func TestInvalidLevel(t *testing.T) {
	t.Setenv("MAMEBOX_LOG", "typo")
	var out bytes.Buffer
	log := New(&out)
	log.Error().Msg("subsequent event")
	if log.GetLevel() != zerolog.Disabled || !bytes.Contains(out.Bytes(), []byte(`"level":"warn"`)) ||
		bytes.Count(out.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("expected a single warning, got %q", out.String())
	}
}
