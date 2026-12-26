package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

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
	return i18n.T("Track search / track URL", "单曲搜索 / 单曲链接")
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
	return i18n.T("Keywords, or paste any track/album URL…", "输入关键词，或直接粘贴任意单曲/专辑链接…")
}

func (m *Model) queryIntent(raw string) (string, cellTone) {
	if raw == "" {
		return "", toneDefault
	}
	if strings.Contains(raw, "://") {
		target := site.ClassifyURL(raw)
		switch target.Kind {
		case site.URLAlbum:
			return i18n.Tf("Direct · %s Album #%s", "直达解析 · %s 专辑 #%s", target.Source.String(), string(target.AlbumID)), toneOK
		case site.URLUnsupportedAlbum:
			return i18n.T("Unsupported album URL · paste a Qobuz or TIDAL album link", "暂不支持 Deezer 专辑链接 · 请粘贴 Qobuz 或 TIDAL 专辑链接"), toneWarn
		case site.URLTrack:
			return i18n.Tf("Direct · %s Track URL", "直达解析 · %s 单曲链接", target.Source.String()), toneOK
		default:
			return i18n.T("Unrecognized URL · supports Qobuz, TIDAL, or Deezer track/album links", "未识别的链接 · 支持 Qobuz、TIDAL 或 Deezer 单曲/专辑链接"), toneWarn
		}
	}
	return i18n.Tf("Search · %s", "搜索 · %s", m.queryTargetLabel()), toneMuted
}

func (m *Model) queryInputLine(innerW int) string {
	th := m.theme
	var inputLine string
	switch {
	case len(m.input.value) == 0:
		prompt := th.prompt("> ")
		cursor := ansiReverse + " " + ansiReset
		if m.queryPick {
			cursor = " "
		}
		phBudget := max(0, innerW-3)
		ph := ansi.Truncate(m.queryPlaceholder(), phBudget, "…")
		inputLine = prompt + cursor + th.mutedText(ph)
	case m.queryPick:
		plain := safe(string(m.input.value))
		avail := max(1, innerW-2)
		inputLine = th.prompt("> ") + ansi.Truncate(plain, avail, "…")
	default:
		inputLine = m.renderInputLine("> ", m.input, innerW)
	}
	return ansi.Truncate(inputLine, innerW, "")
}

func (m *Model) queryCueLine(maxW int) modalLine {
	th := m.theme
	rawInput := strings.TrimSpace(string(m.input.value))
	if intent, tone := m.queryIntent(rawInput); intent != "" {
		text := ansi.Truncate(intent, maxW, "…")
		w := ansi.StringWidth(text)
		if style := th.toneStyle(tone); style != "" {
			text = th.paint(style, text)
		}
		return modalLine{styled: text, width: w}
	}
	var cue string
	switch {
	case m.queryPick:
		cue = i18n.T("Choose a target below · Esc to return to input", "在下方选择目标 · 按 Esc 返回输入")
	case m.isHomeQuery():
		cue = i18n.T("Ctrl+S switch source · Ctrl+T Top Charts", "Ctrl+S 切换来源 · Ctrl+T 站点榜单")
	default:
		cue = i18n.T("Ctrl+S switch source · Ctrl+T Top Charts · Esc back", "Ctrl+S 切换来源 · Ctrl+T 站点榜单 · Esc 返回")
	}
	cue = ansi.Truncate(cue, maxW, "…")
	return modalLine{styled: th.mutedText(cue), width: ansi.StringWidth(cue)}
}

