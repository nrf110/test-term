package bun

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// canonicalPath resolves symlinks and the filesystem's actual spelling. Unlike
// EvalSymlinks, F_GETPATH also normalizes case on case-insensitive macOS volumes.
func canonicalPath(path string) (string, error) {
	fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = unix.Close(fd) }() // O_EVTONLY has no pending writes to report.
	var buf [unix.PathMax]byte
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0]))) //nolint:staticcheck // x/sys has no pointer-safe F_GETPATH wrapper.
	if errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(buf[:]), nil
}
