package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

const ruleMarker = "\x00rule"

func (m *Model) contentWidth() int {
	return min(max(1, m.width), maxContentWidth)
}

func menuEntries() []string {
	return []string{
		i18n.T("Qobuz Tracks", "Qobuz 曲目"),
		i18n.T("TIDAL Tracks", "TIDAL 曲目"),
		i18n.T("Deezer Tracks", "Deezer 曲目"),
		i18n.T("Qobuz Albums", "Qobuz 专辑"),
		i18n.T("TIDAL Albums", "TIDAL 专辑"),
		i18n.T("Top Charts", "站点榜单"),
	}
}

func safe(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) && r != '\u200d' {
			return ' '
		}
		return r
	}, value)
}

func (m *Model) inputView() string {
	before, after := string(m.input.value[:m.input.at]), string(m.input.value[m.input.at:])
	width := max(1, m.contentWidth()-5)
	if ansi.StringWidth(before) >= width {
		before = "…" + ansi.Cut(before, ansi.StringWidth(before)-max(0, width-2), ansi.StringWidth(before))
	}
	return m.theme.prompt("> ") + safe(before) + ansiReverse + " " + ansiReset + safe(after)
}

func title(t site.Track) string {
	name := t.Title
	if t.Artist != "" {
		name += "  ·  " + t.Artist
	}
	if t.Source != "" {
		name += "  ·  " + t.Source.String()
	}
	return safe(name)
}

func (m *Model) View() tea.View {
	width := m.contentWidth()
	active := m.displayPage()
	showRules := m.height >= 14

	header := m.headerLines(active, width)
	queueHeading := ""
	if active == queuePage {
		queueHeading = m.theme.heading(ansi.Truncate(m.queueHeading(width), width, "…"))
	}
	footer := m.footerLines(active, width)

	headerRows := len(header)
	if showRules {
		headerRows++
	}
	if queueHeading != "" {
		headerRows++
	}
	footerRows := len(footer)
	if showRules {
		footerRows++
	}
	bodyHeight := max(1, m.height-headerRows-footerRows)

	chromeWidth := 0
	for _, line := range header {
		chromeWidth = max(chromeWidth, ansi.StringWidth(line))
	}
	if queueHeading != "" {
		chromeWidth = max(chromeWidth, ansi.StringWidth(queueHeading))
	}
	for _, line := range footer {
		chromeWidth = max(chromeWidth, ansi.StringWidth(line))
	}
	chromeWidth = min(chromeWidth, width)

	if m.bodyCache == nil || m.bodyMinWidth != chromeWidth {
		body := m.bodyView(active, width, bodyHeight, chromeWidth)
		if len(body) > bodyHeight {
			body = body[:bodyHeight]
		}
		bodyWidth := 0
		for i, line := range body {
			if line == ruleMarker {
				continue
			}
			body[i] = ansi.Truncate(line, width, "…")
			bodyWidth = max(bodyWidth, ansi.StringWidth(body[i]))
		}
		m.bodyCache = body
		m.bodyWidth = bodyWidth
		m.bodyMinWidth = chromeWidth
	}

	occupied := max(chromeWidth, m.bodyWidth)
	rule := m.theme.rule(min(max(1, occupied), width))

	lines := make([]string, 0, m.height)
	lines = append(lines, header...)
	if showRules {
		lines = append(lines, rule)
	}
	if queueHeading != "" {
		lines = append(lines, queueHeading)
	}
	for _, line := range m.bodyCache {
		if line == ruleMarker {
			lines = append(lines, rule)
		} else {
			lines = append(lines, line)
		}
	}
	for len(lines) < m.height-footerRows {
		lines = append(lines, "")
	}
	if showRules {
		lines = append(lines, rule)
	}
	lines = append(lines, footer...)
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}

