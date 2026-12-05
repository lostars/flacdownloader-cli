//go:build !windows

package replace

import "os"

func File(source, target string) error {
	return os.Rename(source, target)
}
