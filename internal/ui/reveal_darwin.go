//go:build darwin

package ui

import (
	"context"
	"os/exec"
	"time"
)

func revealSupported(_ func(string) string) bool {
	return true
}

func revealInFileManager(ctx context.Context, path string, isDir bool) error {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"-R", path}
	if isDir {
		args = []string{path}
	}
	return exec.CommandContext(runCtx, "open", args...).Run()
}
