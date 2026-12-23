//go:build linux

package harness

import (
	"os"
	"syscall"
	"unsafe"
)

// IsTerminal reports whether f is an interactive terminal on Linux.
func IsTerminal(f *os.File) bool {
	var state syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&state)))
	return errno == 0
}
