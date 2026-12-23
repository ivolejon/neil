//go:build darwin

package harness

import (
	"os"
	"syscall"
	"unsafe"
)

func ioctlTermios(fd uintptr, request uintptr, state *syscall.Termios) syscall.Errno {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(unsafe.Pointer(state)))
	return errno
}

// IsTerminal reports whether f is an interactive terminal on macOS.
func IsTerminal(f *os.File) bool {
	var state syscall.Termios
	return ioctlTermios(f.Fd(), uintptr(syscall.TIOCGETA), &state) == 0
}

func makeRaw(f *os.File) (func(), error) {
	var old syscall.Termios
	if errno := ioctlTermios(f.Fd(), uintptr(syscall.TIOCGETA), &old); errno != 0 {
		return nil, errno
	}
	raw := old
	raw.Iflag &^= syscall.ICRNL | syscall.IXON
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG | syscall.IEXTEN
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if errno := ioctlTermios(f.Fd(), uintptr(syscall.TIOCSETA), &raw); errno != 0 {
		return nil, errno
	}
	return func() { _ = ioctlTermios(f.Fd(), uintptr(syscall.TIOCSETA), &old) }, nil
}