func (m *Model) queryLowerLines(innerW, availHistory int) []modalLine {
	th := m.theme
	var rows []modalLine
	addRow := func(styled string, w int) {
		rows = append(rows, modalLine{styled: styled, width: w})
	}
	if m.queryPick {
		addRow("", 0)
		hdr := ansi.Truncate(
			i18n.T("Select target (↑/↓ or 1-6, Enter to confirm)", "选择目标（↑/↓ 或 1-6 选择，Enter 确认）"),
			innerW, "…",
		)
		addRow(th.mutedText(hdr), ansi.StringWidth(hdr))

		currentIdx := m.currentSearchTargetIndex()
		type pickRow struct {
			label   string
			desc    string
			current bool
		}
		pickRows := make([]pickRow, 0, len(searchTargets)+1)
		for i, t := range searchTargets {
			desc := t.desc()
			if i == currentIdx {
				desc = i18n.T("current · ", "当前 · ") + desc
			}
			pickRows = append(pickRows, pickRow{label: t.label(), desc: desc, current: i == currentIdx})
		}
		pickRows = append(pickRows, pickRow{
			label: i18n.T("Top Charts", "站点榜单"),
			desc:  i18n.T("Regional & source charts", "按区域 / 源浏览热门榜单"),
		})
		labelW := 0
		for _, r := range pickRows {
			labelW = max(labelW, ansi.StringWidth(r.label))
		}
		for i, r := range pickRows {
			pad := strings.Repeat(" ", max(0, labelW-ansi.StringWidth(r.label)))
			num := fmt.Sprintf("%d  ", i+1)
			raw := num + r.label + pad
			if ansi.StringWidth(raw)+3 < innerW {
				raw += "   " + r.desc
			}
			line := ansi.Truncate(raw, innerW, "…")
			if i == m.queryPickCursor {
				if gap := innerW - ansi.StringWidth(line); gap > 0 {
					line += strings.Repeat(" ", gap)
				}
				addRow(th.selectedItem(line), innerW)
			} else {
				styledNum := th.prompt(num)
				styledLbl := r.label + pad
				if r.current {
					styledLbl = th.prompt(r.label) + pad
				}
				remW := max(0, innerW-ansi.StringWidth(num)-labelW-3)
				if remW > 0 {
					desc := ansi.Truncate(r.desc, remW, "…")
					addRow(styledNum+styledLbl+"   "+th.mutedText(desc), ansi.StringWidth(num)+labelW+3+ansi.StringWidth(desc))
				} else {
					trunc := ansi.Truncate(styledNum+styledLbl, innerW, "…")
					addRow(trunc, ansi.StringWidth(trunc))
				}
			}
		}
		return rows
	}

	if candidates, filtered := m.historyCandidates(); len(candidates) > 0 && availHistory > 0 {
		maxShow := min(len(candidates), min(6, availHistory))
		addRow("", 0)
		var hdrText string
		switch {
		case m.historyPos > 0:
			hdrText = i18n.T("Recent (↓/↑ select · Ctrl+D remove)", "最近搜索（↓/↑ 选择 · Ctrl+D 删除）")
		case filtered:
			hdrText = i18n.T("Matching history (↓/↑)", "匹配历史（↓/↑ 选择）")
		default:
			hdrText = i18n.T("Recent (↓/↑)", "最近搜索（↓/↑ 选择）")
		}
		hdr := ansi.Truncate(hdrText, innerW, "…")
		addRow(th.mutedText(hdr), ansi.StringWidth(hdr))
		activeHist := m.historyPos - 1
		activeSlot := -1
		if activeHist >= 0 {
			for slot, idx := range candidates {
				if idx == activeHist {
					activeSlot = slot
					break
				}
			}
		}
		start := 0
		if activeSlot >= maxShow {
			start = activeSlot - maxShow + 1
		}
		end := min(len(candidates), start+maxShow)
		for slot := start; slot < end; slot++ {
			idx := candidates[slot]
			item := ansi.Truncate(safe(m.searchHistory[idx]), innerW, "…")
			if idx == activeHist {
				if gap := innerW - ansi.StringWidth(item); gap > 0 {
					item += strings.Repeat(" ", gap)
				}
				addRow(th.selectedItem(item), innerW)
			} else {
				addRow(th.mutedText(item), ansi.StringWidth(item))
			}
		}
	}
	return rows
}

// queryPageView renders the search screen with only the search input enclosed
// in the unified ╭─╮ / │ │ / ╰─╯ box style, keeping header and lower content aligned
// inside the box width.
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

	if bordered {
		innerW := boxW - 4
		topRule := th.mutedText("╭" + strings.Repeat("─", boxW-2) + "╮")
		botRule := th.mutedText("╰" + strings.Repeat("─", boxW-2) + "╯")
		inner := m.queryInputLine(innerW)
		if pad := innerW - ansi.StringWidth(inner); pad > 0 {
			inner += strings.Repeat(" ", pad)
		}
		mid := th.mutedText("│ ") + inner + th.mutedText(" │")
		content = append(content, topRule, mid, botRule)
	} else {
		content = append(content, ansi.Truncate(m.inputView(boxW), boxW, ""))
	}

	cue := m.queryCueLine(spanW)
	content = append(content, inset+cue.styled)

	availHistory := height - len(content) - 3
	for _, r := range m.queryLowerLines(spanW, availHistory) {
		if r.styled == "" {
			content = append(content, "")
		} else {
			content = append(content, inset+r.styled)
		}
	}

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
