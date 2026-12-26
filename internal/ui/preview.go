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
					{label: i18n.T("Formats", "可选音质"), value: formatSummary(m.albumOptions())},
				},
			}
		} else {
			card = trackPreviewCard(m.album.Tracks[real])
			if opts := formatSummary(m.albumOptions()); opts != "" {
				card.fields = append(card.fields, previewField{
					label: i18n.T("Formats", "可选音质"),
					value: opts,
				})
			}
		}
		return m.renderPreviewWithCover(card, width, height)

	case queuePage:
		real := m.realIndex(queuePage, m.queue.cursor)
		if real < 0 || real >= len(m.queue.sched.Jobs) {
			return renderPreviewCard(previewCard{
				title:    i18n.T("Download Queue", "下载队列"),
				subtitle: i18n.T("No download jobs", "暂无下载任务"),
			}, width, height, th)
		}
		return jobPreviewLines(m.queue.sched.Jobs[real], width, height, th)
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
	fields := make([]previewField, 0, 12)
	if !t.Available() {
		fields = append(fields, previewField{
			label: i18n.T("Availability", "可用性"),
			value: i18n.T("Unavailable in current region", "当前地区不可用"),
			tone:  toneWarn,
		})
	}
	fields = append(fields,
		previewField{label: i18n.T("Artist", "艺人"), value: t.Artist},
		previewField{label: i18n.T("Album", "专辑"), value: t.Album},
		previewField{label: i18n.T("Quality", "音质"), value: trackQuality(t)},
		previewField{label: i18n.T("Duration", "时长"), value: formatDuration(t.DurationMS)},
		previewField{label: i18n.T("Date", "日期"), value: date},
		previewField{label: i18n.T("Track", "曲序"), value: discTrack},
		previewField{label: i18n.T("Genre", "流派"), value: t.Genre},
		previewField{label: i18n.T("Label", "厂牌"), value: t.Label},
		previewField{label: i18n.T("Composer", "作曲"), value: t.Composer},
		previewField{label: i18n.T("Source", "来源"), value: t.Source.String()},
		previewField{label: "ISRC", value: t.ISRC},
		previewField{label: i18n.T("Advisory", "标识"), value: explicit, tone: toneWarn},
		previewField{label: i18n.T("Copyright", "版权"), value: t.Copyright, tone: toneMuted},
	)
	return previewCard{
		title:    t.Title,
		subtitle: t.Version,
		fields:   fields,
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
			{label: i18n.T("Quality", "音质"), value: qualityLabel(a.BitDepth, a.SamplingRate, a.Hires, a.Lossless)},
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

type modalLine struct {
	styled string
	width  int
}

// buildModalBox builds a unified popup box matching the `?` keybindings modal style
// (`╭─╮` / `│ │` / `├─┤` / `╰─╯` subtle accented borders, bold accent title, optional subtitle).
func buildModalBox(title, subtitle string, rows []modalLine, innerW, maxH int, th theme) ([]string, int) {
	innerW = max(1, innerW)
	topRule := "╭" + strings.Repeat("─", innerW+2) + "╮"
	botRule := "╰" + strings.Repeat("─", innerW+2) + "╯"
	padLine := func(styled string, rawW int) string {
		if gap := innerW - rawW; gap > 0 {
			styled += strings.Repeat(" ", gap)
		}
		return th.modalBorderText("│ ") + styled + th.modalBorderText(" │")
	}

	box := make([]string, 0, len(rows)+5)
	box = append(box, th.modalBorderText(topRule))
	tText := ansi.Truncate(title, innerW, "…")
	box = append(box, padLine(th.title(tText), ansi.StringWidth(tText)))
	if subtitle != "" && maxH >= 6 {
		sub := ansi.Truncate(subtitle, innerW, "…")
		box = append(box, padLine(th.mutedText(sub), ansi.StringWidth(sub)))
	}
	box = append(box, th.modalBorderText("├"+strings.Repeat("─", innerW+2)+"┤"))
	for _, r := range rows {
		if len(box)+1 >= maxH {
			break
		}
		box = append(box, padLine(r.styled, r.width))
	}
	box = append(box, th.modalBorderText(botRule))
	return box, innerW + 4
}

// overlayModal composites a modal box centered over base lines (leaving the underlying page visible around it).
func overlayModal(base, modal []string, boxW, padX, innerW, height int, noColor bool) []string {
	out := make([]string, height)
	for i := range height {
		if i < len(base) {
			out[i] = base[i]
		}
	}
	if len(modal) == 0 || height <= 0 {
		return out
	}
	leftCol := padX + max(0, (innerW-boxW)/2)
	topRow := max(0, (height-len(modal))/2)
	if topRow+len(modal) > height {
		topRow = max(0, height-len(modal))
	}
	reset := ansiReset
	if noColor {
		reset = ""
	}
	for i, mLine := range modal {
		row := topRow + i
		if row >= height {
			break
		}
		bg := out[row]
		leftPart := ansi.Cut(bg, 0, leftCol)
		if gap := leftCol - ansi.StringWidth(leftPart); gap > 0 {
			leftPart += strings.Repeat(" ", gap)
		}
		rightPart := ""
		if bgW := ansi.StringWidth(bg); leftCol+boxW < bgW {
			rightPart = ansi.Cut(bg, leftCol+boxW, bgW)
		}
		out[row] = leftPart + reset + mLine + reset + rightPart
	}
	return out
}

func (m *Model) formatModalBox(maxW, maxH int) ([]string, int) {
	th := m.theme
	modalTitle := i18n.T("Select Quality (Esc to cancel)", "选择音质（按 Esc 取消）")

	var subtitle string
	switch {
	case m.formatFromAlbum:
		subtitle = safe(albumTitle(m.album))
		if m.album.Artist != "" {
			subtitle += " · " + safe(m.album.Artist)
		}
		countLabel := i18n.Tf("%d tracks", "%d 首曲目", len(m.candidates))
		if subtitle != "" {
			subtitle += " · " + countLabel
		} else {
			subtitle = countLabel
		}
	case len(m.candidates) == 1:
		t := m.candidates[0]
		subtitle = safe(t.Title)
		if t.Artist != "" {
			subtitle += " · " + safe(t.Artist)
		}
		if t.Source != "" {
			subtitle += " · " + t.Source.String()
		}
	case len(m.candidates) > 1:
		subtitle = i18n.Tf("%d tracks selected", "已选择 %d 首曲目", len(m.candidates))
	}

	desiredInner := max(ansi.StringWidth(modalTitle), min(52, ansi.StringWidth(subtitle)))
	for i, f := range m.formats {
		rowText := safe(f.Label)
		if i < 9 {
			rowText = fmt.Sprintf("%d  %s", i+1, rowText)
		}
		desiredInner = max(desiredInner, ansi.StringWidth(rowText))
	}
	innerW := min(desiredInner, max(1, min(56, maxW-4)))

	chrome := 4
	if subtitle != "" && maxH >= 6 {
		chrome++
	}
	listSpace := max(1, maxH-chrome)

	var rows []modalLine
	if len(m.formats) == 0 {
		empty := ansi.Truncate(i18n.T("No formats available", "暂无可用音质"), innerW, "…")
		rows = append(rows, modalLine{styled: th.mutedText(empty), width: ansi.StringWidth(empty)})
	} else {
		cur := min(max(0, m.formatCursor), len(m.formats)-1)
		start := scrollWindow(cur, len(m.formats), listSpace, m.formatScrollOff)
		end := min(len(m.formats), start+listSpace)
		for i := start; i < end; i++ {
			lbl := safe(m.formats[i].Label)
			num := "   "
			if i < 9 {
				num = fmt.Sprintf("%d  ", i+1)
			}
			plain := ansi.Truncate(num+lbl, innerW, "…")
			if i == cur {
				if gap := innerW - ansi.StringWidth(plain); gap > 0 {
					plain += strings.Repeat(" ", gap)
				}
				rows = append(rows, modalLine{styled: th.selectedItem(plain), width: innerW})
			} else {
				lblBudget := max(0, innerW-ansi.StringWidth(num))
				truncLbl := ansi.Truncate(lbl, lblBudget, "…")
				styled := th.prompt(num) + truncLbl
				rows = append(rows, modalLine{styled: styled, width: ansi.StringWidth(num) + ansi.StringWidth(truncLbl)})
			}
		}
	}

	return buildModalBox(modalTitle, subtitle, rows, innerW, maxH, th)
}

func (m *Model) sourcePickModalBox(maxW, maxH int) ([]string, int) {
	th := m.theme
	modalTitle := i18n.T("Switch Source (Esc to cancel)", "切换来源（按 Esc 取消）")
	var subtitle string
	if !m.topMode && m.queryText != "" && !strings.Contains(m.queryText, "://") {
		subtitle = i18n.Tf("Re-search: %q", "自动重搜：%q", safe(m.queryText))
	}

	currentIdx := -1
	if !m.topMode {
		currentIdx = m.currentSearchTargetIndex()
	}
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
	topDesc := i18n.T("Regional & source charts", "按区域 / 源浏览热门榜单")
	if m.topMode {
		topDesc = i18n.T("current · ", "当前 · ") + topDesc
	}
	pickRows = append(pickRows, pickRow{
		label:   i18n.T("Top Charts", "站点榜单"),
		desc:    topDesc,
		current: m.topMode,
	})

	labelW := 0
	for _, r := range pickRows {
		labelW = max(labelW, ansi.StringWidth(r.label))
	}
	desiredInner := max(ansi.StringWidth(modalTitle), min(52, ansi.StringWidth(subtitle)))
	for i, r := range pickRows {
		num := fmt.Sprintf("%d  ", i+1)
		desiredInner = max(desiredInner, ansi.StringWidth(num)+labelW+3+ansi.StringWidth(r.desc))
	}
	innerW := min(desiredInner, max(1, min(60, maxW-4)))

	rows := make([]modalLine, 0, len(pickRows))
	cur := min(max(0, m.queryPickCursor), len(pickRows)-1)
	for i, r := range pickRows {
		pad := strings.Repeat(" ", max(0, labelW-ansi.StringWidth(r.label)))
		num := fmt.Sprintf("%d  ", i+1)
		raw := num + r.label + pad
		if ansi.StringWidth(raw)+3 < innerW {
			raw += "   " + r.desc
		}
		plain := ansi.Truncate(raw, innerW, "…")
		if i == cur {
			if gap := innerW - ansi.StringWidth(plain); gap > 0 {
				plain += strings.Repeat(" ", gap)
			}
			rows = append(rows, modalLine{styled: th.selectedItem(plain), width: innerW})
		} else {
			styledNum := th.prompt(num)
			styledLbl := r.label + pad
			if r.current {
				styledLbl = th.prompt(r.label) + pad
			}
			remW := max(0, innerW-ansi.StringWidth(num)-labelW-3)
			if remW > 0 {
				desc := ansi.Truncate(r.desc, remW, "…")
				rows = append(rows, modalLine{styled: styledNum + styledLbl + "   " + th.mutedText(desc), width: ansi.StringWidth(num) + labelW + 3 + ansi.StringWidth(desc)})
			} else {
				trunc := ansi.Truncate(styledNum+styledLbl, innerW, "…")
				rows = append(rows, modalLine{styled: trunc, width: ansi.StringWidth(trunc)})
			}
		}
	}
	return buildModalBox(modalTitle, subtitle, rows, innerW, maxH, th)
}

func (m *Model) quitModalBox(maxW, maxH int) ([]string, int) {
	th := m.theme
	modalTitle := i18n.T("Confirm Exit (Esc to cancel)", "确认退出（按 Esc 取消）")

	active, waiting := m.queue.unfinishedCounts()
	var parts []string
	if active > 0 {
		parts = append(parts, i18n.Tf("%d downloading", "%d 首正在下载", active))
	}
	if waiting > 0 {
		parts = append(parts, i18n.Tf("%d queued", "%d 首等待中", waiting))
	}
	summary := strings.Join(parts, " · ")
	if summary == "" {
		summary = i18n.T("Unfinished downloads in queue", "下载队列中仍有未完成任务")
	}
	note := i18n.T("Partial files will be kept for resume.", "未完成的文件将保留暂存以便下次续传。")

	options := []string{
		i18n.T("Continue downloading", "继续下载"),
		i18n.T("Stop & exit", "停止并退出"),
	}

	desiredInner := max(ansi.StringWidth(modalTitle), max(ansi.StringWidth(summary), ansi.StringWidth(note)))
	for i, opt := range options {
		desiredInner = max(desiredInner, ansi.StringWidth(fmt.Sprintf("%d  %s", i+1, opt)))
	}
	innerW := min(desiredInner, max(1, min(56, maxW-4)))

	var rows []modalLine
	sumText := ansi.Truncate(summary, innerW, "…")
	rows = append(rows, modalLine{styled: th.warnText(sumText), width: ansi.StringWidth(sumText)})
	if maxH >= 8 {
		noteText := ansi.Truncate(note, innerW, "…")
		rows = append(rows, modalLine{styled: th.mutedText(noteText), width: ansi.StringWidth(noteText)}, modalLine{})
	}
	for i, opt := range options {
		num := fmt.Sprintf("%d  ", i+1)
		plain := ansi.Truncate(num+opt, innerW, "…")
		if i == m.quitChoice {
			if gap := innerW - ansi.StringWidth(plain); gap > 0 {
				plain += strings.Repeat(" ", gap)
			}
			rows = append(rows, modalLine{styled: th.selectedItem(plain), width: innerW})
		} else {
			lblBudget := max(0, innerW-ansi.StringWidth(num))
			truncOpt := ansi.Truncate(opt, lblBudget, "…")
			styled := th.prompt(num) + truncOpt
			rows = append(rows, modalLine{styled: styled, width: ansi.StringWidth(num) + ansi.StringWidth(truncOpt)})
		}
	}
	return buildModalBox(modalTitle, "", rows, innerW, maxH, th)
}

func (m *Model) conflictModalBox(maxW, maxH int) ([]string, int) {
	th := m.theme
	modalTitle := i18n.T("File Exists (Esc to cancel)", "文件已存在（按 Esc 取消）")

	jobIdx := m.queue.findJobIndex(m.queue.confirmJobKey)
	if jobIdx < 0 {
		jobIdx = m.realIndex(queuePage, m.queue.cursor)
	}
	var conflictPath string
	if jobIdx >= 0 && jobIdx < len(m.queue.sched.Jobs) {
		job := &m.queue.sched.Jobs[jobIdx]
		if m.queue.confirmTrack >= 0 && m.queue.confirmTrack < len(job.Tracks) {
			conflictPath = safe(job.Tracks[m.queue.confirmTrack].ConflictPath)
		}
	}

	options := []struct {
		key  string
		desc string
	}{
		{"s", i18n.T("Skip this file", "跳过当前文件")},
		{"o", i18n.T("Overwrite this file", "覆盖当前文件")},
		{"S", i18n.T("Skip all in this job", "全部跳过（当前任务）")},
		{"O", i18n.T("Overwrite all in this job", "全部覆盖（当前任务）")},
		{"Esc", i18n.T("Cancel", "取消")},
	}

	keyW := 0
	for _, opt := range options {
		keyW = max(keyW, ansi.StringWidth(opt.key))
	}
	desiredInner := max(ansi.StringWidth(modalTitle), min(52, ansi.StringWidth(conflictPath)))
	for _, opt := range options {
		desiredInner = max(desiredInner, keyW+3+ansi.StringWidth(opt.desc))
	}
	innerW := min(desiredInner, max(1, min(56, maxW-4)))

	rows := make([]modalLine, 0, len(options))
	cur := min(max(0, m.queue.choice), len(options)-1)
	for i, opt := range options {
		kPad := opt.key + strings.Repeat(" ", max(0, keyW-ansi.StringWidth(opt.key)))
		plain := ansi.Truncate(kPad+"   "+opt.desc, innerW, "…")
		if i == cur {
			if gap := innerW - ansi.StringWidth(plain); gap > 0 {
				plain += strings.Repeat(" ", gap)
			}
			rows = append(rows, modalLine{styled: th.selectedItem(plain), width: innerW})
		} else {
			descBudget := max(0, innerW-keyW-3)
			truncDesc := ansi.Truncate(opt.desc, descBudget, "…")
			styled := th.prompt(kPad) + "   " + truncDesc
			rows = append(rows, modalLine{styled: styled, width: keyW + 3 + ansi.StringWidth(truncDesc)})
		}
	}
	return buildModalBox(modalTitle, conflictPath, rows, innerW, maxH, th)
}

func (m *Model) queueActionModalBox(maxW, maxH int) ([]string, int) {
	th := m.theme
	var modalTitle, subtitle, summary, note string
	var options []string

	if m.queue.actionConfirm == queueActionDeleteJob {
		modalTitle = i18n.T("Delete Job (Esc to cancel)", "删除任务（按 Esc 取消）")
		completedJob := false
		if idx := m.queue.findJobIndex(m.queue.actionJobKey); idx >= 0 && idx < len(m.queue.sched.Jobs) {
			job := m.queue.sched.Jobs[idx]
			subtitle = safe(jobDisplayName(job))
			completedJob = job.State() == completed
		}
		if completedJob {
			summary = i18n.T("Remove this completed job from the queue list.", "将从任务列表中删除此已完成任务。")
			note = i18n.T("Downloaded audio files will NOT be deleted.", "已下载到本地的音频文件不会被删除。")
		} else {
			summary = i18n.T("Stop job and clean unfinished temporary files.", "将停止任务并清理未完成的临时文件（.part / 恢复记录）。")
			note = i18n.T("Already downloaded audio files will NOT be deleted.", "已下载完成的音频文件不会被删除。")
		}
		options = []string{
			i18n.T("Cancel", "取消"),
			i18n.T("Delete job", "确认删除"),
		}
	}

	desiredInner := max(ansi.StringWidth(modalTitle), max(ansi.StringWidth(summary), ansi.StringWidth(note)))
	if subtitle != "" {
		desiredInner = max(desiredInner, min(52, ansi.StringWidth(subtitle)))
	}
	for i, opt := range options {
		desiredInner = max(desiredInner, ansi.StringWidth(fmt.Sprintf("%d  %s", i+1, opt)))
	}
	innerW := min(desiredInner, max(1, min(56, maxW-4)))

	var rows []modalLine
	sumText := ansi.Truncate(summary, innerW, "…")
	rows = append(rows, modalLine{styled: th.warnText(sumText), width: ansi.StringWidth(sumText)})
	if maxH >= 8 {
		noteText := ansi.Truncate(note, innerW, "…")
		rows = append(rows, modalLine{styled: th.mutedText(noteText), width: ansi.StringWidth(noteText)}, modalLine{})
	}
	for i, opt := range options {
		num := fmt.Sprintf("%d  ", i+1)
		plain := ansi.Truncate(num+opt, innerW, "…")
		if i == m.queue.actionChoice {
			if gap := innerW - ansi.StringWidth(plain); gap > 0 {
				plain += strings.Repeat(" ", gap)
			}
			rows = append(rows, modalLine{styled: th.selectedItem(plain), width: innerW})
		} else {
			lblBudget := max(0, innerW-ansi.StringWidth(num))
			truncOpt := ansi.Truncate(opt, lblBudget, "…")
			styled := th.prompt(num) + truncOpt
			rows = append(rows, modalLine{styled: styled, width: ansi.StringWidth(num) + ansi.StringWidth(truncOpt)})
		}
	}
	return buildModalBox(modalTitle, subtitle, rows, innerW, maxH, th)
}

func (m *Model) helpModalBox(active page, maxW, maxH int) ([]string, int) {
	th := m.theme
	entries := []helpEntry{
		{"j / k / ↑ / ↓", i18n.T("Move cursor", "上下移动")},
		{"g g / G", i18n.T("Jump to top / bottom", "跳到首行 / 末行")},
		{"Ctrl+u / Ctrl+d", i18n.T("Half-page up / down", "半页上翻 / 下翻")},
		{"Enter", i18n.T("Open / Confirm", "进入 / 确认")},
		{"Esc", i18n.T("Back / Cancel / Clear filter", "返回 / 取消 / 清除筛选")},
	}
	if m.formatOpen && active != queuePage {
		entries = append(entries,
			helpEntry{"1-9", i18n.T("Quick pick quality", "数字直选音质")},
		)
	} else {
		switch active {
		case tracks, albums:
			if active == tracks && m.topMode {
				entries = append(entries,
					helpEntry{"h / l / ← / → / 1-9", i18n.T("Switch region / source", "切换区域 / 源")},
				)
			} else {
				entries = append(entries,
					helpEntry{"h / l / ← / → / [ / ]", i18n.T("Prev / Next page", "上一页 / 下一页")},
				)
			}
			if active == tracks {
				entries = append(entries,
					helpEntry{"Space / v / a / u", i18n.T("Multi-select tracks", "多选曲目批量入队")},
					helpEntry{"gb / ga / gh", i18n.T("Album / Artist / Home", "搜所属专辑 / 搜同艺人 / 回首页")},
				)
			} else {
				entries = append(entries,
					helpEntry{"ga / gh", i18n.T("Search artist / Go home", "搜同艺人 / 一键回首页")},
				)
			}
			entries = append(entries,
				helpEntry{"Ctrl+S / S", i18n.T("Switch source & re-search", "原地切源并重搜")},
				helpEntry{"y", i18n.T("Copy link (OSC 52)", "复制链接（OSC 52）")},
				helpEntry{"/", i18n.T("Live local filter", "页内实时筛选")},
			)
			if m.cfg.PreferPolicy != "" {
				entries = append(entries, helpEntry{"Shift+Enter / d", i18n.T("Download with prefer_policy", "按偏好音质直接下载")})
			}
			if !m.layout().split {
				entries = append(entries, helpEntry{"i", i18n.T("Show details", "查看详情")})
			}
		case albumTracks:
			entries = append(entries,
				helpEntry{"Space", i18n.T("Toggle track & advance", "选曲并下移")},
				helpEntry{"v", i18n.T("Visual range select", "区间连续选曲")},
				helpEntry{"a / u", i18n.T("Toggle all / Clear all", "全选切换 / 清空")},
				helpEntry{"ga / gh", i18n.T("Search artist / Go home", "搜同艺人 / 一键回首页")},
				helpEntry{"y", i18n.T("Copy link (OSC 52)", "复制链接（OSC 52）")},
				helpEntry{"/", i18n.T("Live local filter", "页内实时筛选")},
			)
			if m.cfg.PreferPolicy != "" {
				entries = append(entries, helpEntry{"Shift+Enter / d", i18n.T("Download with prefer_policy", "按偏好音质直接下载")})
			}
			if !m.layout().split {
				entries = append(entries, helpEntry{"i", i18n.T("Show details", "查看详情")})
			}
		case detailPage:
			if m.detailBack == tracks {
				entries = append(entries,
					helpEntry{"gb / ga / gh", i18n.T("Album / Artist / Home", "搜所属专辑 / 搜同艺人 / 回首页")},
				)
			} else {
				entries = append(entries,
					helpEntry{"ga / gh", i18n.T("Search artist / Go home", "搜同艺人 / 一键回首页")},
				)
			}
			entries = append(entries,
				helpEntry{"y", i18n.T("Copy link (OSC 52)", "复制链接（OSC 52）")},
				helpEntry{"i / Esc", i18n.T("Back to list", "返回列表")},
			)
		case queuePage:
			entries = append(entries,
				helpEntry{"/", i18n.T("Filter queue jobs", "筛选队列任务")},
				helpEntry{"y / o", i18n.T("Copy path / Open folder", "复制路径 / 打开目录")},
				helpEntry{"x / r / R", i18n.T("Cancel / Retry / Retry all", "取消 / 重试 / 全部重试")},
				helpEntry{"Backspace / c", i18n.T("Delete job / Clear completed", "删除任务 / 清空已完成")},
				helpEntry{"Enter / s / o / S / O", i18n.T("Resolve conflict (Skip/Overwrite/All)", "处理同名（跳过/覆盖/全部）")},
			)
		}
	}
	entries = append(entries,
		helpEntry{"s", i18n.T("Global search", "全局搜索")},
		helpEntry{"Tab", i18n.T("Toggle download queue", "切换下载队列")},
		helpEntry{"Ctrl+R", i18n.T("Reload config.yaml", "热重载配置")},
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
	innerW := min(max(rowW, ansi.StringWidth(title)), max(1, maxW-4))

	rows := make([]modalLine, 0, len(entries))
	for _, e := range entries {
		kPad := e.key + strings.Repeat(" ", max(0, keyW-ansi.StringWidth(e.key)))
		descMax := max(1, innerW-keyW-3)
		desc := ansi.Truncate(e.desc, descMax, "…")
		line := th.prompt(kPad) + "   " + desc
		rows = append(rows, modalLine{styled: line, width: keyW + 3 + ansi.StringWidth(desc)})
	}
	return buildModalBox(title, "", rows, innerW, maxH, th)
}
