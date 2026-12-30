//go:build tamago

package firmware

// Keep the Pi's logging calls inlineable and independent of the host's
// Zerolog dependencies. Use only side-effect-free arguments at call sites:
// even a no-op logger would still evaluate an MMIO read.
var log nopLogger

// nopLogger implements the subset of Zerolog's fluent API used by the firmware.
type nopLogger struct{}

func (nopLogger) Trace() nopLogger                { return nopLogger{} }
func (nopLogger) Debug() nopLogger                { return nopLogger{} }
func (nopLogger) Info() nopLogger                 { return nopLogger{} }
func (nopLogger) Warn() nopLogger                 { return nopLogger{} }
func (nopLogger) Error() nopLogger                { return nopLogger{} }
func (nopLogger) Bool(string, bool) nopLogger     { return nopLogger{} }
func (nopLogger) Int(string, int) nopLogger       { return nopLogger{} }
func (nopLogger) Uint8(string, uint8) nopLogger   { return nopLogger{} }
func (nopLogger) Uint16(string, uint16) nopLogger { return nopLogger{} }
func (nopLogger) Uint32(string, uint32) nopLogger { return nopLogger{} }
func (nopLogger) Msg(string)                      {}