func (m *Model) headerLines(active page, width int) []string {
	th := m.theme
	brand := "Flac Downloader"
	var meta string
	if m.debug {
		meta = safe(m.grantStatus())
		if active == menu {
			meta += i18n.T(" · Output ", " · 下载目录 ") + safe(m.cfg.OutputDir)
		}
	} else {
		meta = i18n.T("Output ", "下载目录 ") + safe(m.cfg.OutputDir)
	}
	if ansi.StringWidth(brand)+2+ansi.StringWidth(meta) <= width {
		return []string{th.title(brand) + "  " + th.mutedText(meta)}
	}
	return []string{
		th.title(ansi.Truncate(brand, width, "…")),
		th.mutedText(ansi.Truncate(meta, width, "…")),
	}
}

func (m *Model) footerLines(active page, width int) []string {
	th := m.theme
	var summary string
	if m.quitting {
		summary = th.mutedText(ansi.Truncate(i18n.T("Stopping downloads, keeping partial files…", "正在结束下载，保留暂存文件…"), width, "…"))
	} else {
		summary = m.queue.summaryStyled(width, m.statusNow, th)
	}
	return []string{summary, m.shortcutBar(active, width)}
}

func (m *Model) bodyView(active page, width, height, minWidth int) []string {
	th := m.theme
	if active == queuePage {
		return m.queue.body(width, height, minWidth, th)
	}
	var lines []string
	if m.maintenance {
		lines = append(lines, th.warnText(i18n.T("Site under maintenance", "站点维护中")))
	}
	var grid table
	if active == m.page {
		grid = m.catalogTable()
	}
	panHint := ""
	if maxPan := grid.maxPan(width); maxPan > 0 {
		switch {
		case m.tableScroll.pan <= 0:
			panHint = " ▶"
		case m.tableScroll.pan >= maxPan:
			panHint = " ◀"
		default:
			panHint = " ◀▶"
		}
	}
	var entries []string
	switch active {
	case menu:
		entries = menuEntries()
	case query:
		label := m.source.String() + i18n.T(" Tracks", " 曲目")
		if m.albumMode {
			label = m.source.String() + i18n.T(" Albums", " 专辑")
		}
		lines = append(lines, th.heading(label)+th.mutedText(i18n.T(" · Search keywords or paste URL", " · 搜索关键词或粘贴链接")), m.inputView())
	case loading:
		lines = append(lines, i18n.T("Querying site…", "正在查询站点…"))
	case tracks:
		label := m.source.String() + i18n.T(" Tracks", " 曲目")
		if m.topMode {
			label = i18n.T("Top Charts", "站点榜单")
		}
		lines = append(lines, listHeading(th, label, m.cursor, len(m.tracks), m.more, panHint))
	case albums:
		label := m.source.String() + i18n.T(" Albums", " 专辑")
		if m.source == "" {
			label = i18n.T("Qobuz Albums", "Qobuz 专辑")
		}
		lines = append(lines, listHeading(th, label, m.cursor, len(m.albums), m.more, panHint))
	case albumTracks:
		label := safe(albumTitle(m.album))
		if m.album.Artist != "" {
			label += "  ·  " + safe(m.album.Artist)
		}
		if year := releaseYear(m.album); year != "—" {
			suffix := "  ·  " + year
			label = ansi.Truncate(label, max(0, width-ansi.StringWidth(suffix)), "…") + suffix
		}
		lines = append(lines, th.heading(label))
		var meta []string
		if len(m.album.Tracks) > 0 {
			selectedCount := 0
			for i := range m.album.Tracks {
				if m.selected[i] {
					selectedCount++
				}
			}
			meta = append(meta, i18n.Tf("Selected %d/%d", "已选 %d/%d", selectedCount, len(m.album.Tracks)))
		}
		if opts := formatSummary(m.albumOptions()); opts != "" {
			meta = append(meta, i18n.T("Formats: ", "可选音质：")+opts)
		}
		if len(meta) > 0 || panHint != "" {
			lines = append(lines, th.mutedText(strings.Join(meta, " · ")+panHint))
		}
	case formats:
		lines = append(lines, th.heading(i18n.T("Quality", "音质")))
		if len(m.candidates) == 1 {
			lines = append(lines, title(m.candidates[0]))
		} else {
			lines = append(lines, i18n.Tf("%d tracks selected", "已选择 %d 首", len(m.candidates)))
		}
		for _, f := range m.formats {
			entries = append(entries, safe(f.Label))
		}
	}
	status, note := m.status, m.note
	statusHeight := 0
	statusGap := false
	if status != "" || note != "" {
		statusHeight = 1
		if height >= 10 {
			statusGap = true
			statusHeight = 2
		}
	}
	showRule := len(grid.rows) > 0 && height >= 12
	ruleHeight := 0
	if showRule {
		ruleHeight = 1
	}
	space := max(1, height-len(lines)-statusHeight)
	if len(grid.rows) > 0 {
		space = max(1, space-1-ruleHeight)
	}
	listMinWidth := minWidth
	for _, line := range lines {
		listMinWidth = max(listMinWidth, ansi.StringWidth(line))
	}
	if status != "" {
		listMinWidth = max(listMinWidth, ansi.StringWidth(safe(status)))
	} else if note != "" {
		listMinWidth = max(listMinWidth, ansi.StringWidth(safe(note)))
	}
	listMinWidth = min(listMinWidth, width)

	if len(grid.rows) > 0 {
		grid = grid.expandTo(listMinWidth)
		lines = append(lines, grid.render(m.cursor, space, width, m.tableScroll, th, showRule)...)
	} else if len(entries) > 0 {
		maxEntry := 0
		for _, entry := range entries {
			maxEntry = max(maxEntry, ansi.StringWidth(entry))
		}
		padWidth := min(max(maxEntry, listMinWidth-tablePrefix), max(0, width-tablePrefix))
		start := max(0, min(m.cursor-space+1, len(entries)-space))
		for i := start; i < min(len(entries), start+space); i++ {
			if i == m.cursor {
				text := ansi.Truncate(entries[i], padWidth, "…")
				if gap := padWidth - ansi.StringWidth(text); gap > 0 {
					text += strings.Repeat(" ", gap)
				}
				lines = append(lines, th.selectedItem(text))
			} else {
				lines = append(lines, tableGap+entries[i])
			}
		}
	} else if active == albums || active == tracks {
		lines = append(lines, th.mutedText(i18n.T("No results found", "没有找到结果")))
	}
	if status != "" || note != "" {
		if statusGap {
			lines = append(lines, "")
		}
		if status != "" {
			lines = append(lines, th.warnText(safe(status)))
		} else {
			lines = append(lines, th.mutedText(safe(note)))
		}
	}
	return lines
}

