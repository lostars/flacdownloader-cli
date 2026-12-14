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
	toneQueue
)

// theme holds minimal semantic ANSI styles adapted for dark, light, or NO_COLOR terminals.
// Regular body text always uses the terminal's default foreground and background.
type theme struct {
	dark       bool
	noColor    bool
	accent     string
	muted      string
	selectBg   string
	statusBg   string
	ok         string
	warn       string
	danger     string
	queue      string
	pillAccent string
	pillOK     string
	pillWarn   string
	pillDanger string
	pillQueue  string
}

func newTheme(dark bool) theme {
	if v, disabled := os.LookupEnv("NO_COLOR"); disabled && v != "" {
		return theme{dark: dark, noColor: true}
	}
	if dark {
		return theme{
			dark:       true,
			accent:     "\x1b[38;5;39m",
			muted:      "\x1b[38;5;244m",
			selectBg:   "\x1b[48;5;236m",
			statusBg:   "\x1b[48;5;235m",
			ok:         "\x1b[38;5;78m",
			warn:       "\x1b[38;5;214m",
			danger:     "\x1b[38;5;203m",
			queue:      "\x1b[38;5;141m",
			pillAccent: "\x1b[48;5;39m\x1b[38;5;16m",
			pillOK:     "\x1b[48;5;78m\x1b[38;5;16m",
			pillWarn:   "\x1b[48;5;214m\x1b[38;5;16m",
			pillDanger: "\x1b[48;5;203m\x1b[38;5;16m",
			pillQueue:  "\x1b[48;5;141m\x1b[38;5;16m",
		}
	}
	return theme{
		dark:       false,
		accent:     "\x1b[38;5;25m",
		muted:      "\x1b[38;5;242m",
		selectBg:   "\x1b[48;5;254m",
		statusBg:   "\x1b[48;5;252m",
		ok:         "\x1b[38;5;28m",
		warn:       "\x1b[38;5;166m",
		danger:     "\x1b[38;5;160m",
		queue:      "\x1b[38;5;91m",
		pillAccent: "\x1b[48;5;25m\x1b[38;5;255m",
		pillOK:     "\x1b[48;5;28m\x1b[38;5;255m",
		pillWarn:   "\x1b[48;5;166m\x1b[38;5;255m",
		pillDanger: "\x1b[48;5;160m\x1b[38;5;255m",
		pillQueue:  "\x1b[48;5;91m\x1b[38;5;255m",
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
	case toneQueue:
		return th.queue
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

func (th theme) okText(text string) string {
	if th.noColor {
		return ansiBold + text + ansiReset
	}
	return th.paint(th.ok, text)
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

func (th theme) pill(tone cellTone, text string) string {
	label := " " + text + " "
	if th.noColor {
		return ansiReverse + ansiBold + label + ansiReset
	}
	var style string
	switch tone {
	case toneOK:
		style = th.pillOK
	case toneWarn:
		style = th.pillWarn
	case toneDanger:
		style = th.pillDanger
	case toneQueue:
		style = th.pillQueue
	default:
		style = th.pillAccent
	}
	return ansiBold + style + label + ansiReset
}

func (th theme) sep() string {
	return " " + th.mutedText("│") + " "
}

// statusText paints text on top of the continuous status bar background without
// resetting the bar's background color.
func (th theme) statusText(tone cellTone, text string) string {
	if text == "" {
		return ""
	}
	if th.noColor {
		return text
	}
	fg := th.toneStyle(tone)
	if fg == "" {
		return th.statusBg + "\x1b[39m" + text
	}
	return th.statusBg + fg + text + "\x1b[39m"
}

func (th theme) statusFill(spaces int) string {
	if spaces <= 0 {
		return ""
	}
	if th.noColor {
		return strings.Repeat(" ", spaces)
	}
	return th.statusBg + strings.Repeat(" ", spaces)
}

func (th theme) statusPill(tone cellTone, text string) string {
	label := " " + text + " "
	if th.noColor {
		return ansiReverse + ansiBold + label + ansiReset
	}
	var style string
	switch tone {
	case toneOK:
		style = th.pillOK
	case toneWarn:
		style = th.pillWarn
	case toneDanger:
		style = th.pillDanger
	case toneQueue:
		style = th.pillQueue
	default:
		style = th.pillAccent
	}
	return ansiBold + style + label + ansiReset + th.statusBg
}

func (th theme) rule(width int) string {
	if width <= 0 {
		return ""
	}
	return th.mutedText(strings.Repeat("─", width))
}

func (th theme) selectedRow(text string) string {
	if th.noColor {
		return ansiReverse + ansiBold + text + ansiReset
	}
	return th.selectBg + ansiBold + th.accent + text + ansiReset
}

func (th theme) selectedItem(text string) string {
	if th.noColor {
		return ansiReverse + ansiBold + text + ansiReset
	}
	return th.selectBg + ansiBold + th.accent + text + ansiReset
}
