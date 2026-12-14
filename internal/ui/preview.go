package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type previewField struct {
	label string
	value string
	tone  cellTone
}

type previewCard struct {
	title    string
	subtitle string
	subTone  cellTone
	fields   []previewField
	extra    []string
}

func formatDuration(ms int) string {
	if ms <= 0 {
		return ""
	}
	secs := (ms + 500) / 1000
	if secs >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", secs/3600, (secs%3600)/60, secs%60)
	}
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func wrapPlain(text string, width int) []string {
	text = strings.TrimSpace(safe(text))
	if text == "" || width <= 0 {
		return nil
	}
	return strings.Split(ansi.Hardwrap(text, width, true), "\n")
}

func renderPreviewCard(card previewCard, width, height int, th theme) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	var lines []string
	if titleLines := wrapPlain(card.title, width); len(titleLines) > 0 {
		for i, line := range titleLines {
			if i >= 2 {
				break
			}
			lines = append(lines, th.heading(ansi.Truncate(line, width, "…")))
		}
	}
	if card.subtitle != "" {
		sub := ansi.Truncate(safe(card.subtitle), width, "…")
		if style := th.toneStyle(card.subTone); style != "" {
			lines = append(lines, th.paint(style, sub))
		} else {
			lines = append(lines, th.mutedText(sub))
		}
	}
	var nonEmpty []previewField
	labelW := 0
	for _, f := range card.fields {
		if strings.TrimSpace(f.value) == "" {
			continue
		}
		nonEmpty = append(nonEmpty, f)
		labelW = max(labelW, ansi.StringWidth(f.label))
	}
	if len(lines) > 0 && (len(nonEmpty) > 0 || len(card.extra) > 0) {
		lines = append(lines, "")
	}
	labelW = min(labelW, max(4, width/3))
	valW := max(1, width-labelW-2)
	for _, f := range nonEmpty {
		if len(lines) >= height {
			break
		}
		lbl := ansi.Truncate(f.label, labelW, "")
		pad := strings.Repeat(" ", max(0, labelW-ansi.StringWidth(lbl)))
		wrapped := wrapPlain(f.value, valW)
		for i, part := range wrapped {
			if len(lines) >= height {
				break
			}
			styledVal := part
			if style := th.toneStyle(f.tone); style != "" {
				styledVal = th.paint(style, part)
			}
			if i == 0 {
				lines = append(lines, th.mutedText(lbl+pad)+"  "+styledVal)
			} else {
				lines = append(lines, strings.Repeat(" ", labelW+2)+styledVal)
			}
		}
	}
	if len(card.extra) > 0 && len(lines) < height {
		if len(nonEmpty) > 0 && len(lines)+1 < height {
			lines = append(lines, "")
		}
		for _, line := range card.extra {
			if len(lines) >= height {
				break
			}
			lines = append(lines, ansi.Truncate(line, width, "…"))
		}
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func (m *Model) renderPreviewWithCover(card previewCard, width, height int) []string {
	coverLines := m.activeCoverLines(width, height)
	cardHeight := height
	if len(coverLines) > 0 {
		cardHeight = max(0, height-len(coverLines)-1)
	}
	if m.debug {
		card.fields = append(card.fields, previewField{
			label: i18n.T("Cover", "封面"),
			value: m.coverDebugStatus(width, height),
			tone:  toneMuted,
		})
	}
	textLines := renderPreviewCard(card, width, cardHeight, m.theme)
	if len(coverLines) == 0 {
		return textLines
	}
	out := make([]string, 0, len(coverLines)+1+len(textLines))
	out = append(out, coverLines...)
	if len(textLines) > 0 && len(out) < height {
		out = append(out, "")
		out = append(out, textLines...)
	}
	if len(out) > height {
		out = out[:height]
	}
	return out
}

func (m *Model) previewPane(active page, width, height int) []string {
	th := m.theme
	switch active {
	case tracks:
		real := m.realIndex(tracks, m.cursor)
		if real < 0 || real >= len(m.tracks) {
			return renderPreviewCard(previewCard{title: i18n.T("No Track Selected", "未选中曲目")}, width, height, th)
		}
		return m.renderPreviewWithCover(trackPreviewCard(m.tracks[real]), width, height)

	case albums:
		real := m.realIndex(albums, m.cursor)
		if real < 0 || real >= len(m.albums) {
			return renderPreviewCard(previewCard{title: i18n.T("No Album Selected", "未选中专辑")}, width, height, th)
		}
		return m.renderPreviewWithCover(albumPreviewCard(m.albums[real]), width, height)

	case albumTracks:
		real := m.realIndex(albumTracks, m.cursor)
		var card previewCard
		if real < 0 || real >= len(m.album.Tracks) {
			card = previewCard{
				title:    albumTitle(m.album),
				subtitle: m.album.Artist,
				fields: []previewField{
					{label: i18n.T("Formats", "可选音质"), value: formatSummary(m.albumOptions()), tone: toneAccent},
				},
			}
		} else {
			card = trackPreviewCard(m.album.Tracks[real])
			if opts := formatSummary(m.albumOptions()); opts != "" {
				card.fields = append(card.fields, previewField{
					label: i18n.T("Formats", "可选音质"),
					value: opts,
					tone:  toneAccent,
				})
			}
		}
		return m.renderPreviewWithCover(card, width, height)

	case formats:
		titleText := i18n.T("Quality", "音质")
		if m.cursor >= 0 && m.cursor < len(m.formats) {
			titleText = m.formats[m.cursor].Label
		}
		var sub string
		var fields []previewField
		if len(m.candidates) == 1 {
			t := m.candidates[0]
			sub = t.Title
			fields = []previewField{
				{label: i18n.T("Artist", "艺人"), value: t.Artist},
				{label: i18n.T("Album", "专辑"), value: t.Album},
				{label: i18n.T("Source", "来源"), value: t.Source.String()},
				{label: i18n.T("Output", "下载目录"), value: m.cfg.OutputDir},
			}
		} else {
			sub = i18n.Tf("%d tracks selected", "已选择 %d 首曲目", len(m.candidates))
			fields = []previewField{
				{label: i18n.T("Album", "专辑"), value: albumTitle(m.album)},
				{label: i18n.T("Artist", "艺人"), value: m.album.Artist},
				{label: i18n.T("Output", "下载目录"), value: m.cfg.OutputDir},
			}
		}
		return renderPreviewCard(previewCard{title: titleText, subtitle: sub, fields: fields}, width, height, th)

	case queuePage:
		real := m.realIndex(queuePage, m.queue.cursor)
		if real < 0 || real >= len(m.queue.items) {
			return renderPreviewCard(previewCard{
				title:    i18n.T("Download Queue", "下载队列"),
				subtitle: i18n.T("No download jobs", "暂无下载任务"),
			}, width, height, th)
		}
		return m.queue.items[real].previewLines(width, height, th)
	}
	return nil
}

func trackPreviewCard(t site.Track) previewCard {
	var discTrack string
	if t.TrackNumber > 0 {
		if t.DiscNumber > 1 || t.DiscTotal > 1 {
			discTrack = fmt.Sprintf("%d-%02d", max(1, t.DiscNumber), t.TrackNumber)
		} else {
			discTrack = fmt.Sprintf("%02d", t.TrackNumber)
		}
		if t.TrackTotal > 0 {
			discTrack += fmt.Sprintf(" / %d", t.TrackTotal)
		}
	}
	date := strings.TrimSpace(t.Date)
	if date == "" {
		date = strings.TrimSpace(t.ReleaseDate)
	}
	explicit := ""
	if t.Explicit {
		explicit = "Explicit"
	}
	return previewCard{
		title:    t.Title,
		subtitle: t.Version,
		fields: []previewField{
			{label: i18n.T("Artist", "艺人"), value: t.Artist},
			{label: i18n.T("Album", "专辑"), value: t.Album},
			{label: i18n.T("Quality", "音质"), value: trackQuality(t), tone: qualityTone(t.BitDepth, t.SamplingRate, t.Hires, t.Lossless)},
			{label: i18n.T("Duration", "时长"), value: formatDuration(t.DurationMS)},
			{label: i18n.T("Date", "日期"), value: date},
			{label: i18n.T("Track", "曲序"), value: discTrack},
			{label: i18n.T("Genre", "流派"), value: t.Genre},
			{label: i18n.T("Label", "厂牌"), value: t.Label},
			{label: i18n.T("Composer", "作曲"), value: t.Composer},
			{label: i18n.T("Source", "来源"), value: t.Source.String()},
			{label: "ISRC", value: t.ISRC},
			{label: i18n.T("Advisory", "标识"), value: explicit, tone: toneWarn},
			{label: i18n.T("Copyright", "版权"), value: t.Copyright, tone: toneMuted},
		},
	}
}

func albumPreviewCard(a site.Album) previewCard {
	count := max(a.TrackCount, len(a.Tracks))
	tracksText := ""
	if count == 1 {
		tracksText = i18n.T("1 track", "1 首")
	} else if count > 1 {
		tracksText = i18n.Tf("%d tracks", "%d 首", count)
	}
	if tracksText != "" && a.DiscCount > 1 {
		tracksText += i18n.Tf(" · %d discs", " · %d 碟", a.DiscCount)
	}
	date := strings.TrimSpace(a.Date)
	if date == "" {
		date = string(a.Year)
	}
	explicit := ""
	if a.Explicit {
		explicit = "Explicit"
	}
	return previewCard{
		title:    a.Title,
		subtitle: a.Version,
		fields: []previewField{
			{label: i18n.T("Artist", "艺人"), value: a.Artist},
			{label: i18n.T("Quality", "音质"), value: qualityLabel(a.BitDepth, a.SamplingRate, a.Hires, a.Lossless), tone: qualityTone(a.BitDepth, a.SamplingRate, a.Hires, a.Lossless)},
			{label: i18n.T("Date", "日期"), value: date},
			{label: i18n.T("Tracks", "曲目"), value: tracksText},
			{label: i18n.T("Genre", "流派"), value: a.Genre},
			{label: i18n.T("Label", "厂牌"), value: a.Label},
			{label: i18n.T("Source", "来源"), value: a.Source.String()},
			{label: "UPC", value: a.UPC},
			{label: i18n.T("Advisory", "标识"), value: explicit, tone: toneWarn},
			{label: i18n.T("Copyright", "版权"), value: a.Copyright, tone: toneMuted},
		},
	}
}

func joinPanes(left, right []string, leftW, rightW, height int, th theme) []string {
	sep := th.sep()
	contentRows := min(height, max(len(left), len(right)))
	out := make([]string, contentRows)
	for i := range contentRows {
		var l, r string
		if i < len(left) {
			l = ansi.Truncate(left[i], leftW, "…")
		}
		if pad := leftW - ansi.StringWidth(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		if i < len(right) {
			r = ansi.Truncate(right[i], rightW, "…")
		}
		out[i] = l + sep + r
	}
	return out
}

type helpEntry struct {
	key, desc string
}

func (m *Model) helpOverlay(active page, width, height int) []string {
	th := m.theme
	entries := []helpEntry{
		{"j / k / ↑ / ↓", i18n.T("Move cursor", "上下移动")},
		{"g g / G", i18n.T("Jump to top / bottom", "跳到首行 / 末行")},
		{"Ctrl+u / Ctrl+d", i18n.T("Half-page up / down", "半页上翻 / 下翻")},
		{"l / → / Enter", i18n.T("Open / Confirm", "进入 / 确认")},
		{"h / ← / Esc", i18n.T("Back / Clear filter", "返回 / 清除筛选")},
	}
	switch active {
	case tracks, albums:
		if active == tracks && m.topMode {
			entries = append(entries,
				helpEntry{"p / n / [ / ] / 1-9", i18n.T("Switch region / source", "切换区域 / 源")},
			)
		} else {
			entries = append(entries,
				helpEntry{"p / n / [ / ]", i18n.T("Prev / Next page", "上一页 / 下一页")},
			)
		}
		entries = append(entries,
			helpEntry{"/", i18n.T("Live local filter", "页内实时筛选")},
			helpEntry{"H / L", i18n.T("Pan wide columns", "表格横向平移")},
		)
	case albumTracks:
		entries = append(entries,
			helpEntry{"Space", i18n.T("Toggle track & advance", "选曲并下移")},
			helpEntry{"v", i18n.T("Visual range select", "区间连续选曲")},
			helpEntry{"a / u", i18n.T("Toggle all / Clear all", "全选切换 / 清空")},
			helpEntry{"/", i18n.T("Live local filter", "页内实时筛选")},
		)
	case queuePage:
		entries = append(entries,
			helpEntry{"/", i18n.T("Filter queue jobs", "筛选队列任务")},
			helpEntry{"x / r", i18n.T("Cancel / Retry job", "取消 / 重试任务")},
			helpEntry{"Enter / s / o", i18n.T("Resolve conflict (Skip/Overwrite)", "处理同名（跳过/覆盖）")},
		)
	}
	entries = append(entries,
		helpEntry{"s", i18n.T("Global search", "全局搜索")},
		helpEntry{"w / Tab", i18n.T("Toggle download queue", "切换下载队列")},
		helpEntry{"? / q / Ctrl+C", i18n.T("Help / Quit", "帮助 / 退出")},
	)

	keyW := 0
	rowW := 0
	for _, e := range entries {
		keyW = max(keyW, ansi.StringWidth(e.key))
	}
	for _, e := range entries {
		rowW = max(rowW, keyW+3+ansi.StringWidth(e.desc))
	}
	title := i18n.T("Keybindings (? / Esc to close)", "快捷键说明（按 ? 或 Esc 关闭）")
	innerW := min(max(rowW, ansi.StringWidth(title)), max(10, width-4))

	box := make([]string, 0, len(entries)+4)
	topRule := "┌" + strings.Repeat("─", innerW+2) + "┐"
	botRule := "└" + strings.Repeat("─", innerW+2) + "┘"
	padLine := func(styled string, rawW int) string {
		if gap := innerW - rawW; gap > 0 {
			styled += strings.Repeat(" ", gap)
		}
		return th.mutedText("│ ") + styled + th.mutedText(" │")
	}
	box = append(box, th.mutedText(topRule))
	tText := ansi.Truncate(title, innerW, "…")
	box = append(box, padLine(th.title(tText), ansi.StringWidth(tText)))
	box = append(box, th.mutedText("├"+strings.Repeat("─", innerW+2)+"┤"))
	for _, e := range entries {
		if len(box)+1 >= height {
			break
		}
		kPad := e.key + strings.Repeat(" ", max(0, keyW-ansi.StringWidth(e.key)))
		descMax := max(1, innerW-keyW-3)
		desc := ansi.Truncate(e.desc, descMax, "…")
		line := th.prompt(kPad) + "   " + desc
		box = append(box, padLine(line, keyW+3+ansi.StringWidth(desc)))
	}
	box = append(box, th.mutedText(botRule))

	boxW := innerW + 4
	leftPad := strings.Repeat(" ", max(0, (width-boxW)/2))
	topPad := max(0, (height-len(box))/2)
	out := make([]string, 0, height)
	for range topPad {
		out = append(out, "")
	}
	for _, line := range box {
		if len(out) >= height {
			break
		}
		out = append(out, leftPad+line)
	}
	return out
}