type shortcut struct {
	key, desc string
	essential bool
}

func (m *Model) shortcutBar(active page, width int) string {
	var items []shortcut
	add := func(key, en, zh string, essential bool) {
		items = append(items, shortcut{key: key, desc: i18n.T(en, zh), essential: essential})
	}
	switch active {
	case menu:
		add("↑↓", "Select", "选择", false)
		add("Enter", "Confirm", "确认", true)
		add("Tab", "Queue", "队列", true)
		add("q", "Quit", "退出", true)
	case query:
		add("Enter", "Search", "搜索", true)
		add("Esc", "Back", "返回", true)
		add("Tab", "Queue", "队列", true)
		add("Ctrl+C", "Quit", "退出", true)
	case loading:
		add("Esc", "Cancel", "取消", true)
		add("Tab", "Queue", "队列", true)
		add("q", "Quit", "退出", true)
	case tracks, albums:
		if m.catalogTable().maxPan(width) > 0 {
			add("←→", "Pan", "横移", false)
		}
		add("↑↓", "Select", "选择", false)
		add("Enter", "Open", "打开", true)
		if m.more {
			add("n", "Next", "下一页", true)
		}
		add("Esc", "Back", "返回", true)
		add("Tab", "Queue", "队列", true)
		add("q", "Quit", "退出", true)
	case albumTracks:
		if m.catalogTable().maxPan(width) > 0 {
			add("←→", "Pan", "横移", false)
		}
		add("Space", "Toggle", "选曲", true)
		add("a", "All", "全选", false)
		add("Enter", "Formats", "选音质", true)
		add("Esc", "Back", "返回", true)
		add("Tab", "Queue", "队列", false)
		add("q", "Quit", "退出", true)
	case formats:
		add("↑↓", "Select", "选择", false)
		add("Enter", "Enqueue", "加入队列", true)
		add("Esc", "Back", "返回", true)
		add("Tab", "Queue", "队列", true)
		add("q", "Quit", "退出", true)
	case queuePage:
		q := &m.queue
		if q.confirming {
			add("↑↓", "Select", "选择", false)
			add("Enter", "Confirm", "确认", true)
			add("x", "Cancel", "取消", true)
			add("Esc", "Back", "返回", true)
		} else {
			if len(q.items) > 0 && q.table(width).maxPan(width) > 0 {
				add("←→", "Pan", "横移", false)
			}
			if len(q.items) > 0 {
				job := &q.items[q.cursor]
				if job.pendingConflict() >= 0 {
					add("Enter", "Resolve", "处理同名", true)
				} else {
					add("↑↓", "Select", "选择", false)
				}
				add("x", "Cancel", "取消", true)
				if job.pendingConflict() < 0 && job.state() != needsGrant {
					add("r", "Retry", "重试", true)
				}
			}
			add("Esc", "Back", "返回", true)
			add("q", "Quit", "退出", true)
		}
	}
	return renderShortcuts(items, width, m.theme)
}

