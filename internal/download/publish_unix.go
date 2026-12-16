//go:build !windows

package download

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func publishNewFallback(root *os.Root, stage, target string) error {
	err := root.Link(stage, target)
	if err == nil {
		_ = root.Remove(stage)
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return err
	}
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EXDEV) {
		// Caller holds publishMu; confirm target does not exist before falling back to
		// Rename on filesystems without RENAME_EXCL/RENAME_NOREPLACE or hard-link support
		// (e.g., exFAT/FAT/SMB).
		if _, statErr := root.Lstat(target); statErr == nil {
			return os.ErrExist
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		return root.Rename(stage, target)
	}
	return err
}
