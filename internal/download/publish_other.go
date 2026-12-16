//go:build !linux && !darwin && !windows

package download

import "os"

func publishNew(root *os.Root, stage, target string) error {
	return publishNewFallback(root, stage, target)
}
