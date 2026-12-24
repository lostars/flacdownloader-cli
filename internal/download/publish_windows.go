package download

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func publishNew(root *os.Root, stage, target string) error {
	parent, err := root.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	_ = parent.Close()
	from, err := windows.UTF16PtrFromString(filepath.Join(root.Name(), stage))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(filepath.Join(root.Name(), target))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
