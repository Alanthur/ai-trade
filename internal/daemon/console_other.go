//go:build !windows

package daemon

// RegisterConsoleClose is a no-op off Windows (SIGINT/SIGTERM via NotifyContext).
func RegisterConsoleClose(cancel func()) {}
