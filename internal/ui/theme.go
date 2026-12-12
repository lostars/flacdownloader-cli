package ui

import (
	"os"
	"strings"
)

const (
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiReverse = "\x1b[7m"
	ansiReset   = "\x1b[0m"
)

type cellTone uint8

const (
	toneDefault cellTone = iota
	toneAccent
	toneMuted
	toneOK
	toneWarn
	toneDanger
)

// theme holds minimal semantic ANSI styles adapted for dark, light, or NO_COLOR terminals.
// Regular body text always uses the terminal's default foreground and background.
type theme struct {
	dark     bool
	noColor  bool
	accent   string
	muted    string
	selectBg string
	ok       string
	warn     string
	danger   string
}

func newTheme(dark bool) theme {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled {
		return theme{dark: dark, noColor: true}
	}
	if dark {
		return theme{
			dark:     true,
			accent:   "\x1b[38;5;39m",
			muted:    "\x1b[38;5;244m",
			selectBg: "\x1b[48;5;236m",
			ok:       "\x1b[38;5;78m",
			warn:     "\x1b[38;5;214m",
			danger:   "\x1b[38;5;203m",
		}
	}
	return theme{
		dark:     false,
		accent:   "\x1b[38;5;25m",
		muted:    "\x1b[38;5;242m",
		selectBg: "\x1b[48;5;254m",
		ok:       "\x1b[38;5;28m",
		warn:     "\x1b[38;5;166m",
		danger:   "\x1b[38;5;160m",
	}
}

func defaultTheme() theme {
	return newTheme(true)
}

func (th theme) paint(style, text string) string {
	if text == "" || style == "" {
		return text
	}
	return style + text + ansiReset
}

func (th theme) toneStyle(tone cellTone) string {
	if th.noColor {
		if tone == toneMuted {
			return ansiDim
		}
		return ""
	}
	switch tone {
	case toneAccent:
		return th.accent
	case toneMuted:
		return th.muted
	case toneOK:
		return th.ok
	case toneWarn:
		return th.warn
	case toneDanger:
		return th.danger
	default:
		return ""
	}
}

func (th theme) title(text string) string {
	if th.noColor {
		return ansiBold + text + ansiReset
	}
	return ansiBold + th.accent + text + ansiReset
}

func (th theme) heading(text string) string {
	return ansiBold + text + ansiReset
}

func (th theme) mutedText(text string) string {
	if th.noColor {
		return ansiDim + text + ansiReset
	}
	return th.paint(th.muted, text)
}

func (th theme) warnText(text string) string {
	if th.noColor {
		return ansiBold + text + ansiReset
	}
	return th.paint(th.warn, text)
}

func (th theme) dangerText(text string) string {
	if th.noColor {
		return ansiBold + text + ansiReset
	}
	return th.paint(th.danger, text)
}

func (th theme) prompt(text string) string {
	if th.noColor {
		return ansiBold + text + ansiReset
	}
	return th.paint(th.accent, text)
}

func (th theme) rule(width int) string {
	if width <= 0 {
		return ""
	}
	return th.mutedText(strings.Repeat("─", width))
}

func (th theme) selectedRow(text string) string {
	if th.noColor {
		return ansiReverse + "▶ " + text + ansiReset
	}
	return th.selectBg + ansiBold + th.accent + "▶ " + "\x1b[39m" + text + ansiReset
}

func (th theme) selectedItem(text string) string {
	if th.noColor {
		return ansiBold + "▶ " + text + ansiReset
	}
	return th.selectBg + ansiBold + th.accent + "▶ " + "\x1b[39m" + text + ansiReset
}
