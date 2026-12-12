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

const bold = "\x1b[1m"
const dim = "\x1b[2m"
const cyan = "\x1b[36m"
const yellow = "\x1b[33m"
const reset = "\x1b[0m"

const activeRowMarker = bold + cyan + "▶ " + reset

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
	width := max(1, m.width-5)
	if ansi.StringWidth(before) >= width {
		before = "…" + ansi.Cut(before, ansi.StringWidth(before)-max(0, width-2), ansi.StringWidth(before))
	}
	return cyan + "> " + reset + safe(before) + "\x1b[7m " + reset + safe(after)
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
	width := max(1, m.width)
	active := m.displayPage()
	grant := safe(m.grantStatus())
	if active == menu {
		grant += i18n.T("  ·  Output ", "  ·  下载目录 ") + safe(m.cfg.OutputDir)
	}
	lines := []string{bold + cyan + ansi.Truncate("Flac Downloader", width, "…") + reset, dim + ansi.Truncate(grant, width, "…") + reset}
	bodyHeight := max(1, m.height-4)
	if active == queuePage {
		lines = append(lines, ansi.Truncate(m.queueHeading(width), width, "…"))
		bodyHeight = max(1, bodyHeight-1)
	}
	if m.bodyCache == nil {
		body := m.bodyView(active, width, bodyHeight)
		if len(body) > bodyHeight {
			body = body[len(body)-bodyHeight:]
		}
		for i, line := range body {
			body[i] = ansi.Truncate(line, width, "…")
		}
		m.bodyCache = body
	}
	lines = append(lines, m.bodyCache...)
	for len(lines) < m.height-2 {
		lines = append(lines, "")
	}
	queueSummary := m.queue.summary(width, m.statusNow)
	if m.quitting {
		queueSummary = i18n.T("Stopping downloads, keeping partial files…", "正在结束下载，保留暂存文件…")
	}
	lines = append(lines, dim+ansi.Truncate(queueSummary, width, "…")+reset, dim+globalHelp(active, width)+reset)
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}

