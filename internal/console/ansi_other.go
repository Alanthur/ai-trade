//go:build !windows

package console

import "os"

func enableANSIPlatform() bool {
	// POSIX: color when stderr looks like a terminal.
	fi, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}
