//go:build !windows

package download

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func isLockContention(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)
}

func verifyLockInode(file *os.File, path string) bool {
	openInfo, err := file.Stat()
	if err != nil {
		return false
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(openInfo, pathInfo)
}

// removeLockedFile unlinks the lock file while the flock is still held,
// preventing another process from creating/locking a new inode before removal.
func removeLockedFile(file *os.File, path string) {
	_ = os.Remove(path)
	_ = file.Close()
}
