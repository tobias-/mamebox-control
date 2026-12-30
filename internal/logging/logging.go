// Package logging configures host diagnostics for the simulator and mkimage.
package logging

import (
	"io"
	"os"

	"github.com/rs/zerolog"
)

// New enables structured host logging only when MAMEBOX_LOG sets a level.
func New(out io.Writer) zerolog.Logger {
	name := os.Getenv("MAMEBOX_LOG")
	if name == "" || name == "off" {
		return zerolog.Nop()
	}
	level, err := zerolog.ParseLevel(name)
	log := zerolog.New(out)
	if err != nil || level < zerolog.TraceLevel || level > zerolog.ErrorLevel {
		log.Warn().Msg("Invalid MAMEBOX_LOG, expected off, error, warn, info, debug or trace. Logging disabled")
		return zerolog.Nop()
	}
	return log.Level(level)
}
