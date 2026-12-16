package download

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func publishNew(root *os.Root, stage, target string) error {
	parent, err := root.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	fd := int(parent.Fd())
	err = unix.RenameatxNp(fd, filepath.Base(stage), fd, filepath.Base(target), unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return publishNewFallback(root, stage, target)
	}
	return err
}