func (m *Model) bodyView(active page, width, height int) []string {
	if active == queuePage {
		return m.queue.body(width, height)
	}
	var lines []string
	if m.maintenance {
		lines = append(lines, yellow+i18n.T("Site under maintenance", "站点维护中")+reset)
	}
	var entries []string
	help := i18n.T("Esc Back", "Esc 返回")
	switch active {
	case menu:
		entries = menuEntries()
		help = ""
	case query:
		label := m.source.String() + i18n.T(" Tracks", " 曲目")
		if m.albumMode {
			label = m.source.String() + i18n.T(" Albums", " 专辑")
		}
		lines = append(lines, label+i18n.T(" · Search keywords or paste URL", " · 搜索关键词或粘贴链接"), m.inputView())
		help = i18n.T("Enter Search  ·  Esc Back", "Enter 搜索  ·  Esc 返回")
	case loading:
		lines = append(lines, i18n.T("Querying site…", "正在查询站点…"))
		help = i18n.T("Esc Cancel", "Esc 取消")
	case tracks:
		label := m.source.String() + i18n.T(" Tracks", " 曲目")
		if m.topMode {
			label = i18n.T("Top Charts", "站点榜单")
		}
		lines = append(lines, label)
		help = listHelp(m.more)
	case albums:
		label := m.source.String() + i18n.T(" Albums", " 专辑")
		if m.source == "" {
			label = i18n.T("Qobuz Albums", "Qobuz 专辑")
		}
		lines = append(lines, label)
		help = listHelp(m.more)
	case albumTracks:
		label := safe(albumTitle(m.album))
		if m.album.Artist != "" {
			label += "  ·  " + safe(m.album.Artist)
		}
		if year := releaseYear(m.album); year != "—" {
			suffix := "  ·  " + year
			label = ansi.Truncate(label, max(0, width-ansi.StringWidth(suffix)), "…") + suffix
		}
		lines = append(lines, label)
		if opts := formatSummary(m.albumOptions()); opts != "" {
			lines = append(lines, dim+i18n.T("Formats: ", "可选音质：")+opts+reset)
		}
		help = i18n.T("Space Toggle  ·  a Select/Clear all  ·  Enter Formats  ·  Esc Back", "空格 选曲  ·  a 全选或清空  ·  Enter 选音质  ·  Esc 返回")
	case formats:
		lines = append(lines, i18n.T("Quality", "音质"))
		if len(m.candidates) == 1 {
			lines = append(lines, title(m.candidates[0]))
		} else {
			lines = append(lines, i18n.Tf("%d tracks selected", "已选择 %d 首", len(m.candidates)))
		}
		for _, f := range m.formats {
			entries = append(entries, safe(f.Label))
		}
		help = i18n.T("↑↓ Select  ·  Enter Enqueue  ·  Esc Back", "↑↓ 选择  ·  Enter 加入下载队列  ·  Esc 返回")
	}
	var grid table
	if active == m.page {
		grid = m.catalogTable()
	}
	if grid.maxPan(width) > 0 {
		help = i18n.T("←→ Pan table\n", "←→ 横移表格\n") + help
	}
	var helpLines []string
	if help != "" {
		helpLines = strings.Split(ansi.Wrap(help, width, ""), "\n")
	}
	status, note := m.status, m.note
	statusHeight := 0
	if status != "" || note != "" {
		statusHeight = 1
	}
	space := max(1, height-len(lines)-len(helpLines)-statusHeight)
	if len(grid.rows) > 0 {
		space = max(1, space-1)
	}
	if len(grid.rows) > 0 {
		lines = append(lines, grid.lines(m.cursor, space, width, m.tableScroll)...)
	} else if len(entries) > 0 {
		start := max(0, min(m.cursor-space+1, len(entries)-space))
		for i := start; i < min(len(entries), start+space); i++ {
			marker := "  "
			if i == m.cursor {
				marker = activeRowMarker
			}
			lines = append(lines, marker+entries[i])
		}
	} else if active == albums || active == tracks {
		lines = append(lines, i18n.T("No results found", "没有找到结果"))
	}
	if status != "" {
		lines = append(lines, yellow+safe(status)+reset)
	} else if note != "" {
		lines = append(lines, dim+safe(note)+reset)
	}
	for _, line := range helpLines {
		lines = append(lines, dim+line+reset)
	}
	return lines
}

func globalHelp(active page, width int) string {
	long := i18n.T("Tab Queue · q/Ctrl+C Quit", "Tab 下载队列 · q/Ctrl+C 退出")
	short := i18n.T("Tab Queue · q/^C Quit", "Tab 队列 · q/^C 退出")
	tiny := "Tab q/^C"
	switch active {
	case menu:
		long = i18n.T("↑↓ Select · Enter Confirm · Tab Queue · q/Ctrl+C Quit", "↑↓ 选择 · Enter 确认 · Tab 队列 · q/Ctrl+C 退出")
		short = i18n.T("Tab Queue · q/^C Quit", "Tab 队列 · q/^C 退出")
		tiny = "Tab q/^C"
	case query:
		long = i18n.T("Tab Queue · Ctrl+C Quit", "Tab 下载队列 · Ctrl+C 退出")
		short = i18n.T("Tab Queue · ^C Quit", "Tab 队列 · ^C 退出")
		tiny = "Tab ^C"
	}
	if ansi.StringWidth(long) <= width {
		return long
	}
	if ansi.StringWidth(short) <= width {
		return short
	}
	return ansi.Truncate(tiny, width, "")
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

func listHelp(more bool) string {
	if more {
		return i18n.T("↑↓ Select  ·  Enter Open  ·  n Next page  ·  Esc Back", "↑↓ 选择  ·  Enter 打开  ·  n 加载下一页  ·  Esc 返回")
	}
	return i18n.T("↑↓ Select  ·  Enter Open  ·  Esc Back", "↑↓ 选择  ·  Enter 打开  ·  Esc 返回")
}

func progressLine(bytes, total int64) string {
	const mib = 1 << 20
	if total <= 0 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/mib)
	}
	fraction := min(1, float64(bytes)/float64(total))
	return fmt.Sprintf("%.0f%%  %.1f / %.1f MiB", 100*fraction, float64(bytes)/mib, float64(total)/mib)
}
