//go:build windows

package ui

import (
	"context"
	"os/exec"
	"path/filepath"
)

func revealSupported(_ func(string) string) bool {
	return true
}

func revealInFileManager(ctx context.Context, path string, isDir bool) error {
	clean := filepath.Clean(path)
	args := []string{"/select," + clean}
	if isDir {
		args = []string{clean}
	}
	cmd := exec.CommandContext(ctx, "explorer", args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
