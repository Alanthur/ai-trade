//go:build windows

package console

import (
	"syscall"
	"unsafe"
)

const (
	stdOutputHandle                 = uint32(0xFFFFFFF5) // -11
	stdErrorHandle                  = uint32(0xFFFFFFF4) // -12
	enableVirtualTerminalProcessing = 0x0004
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetStdHandle   = kernel32.NewProc("GetStdHandle")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

func enableANSIPlatform() bool {
	okErr := enableVTOnHandle(stdErrorHandle)
	okOut := enableVTOnHandle(stdOutputHandle)
	return okErr || okOut
}

func enableVTOnHandle(stdHandle uint32) bool {
	h, _, _ := procGetStdHandle.Call(uintptr(stdHandle))
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return false
	}
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(h, uintptr(unsafe.Pointer(&mode)))
	if r == 0 {
		// Not a console (pipe/file) — skip ANSI.
		return false
	}
	mode |= enableVirtualTerminalProcessing
	r, _, _ = procSetConsoleMode.Call(h, uintptr(mode))
	return r != 0
}
