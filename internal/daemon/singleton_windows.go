//go:build windows

package daemon

import (
	"syscall"
	"unsafe"
)

const processQueryLimitedInformation = 0x1000

var (
	modKernel32          = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess      = modKernel32.NewProc("OpenProcess")
	procCloseHandle      = modKernel32.NewProc("CloseHandle")
	procGetExitCodeProcess = modKernel32.NewProc("GetExitCodeProcess")
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(
		uintptr(processQueryLimitedInformation),
		0,
		uintptr(uint32(pid)),
	)
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)

	var code uint32
	r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if r == 0 {
		return false
	}
	const stillActive = 259 // STILL_ACTIVE
	return code == stillActive
}
