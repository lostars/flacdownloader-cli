package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

const maxSearchHistory = 15

type searchTarget struct {
	source    site.Source
	albumMode bool
}

var searchTargets = []searchTarget{
	{source: site.Qobuz, albumMode: false},
	{source: site.Tidal, albumMode: false},
	{source: site.Deezer, albumMode: false},
	{source: site.Qobuz, albumMode: true},
	{source: site.Tidal, albumMode: true},
}

func (t searchTarget) label() string {
	if t.albumMode {
		return t.source.String() + i18n.T(" Albums", " 专辑")
	}
	return t.source.String() + i18n.T(" Tracks", " 曲目")
}

func (t searchTarget) desc() string {
	if t.albumMode {
		return i18n.T("Album search / album URL", "专辑搜索 / 专辑链接")
	}
	return i18n.T("Track search / track URL", "单曲搜索 / 曲目链接")
}

func (m *Model) currentSearchTargetIndex() int {
	for i, t := range searchTargets {
		if t.source == m.source && t.albumMode == m.albumMode {
			return i
		}
	}
	return 0
}

func (m *Model) queryTargetLabel() string {
	if m.source == "" {
		if m.albumMode {
			return i18n.T("Albums", "专辑")
		}
		return i18n.T("Tracks", "曲目")
	}
	return searchTarget{source: m.source, albumMode: m.albumMode}.label()
}

func (m *Model) queryPlaceholder() string {
	if m.albumMode {
		return i18n.Tf("Keywords or %s album URL…", "输入关键词，或粘贴 %s 专辑链接…", m.source.String())
	}
	return i18n.Tf("Keywords or %s track URL…", "输入关键词，或粘贴 %s 单曲链接…", m.source.String())
}

func (m *Model) queryIntent(raw string) (string, cellTone) {
	if raw == "" {
		return "", toneDefault
	}
	if strings.Contains(raw, "://") {
		detected := site.SourceForURL(raw)
		if m.albumMode {
			targetSource := m.source
			if detected == site.Qobuz || detected == site.Tidal {
				targetSource = detected
			} else if detected != "" {
				return i18n.T("Unsupported album URL · paste a Qobuz or TIDAL album link", "不支持该平台的专辑链接 · 请粘贴 Qobuz 或 TIDAL 专辑链接"), toneWarn
			}
			var id site.ID
			var err error
			if targetSource == site.Tidal {
				id, err = site.TidalAlbumID(raw)
			} else {
				id, err = site.AlbumID(raw)
			}
			if err != nil {
				return i18n.T("Invalid album URL · paste a Qobuz or TIDAL album link", "专辑链接格式无效 · 请粘贴 Qobuz 或 TIDAL 专辑链接"), toneWarn
			}
			return i18n.Tf("Direct · %s Album #%s", "直达解析 · %s 专辑 #%s", targetSource.String(), string(id)), toneOK
		}
		if detected == "" {
			return i18n.T("Unrecognized URL · supports Qobuz, TIDAL, or Deezer track links", "未识别的链接 · 支持 Qobuz、TIDAL 或 Deezer 单曲链接"), toneWarn
		}
		return i18n.Tf("Direct · %s Track URL", "直达解析 · %s 单曲链接", detected.String()), toneOK
	}
	return i18n.Tf("Search · %s", "搜索 · %s", m.queryTargetLabel()), toneMuted
}

