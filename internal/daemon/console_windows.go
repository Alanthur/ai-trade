//go:build windows

package daemon

import (
	"sync"
	"syscall"
	"time"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procSetConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
	consoleCloseOnce          sync.Once
)

const (
	ctrlCEvent        = 0
	ctrlBreakEvent    = 1
	ctrlCloseEvent    = 2
	ctrlLogoffEvent   = 5
	ctrlShutdownEvent = 6
)

// RegisterConsoleClose cancels the root context when the Windows console is
// closed (or logoff/shutdown). Ctrl+C / Ctrl+Break already map to os.Interrupt
// via the Go runtime; this covers CTRL_CLOSE_EVENT where feasible.
//
// The handler returns 1 (handled) and blocks briefly so the process is not
// torn down before graceful shutdown starts. The OS still force-kills after
// its own grace window if we do not exit in time.
func RegisterConsoleClose(cancel func()) {
	if cancel == nil {
		return
	}
	consoleCloseOnce.Do(func() {
		handler := syscall.NewCallback(func(ctrlType uint32) uintptr {
			switch ctrlType {
			case ctrlCloseEvent, ctrlLogoffEvent, ctrlShutdownEvent:
				cancel()
				// Give Run a moment to observe cancel before default teardown.
				time.Sleep(ShutdownTimeout)
				return 1
			case ctrlCEvent, ctrlBreakEvent:
				// Let Go's runtime signal.NotifyContext handle Interrupt.
				return 0
			default:
				return 0
			}
		})
		_, _, _ = procSetConsoleCtrlHandler.Call(handler, 1)
	})
}
