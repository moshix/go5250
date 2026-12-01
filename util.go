// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"io"
)

// Debug enables library tracing when set to an io.Writer. Every record sent
// and received is dumped in hex, plus a few notes about negotiation and
// parsing decisions. Leave it nil (the default) in production.
//
// Debug is read without locking, so set it once at program start.
var Debug io.Writer

// tracing reports whether Debug output is enabled. Callers use it to skip
// formatting work when nobody is listening.
func tracing() bool { return Debug != nil }

// debug writes one trace line to Debug if tracing is enabled.
func debug(msg string) {
	w := Debug
	if w == nil {
		return
	}
	io.WriteString(w, "dbg: "+msg+"\n")
}
