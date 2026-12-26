//go:build !darwin && !windows

package ui

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
)

func revealSupported(getenv func(string) string) bool {
	return strings.TrimSpace(getenv("DISPLAY")) != "" || strings.TrimSpace(getenv("WAYLAND_DISPLAY")) != ""
}

func revealInFileManager(ctx context.Context, path string, isDir bool) error {
	dir := path
	if !isDir {
		dir = filepath.Dir(path)
	}
	cmd := exec.CommandContext(ctx, "xdg-open", dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
