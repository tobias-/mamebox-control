package firmware

import (
	"strconv"
	"strings"
)

// The Pi implements the firmware's subset of the Zerolog API. Save only
// references to constant strings and scalar values on the input path.
// The USB service formats one event at a time after servicing the keyboard.
type logLevel byte

const (
	logOff logLevel = iota
	logError
	logWarn
	logInfo
	logDebug
	logTrace
)

var levelNames = [...]string{"off", "error", "warn", "info", "debug", "trace"}

type serialLogger struct {
	level       logLevel
	queue       [128]logRecord
	head, count int
	dropped     uint32
}

type logRecord struct {
	level   logLevel
	message string
	fields  [5]logField // the largest event is a USB setup packet
	n       int
}

type logField struct {
	key     string
	value   int64
	boolean bool
}

func (l *serialLogger) configure(cmdline string) {
	l.level = logInfo
	for field := range strings.FieldsSeq(cmdline) {
		name, found := strings.CutPrefix(field, "log_level=")
		if !found {
			continue
		}
		for level, label := range levelNames {
			if name == label {
				l.level = logLevel(level)
				return
			}
		}
		l.Warn().Msg("Invalid log_level, using info")
		return
	}
}

func (l *serialLogger) event(level logLevel) *logRecord {
	if level > l.level {
		return nil
	}
	if l.count == len(l.queue) {
		l.dropped++
		return nil
	}
	r := &l.queue[(l.head+l.count)%len(l.queue)]
	r.level, r.n = level, 0
	l.count++
	return r
}

func (l *serialLogger) Trace() *logRecord { return l.event(logTrace) }
func (l *serialLogger) Debug() *logRecord { return l.event(logDebug) }
func (l *serialLogger) Info() *logRecord  { return l.event(logInfo) }
func (l *serialLogger) Warn() *logRecord  { return l.event(logWarn) }
func (l *serialLogger) Error() *logRecord { return l.event(logError) }

func (r *logRecord) add(k string, v int64, boolean bool) *logRecord {
	if r != nil && r.n < len(r.fields) {
		r.fields[r.n] = logField{k, v, boolean}
		r.n++
	}
	return r
}

func (r *logRecord) Int(k string, v int) *logRecord       { return r.add(k, int64(v), false) }
func (r *logRecord) Uint8(k string, v uint8) *logRecord   { return r.add(k, int64(v), false) }
func (r *logRecord) Uint16(k string, v uint16) *logRecord { return r.add(k, int64(v), false) }
func (r *logRecord) Uint32(k string, v uint32) *logRecord { return r.add(k, int64(v), false) }

func (r *logRecord) Bool(k string, v bool) *logRecord {
	if v {
		return r.add(k, 1, true)
	}
	return r.add(k, 0, true)
}

func (r *logRecord) Msg(msg string) {
	if r != nil {
		r.message = msg
	}
}

// All keys and messages are firmware literals. Reserve space before each
// append so even an oversized future event cannot grow the buffer.
func (r *logRecord) encode(buf *[256]byte) int {
	b := append(buf[:0], `{"level":"`...)
	b = append(b, levelNames[r.level]...)
	b = append(b, '"')
	for _, f := range r.fields[:r.n] {
		if len(b)+len(f.key)+40 > cap(b) {
			return 0
		}
		b = append(b, ',', '"')
		b = append(b, f.key...)
		b = append(b, '"', ':')
		if f.boolean {
			b = strconv.AppendBool(b, f.value != 0)
		} else {
			b = strconv.AppendInt(b, f.value, 10)
		}
	}
	const suffix = "\"}\r\n"
	b = append(b, `,"message":"`...)
	for i := 0; i < len(r.message); i++ {
		if len(b)+1+len(suffix) > cap(b) {
			return 0
		}
		c := r.message[i]
		switch c {
		case '"', '\\':
			if len(b)+2+len(suffix) > cap(b) {
				return 0
			}
			b = append(b, '\\')
		case '\n', '\r', '\t':
			c = ' '
		}
		b = append(b, c)
	}
	b = append(b, suffix...)
	return len(b)
}

func (l *serialLogger) pop() {
	l.head = (l.head + 1) % len(l.queue)
	l.count--
	// Leave room for a real event too. Otherwise a sustained overload can
	// replace every delivered record with another overflow warning.
	if l.dropped != 0 && l.count <= len(l.queue)-2 {
		l.Warn().Uint32("dropped", l.dropped).Msg("Serial log queue overflow")
		l.dropped = 0
	}
}
