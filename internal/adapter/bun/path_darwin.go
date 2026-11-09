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
	defer unix.Close(fd)
	var buf [unix.PathMax]byte
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(buf[:]), nil
}
