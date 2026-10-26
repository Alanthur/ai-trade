// Package console prints human-facing terminal lines (trade fills) with
// optional ANSI color. Prefer this over slog attrs when the whole message
// must be bold/colored (e.g. A-share style PnL).
package console

import (
	"fmt"
	"io"
	"os"
	"sync"
)

const (
	ansiReset     = "\033[0m"
	ansiBold      = "\033[1m"
	ansiBoldWhite = "\033[1;37m"
	ansiBoldRed   = "\033[1;31m" // A-share: 挣钱
	ansiBoldGreen = "\033[1;32m" // A-share: 亏损
)

var (
	colorMu      sync.Mutex
	colorEnabled bool
	colorTried   bool
)

// EnableANSI turns on Windows Virtual Terminal Processing when stdout/stderr
// are consoles. Safe to call multiple times. No-op / false when not a TTY.
func EnableANSI() bool {
	colorMu.Lock()
	defer colorMu.Unlock()
	if colorTried {
		return colorEnabled
	}
	colorTried = true
	colorEnabled = enableANSIPlatform()
	return colorEnabled
}

// ColorEnabled reports whether ANSI escapes will be emitted.
func ColorEnabled() bool {
	colorMu.Lock()
	defer colorMu.Unlock()
	if !colorTried {
		colorEnabled = enableANSIPlatform()
		colorTried = true
	}
	return colorEnabled
}

// SetColorEnabled forces color on/off (tests).
func SetColorEnabled(on bool) {
	colorMu.Lock()
	defer colorMu.Unlock()
	colorTried = true
	colorEnabled = on
}

func wrap(code, s string) string {
	if !ColorEnabled() {
		return s
	}
	return code + s + ansiReset
}

// Bold styles text bold (bright white when color is on).
func Bold(s string) string { return wrap(ansiBoldWhite, s) }

// BoldRed is A-share profit style.
func BoldRed(s string) string { return wrap(ansiBoldRed, s) }

// BoldGreen is A-share loss style.
func BoldGreen(s string) string { return wrap(ansiBoldGreen, s) }

// Fprintln writes a line to w (default stderr).
func Fprintln(w io.Writer, s string) {
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintln(w, s)
}
