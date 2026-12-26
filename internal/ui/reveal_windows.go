//go:build windows

package ui

import (
	"context"
	"os/exec"
	"path/filepath"
	"syscall"
)

func revealSupported(_ func(string) string) bool {
	return true
}

func revealInFileManager(ctx context.Context, path string, isDir bool) error {
	clean := filepath.Clean(path)
	cmd := exec.CommandContext(ctx, "explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: windowsExplorerCmdLine(clean, isDir),
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