func (m *Model) queryPageView(width, height int) []string {
	th := m.theme
	boxW := min(max(36, (width*64)/100), min(width, 76))
	if width < 36 {
		boxW = max(1, width)
	}
	leftPad := strings.Repeat(" ", max(0, (width-boxW)/2))
	bordered := boxW >= 12
	inset := ""
	spanW := boxW
	if bordered {
		inset = " "
		spanW = boxW - 2 // strictly inside left/right │ strokes
	}

	var content []string
	if m.maintenance {
		content = append(content, inset+th.warnText(ansi.Truncate(i18n.T("Site under maintenance", "站点维护中"), spanW, "…")))
	}

	// Selected target header row above search box (emphasized accent text, aligned inside box borders).
	targetLabel := m.queryTargetLabel()
	badge := th.title(targetLabel)
	badgeW := ansi.StringWidth(targetLabel)
	switchHint := i18n.T("Ctrl+S switch source", "Ctrl+S 切换来源")
	if m.queryPick {
		switchHint = i18n.T("Esc cancel", "Esc 取消")
	}
	hintW := ansi.StringWidth(switchHint)
	if badgeW+2+hintW <= spanW {
		content = append(content, inset+badge+strings.Repeat(" ", spanW-badgeW-hintW)+th.mutedText(switchHint))
	} else {
		content = append(content, inset+ansi.Truncate(badge, spanW, "…"))
	}

	// Rounded bordered search input box.
	if bordered {
		innerW := boxW - 4 // "│ " + inner + " │"
		paintBorder := th.prompt
		if m.queryPick {
			paintBorder = th.mutedText
		}
		topRule := paintBorder("╭" + strings.Repeat("─", boxW-2) + "╮")
		botRule := paintBorder("╰" + strings.Repeat("─", boxW-2) + "╯")

		var inner string
		if len(m.input.value) == 0 {
			prompt := th.prompt("> ")
			cursor := ansiReverse + " " + ansiReset
			if m.queryPick {
				cursor = " "
			}
			phBudget := max(0, innerW-3)
			ph := ansi.Truncate(m.queryPlaceholder(), phBudget, "…")
			inner = prompt + cursor + th.mutedText(ph)
		} else if m.queryPick {
			plain := safe(string(m.input.value))
			avail := max(1, innerW-2)
			inner = th.prompt("> ") + ansi.Truncate(plain, avail, "…")
		} else {
			inner = m.renderInputLine("> ", m.input, innerW)
		}
		inner = ansi.Truncate(inner, innerW, "")
		if pad := innerW - ansi.StringWidth(inner); pad > 0 {
			inner += strings.Repeat(" ", pad)
		}
		mid := paintBorder("│") + " " + inner + " " + paintBorder("│")
		content = append(content, topRule, mid, botRule)
	} else {
		content = append(content, ansi.Truncate(m.inputView(boxW), boxW, ""))
	}

	// Live intent feedback or subtle source/charts cue directly below box.
	// Always occupy 1 line here so opening/closing the picker never shifts lines.
	rawInput := strings.TrimSpace(string(m.input.value))
	if intent, tone := m.queryIntent(rawInput); intent != "" {
		text := ansi.Truncate(intent, spanW, "…")
		if style := th.toneStyle(tone); style != "" {
			text = th.paint(style, text)
		}
		content = append(content, inset+text)
	} else {
		var cue string
		if m.queryPick {
			cue = i18n.T("Choose a target below · Esc to return to input", "在下方选择目标 · 按 Esc 返回输入")
		} else if m.isHomeQuery() {
			cue = i18n.T("Ctrl+S switch source · Ctrl+T Top Charts", "Ctrl+S 切换来源 · Ctrl+T 站点榜单")
		} else {
			cue = i18n.T("Ctrl+S switch source · Ctrl+T Top Charts · Esc back", "Ctrl+S 切换来源 · Ctrl+T 站点榜单 · Esc 返回")
		}
		content = append(content, inset+th.mutedText(ansi.Truncate(cue, spanW, "…")))
	}

	// Lower interactive area: either 6-item target picker OR recent search history.
	if m.queryPick {
		content = append(content, "")
		content = append(content, inset+th.mutedText(ansi.Truncate(
			i18n.T("Select target (↑/↓ or 1-6, Enter to confirm)", "选择目标（↑/↓ 或 1-6 选择，Enter 确认）"),
			spanW, "…",
		)))
		currentIdx := m.currentSearchTargetIndex()
		type pickRow struct {
			label   string
			desc    string
			current bool
		}
		rows := make([]pickRow, 0, len(searchTargets)+1)
		for i, t := range searchTargets {
			desc := t.desc()
			if i == currentIdx {
				desc = i18n.T("current · ", "当前 · ") + desc
			}
			rows = append(rows, pickRow{label: t.label(), desc: desc, current: i == currentIdx})
		}
		rows = append(rows, pickRow{
			label: i18n.T("Top Charts", "站点榜单"),
			desc:  i18n.T("Regional & source charts", "按区域 / 源浏览热门榜单"),
		})
		labelW := 0
		for _, r := range rows {
			labelW = max(labelW, ansi.StringWidth(r.label))
		}
		rowInner := max(1, spanW)
		for i, r := range rows {
			pad := strings.Repeat(" ", max(0, labelW-ansi.StringWidth(r.label)))
			num := fmt.Sprintf("%d  ", i+1)
			raw := num + r.label + pad
			if ansi.StringWidth(raw)+3 < rowInner {
				raw += "   " + r.desc
			}
			line := ansi.Truncate(raw, rowInner, "…")
			if gap := rowInner - ansi.StringWidth(line); gap > 0 {
				line += strings.Repeat(" ", gap)
			}
			if i == m.queryPickCursor {
				content = append(content, inset+th.selectedItem(line))
			} else {
				styledNum := th.mutedText(num)
				styledLbl := r.label + pad
				if r.current {
					styledLbl = th.prompt(r.label) + pad
				}
				remW := max(0, rowInner-ansi.StringWidth(num)-labelW-3)
				if remW > 0 {
					content = append(content, inset+styledNum+styledLbl+"   "+th.mutedText(ansi.Truncate(r.desc, remW, "…")))
				} else {
					content = append(content, inset+ansi.Truncate(styledNum+styledLbl, rowInner, "…"))
				}
			}
		}
	} else if len(m.searchHistory) > 0 {
		availRows := height - len(content) - 3
		maxShow := min(len(m.searchHistory), min(6, max(1, availRows)))
		if availRows >= 1 && maxShow > 0 {
			content = append(content, "")
			content = append(content, inset+th.mutedText(ansi.Truncate(i18n.T("Recent (↓/↑)", "最近搜索（↓/↑ 选择）"), spanW, "…")))
			activeHist := m.historyPos - 1
			start := 0
			if activeHist >= maxShow {
				start = activeHist - maxShow + 1
			}
			end := min(len(m.searchHistory), start+maxShow)
			rowInner := max(1, spanW)
			for i := start; i < end; i++ {
				item := ansi.Truncate(safe(m.searchHistory[i]), rowInner, "…")
				if i == activeHist {
					if gap := rowInner - ansi.StringWidth(item); gap > 0 {
						item += strings.Repeat(" ", gap)
					}
					content = append(content, inset+th.selectedItem(item))
				} else {
					content = append(content, inset+th.mutedText(item))
				}
			}
		}
	}

	// Anchor the search box at a stable vertical position so toggling the Ctrl+S
	// source picker or expanding recent history underneath never shifts the box.
	const anchorContentH = 13
	topPad := 0
	if height > anchorContentH {
		topPad = max(1, (height-anchorContentH)/3)
	}
	if len(content) > 0 && topPad+len(content) > height {
		topPad = max(0, height-len(content))
	}
	out := make([]string, 0, min(height, topPad+len(content)))
	for range topPad {
		out = append(out, "")
	}
	for _, line := range content {
		if len(out) >= height {
			break
		}
		out = append(out, leftPad+line)
	}
	return out
}
