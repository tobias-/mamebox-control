//go:build tamago

package firmware

// A single core produces log events and services both USB functions.
var log = serialLogger{level: logInfo}
