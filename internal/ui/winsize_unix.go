//go:build !windows

package ui

import (
	"os"

	"golang.org/x/sys/unix"
)

func terminalCellAspect() float64 {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws == nil || ws.Xpixel == 0 || ws.Ypixel == 0 || ws.Col == 0 || ws.Row == 0 {
		return 2.0
	}
	cellW := float64(ws.Xpixel) / float64(ws.Col)
	cellH := float64(ws.Ypixel) / float64(ws.Row)
	if cellW <= 0 || cellH <= 0 {
		return 2.0
	}
	ratio := cellH / cellW
	if ratio < 1.0 || ratio > 4.0 {
		return 2.0
	}
	return ratio
}
