//go:build windows

package tui

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode             = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
)

const enableVirtualTerminalProcessing = 0x0004

// enableANSI turns on escape code support in the Windows console
// (Windows 10 and newer). It returns false when that is not possible.
func enableANSI(f *os.File) bool {
	var mode uint32
	if r, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&mode))); r == 0 {
		return false
	}
	if mode&enableVirtualTerminalProcessing != 0 {
		return true
	}
	r, _, _ := procSetConsoleMode.Call(f.Fd(), uintptr(mode|enableVirtualTerminalProcessing))
	return r != 0
}

// termSize returns the console window's columns and rows, or 0, 0 if unknown.
func termSize(f *os.File) (cols, rows int) {
	var info struct {
		Size, CursorPosition     struct{ X, Y int16 }
		Attributes               uint16
		Left, Top, Right, Bottom int16
		MaximumWindowSize        struct{ X, Y int16 }
	}
	if r, _, _ := procGetConsoleScreenBufferInfo.Call(f.Fd(), uintptr(unsafe.Pointer(&info))); r == 0 {
		return 0, 0
	}
	return int(info.Right-info.Left) + 1, int(info.Bottom-info.Top) + 1
}