func renderShortcuts(items []shortcut, width int, th theme) string {
	const sep = "  "
	formatFull := func(list []shortcut) (string, int) {
		var b strings.Builder
		total := 0
		for i, item := range list {
			if i > 0 {
				b.WriteString(sep)
				total += len(sep)
			}
			b.WriteString(item.key)
			b.WriteByte(' ')
			b.WriteString(th.mutedText(item.desc))
			total += ansi.StringWidth(item.key) + 1 + ansi.StringWidth(item.desc)
		}
		return b.String(), total
	}
	if out, w := formatFull(items); w <= width {
		return out
	}
	var core []shortcut
	for _, item := range items {
		if item.essential {
			core = append(core, item)
		}
	}
	if out, w := formatFull(core); w <= width {
		return out
	}
	// Ultra-narrow fallback: show key names only.
	keys := make([]string, 0, len(core))
	for _, item := range core {
		keys = append(keys, item.key)
	}
	return ansi.Truncate(strings.Join(keys, " "), width, "")
}

func listHeading(th theme, label string, cursor, total int, more bool, panHint string) string {
	if total == 0 {
		return th.heading(label)
	}
	pos := min(max(cursor+1, 1), total)
	suffix := fmt.Sprintf(" · %d/%d", pos, total)
	if more {
		suffix += "+"
	}
	return th.heading(label) + th.mutedText(suffix+panHint)
}

func formatSummary(options []site.Format) string {
	if len(options) == 0 {
		return ""
	}
	labels := make([]string, 0, len(options))
	for _, f := range options {
		if label := strings.TrimSpace(safe(f.Label)); label != "" {
			labels = append(labels, label)
		}
	}
	return strings.Join(labels, " · ")
}

func progressLine(bytes, total int64) string {
	const mib = 1 << 20
	if total <= 0 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/mib)
	}
	fraction := min(1, float64(bytes)/float64(total))
	return fmt.Sprintf("%.0f%%  %.1f / %.1f MiB", 100*fraction, float64(bytes)/mib, float64(total)/mib)
}
