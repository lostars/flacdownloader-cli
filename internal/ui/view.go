package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/site"
)

const bold = "\x1b[1m"
const dim = "\x1b[2m"
const cyan = "\x1b[36m"
const yellow = "\x1b[33m"
const reset = "\x1b[0m"

const activeRowMarker = bold + cyan + "▶ " + reset

const credentialAlbumURL = "https://flacdownloader.com/zh/album?id=u91p0gl08esda"

var menuEntries = []string{"Qobuz 曲目", "TIDAL 曲目", "Deezer 曲目", "Qobuz 专辑", "站点榜单"}

func safe(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) && r != '\u200d' {
			return ' '
		}
		return r
	}, value)
}

func (m *Model) inputView() string {
	input := m.activeInput()
	before, after := string(input.value[:input.at]), string(input.value[input.at:])
	if m.credentialOpen {
		before = strings.Repeat("•", input.at)
		after = strings.Repeat("•", len(input.value)-input.at)
	}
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
		grant += "  ·  下载目录 " + safe(m.cfg.OutputDir)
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
		queueSummary = "正在结束下载，保留暂存文件…"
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
		lines = append(lines, yellow+"站点维护中"+reset)
	}
	var entries []string
	help := "Esc 返回"
	switch active {
	case menu:
		entries = menuEntries
		help = ""
	case query:
		label := m.source.String() + " 曲目"
		if m.albumMode {
			label = "Qobuz 专辑"
		}
		lines = append(lines, label+" · 搜索关键词或粘贴链接", m.inputView())
		help = "Enter 搜索  ·  Esc 返回"
	case credential:
		lines = append(lines, "站点凭证 fd_sp")
		for _, step := range []string{
			"在浏览器打开专辑详情，按页面提示完成验证。",
			credentialAlbumURL,
			"打开开发者工具 → 应用 → 本地存储，复制 flacdownloader.com 的 fd_sp 并粘贴。",
		} {
			lines = append(lines, strings.Split(ansi.Hardwrap(step, width, true), "\n")...)
		}
		lines = append(lines, m.inputView())
		help = "Enter 保存  ·  Esc 返回"
	case directory:
		lines = append(lines, "下载目录", m.inputView())
		help = "Enter 保存  ·  Esc 返回"
	case loading:
		lines = append(lines, "正在查询站点…")
		help = "Esc 取消"
	case tracks:
		label := m.source.String() + " 曲目"
		if m.topMode {
			label = "站点榜单"
		}
		lines = append(lines, label)
		help = listHelp(m.more)
	case albums:
		lines = append(lines, "Qobuz 专辑")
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
		help = "空格 选曲  ·  a 全选或清空  ·  Enter 选音质  ·  Esc 返回"
	case formats:
		lines = append(lines, "音质")
		if len(m.candidates) == 1 {
			lines = append(lines, title(m.candidates[0]))
		} else {
			lines = append(lines, fmt.Sprintf("已选择 %d 首", len(m.candidates)))
		}
		for _, f := range m.formats {
			entries = append(entries, safe(f.Label))
		}
		help = "↑↓ 选择  ·  Enter 加入下载队列  ·  Esc 返回"
	}
	var grid table
	if active == m.page {
		grid = m.catalogTable()
	}
	if grid.maxPan(width) > 0 {
		help = "←→ 横移表格\n" + help
	}
	var helpLines []string
	if help != "" {
		helpLines = strings.Split(ansi.Wrap(help, width, ""), "\n")
	}
	status, note := m.status, m.note
	if active == credential {
		status, note = m.credentialStatus, ""
	}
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
		lines = append(lines, "没有找到结果")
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
	long := "Tab 下载队列 · u 更新凭证 · q/Ctrl+C 退出"
	short := "Tab 队列 · u 凭证 · q/^C 退出"
	tiny := "Tab u q/^C"
	switch active {
	case menu:
		long = "↑↓ 选择 · Enter 确认 · Tab 队列 · u 更新凭证 · d 下载目录 · q/Ctrl+C 退出"
		short = "Tab 队列 · u 凭证 · d 目录 · q/^C 退出"
		tiny = "Tab u d q/^C"
	case query, directory, credential:
		long = "Tab 下载队列 · q/Ctrl+C 退出"
		short = "Tab 队列 · q/^C 退出"
		tiny = "Tab q/^C"
	}
	if ansi.StringWidth(long) <= width {
		return long
	}
	if ansi.StringWidth(short) <= width {
		return short
	}
	return ansi.Truncate(tiny, width, "")
}

func listHelp(more bool) string {
	if more {
		return "↑↓ 选择  ·  Enter 打开  ·  n 加载下一页  ·  Esc 返回"
	}
	return "↑↓ 选择  ·  Enter 打开  ·  Esc 返回"
}

func progressLine(bytes, total int64, width int) string {
	const mib = 1 << 20
	if total <= 0 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/mib)
	}
	fraction := min(1, float64(bytes)/float64(total))
	if width < 36 {
		return fmt.Sprintf("%.0f%%  %.1f MiB", 100*fraction, float64(bytes)/mib)
	}
	size := min(30, width-28)
	filled := int(fraction * float64(size))
	return cyan + strings.Repeat("━", filled) + dim + strings.Repeat("─", size-filled) + reset +
		fmt.Sprintf("  %.1f / %.1f MiB", float64(bytes)/mib, float64(total)/mib)
}
