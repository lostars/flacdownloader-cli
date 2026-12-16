package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
)

func (m *Model) queueKey(key tea.KeyPressMsg) tea.Cmd {
	q := &m.queue
	k := key.String()
	if k != "g" {
		m.pendingG = false
	}
	count := m.visibleCount(queuePage)
	real := m.realIndex(queuePage, q.cursor)
	if q.actionConfirm != queueActionNone {
		switch k {
		case "up", "k", "left":
			q.actionChoice = 0
		case "down", "j", "right":
			q.actionChoice = 1
		case "1", "n":
			q.actionConfirm = queueActionNone
		case "2", "y":
			action, jobKey := q.actionConfirm, q.actionJobKey
			q.actionConfirm = queueActionNone
			if action == queueActionClearCompleted {
				return m.clearCompletedJobs()
			}
			return m.deleteJobByKey(jobKey)
		case "enter":
			confirm := q.actionChoice == 1
			action, jobKey := q.actionConfirm, q.actionJobKey
			q.actionConfirm = queueActionNone
			if confirm {
				if action == queueActionClearCompleted {
					return m.clearCompletedJobs()
				}
				return m.deleteJobByKey(jobKey)
			}
		}
		return nil
	}
	if q.confirming {
		jobIdx := q.findJobIndex(q.confirmJobKey)
		if jobIdx < 0 || jobIdx >= len(q.items) {
			jobIdx = real
		}
		if jobIdx < 0 || jobIdx >= len(q.items) {
			q.confirming = false
			return nil
		}
		job := &q.items[jobIdx]
		resolve := func(overwrite, applyAll bool) {
			if applyAll {
				if overwrite {
					job.conflictPolicy = conflictOverwriteAll
				} else {
					job.conflictPolicy = conflictSkipAll
				}
				for i := range job.tracks {
					t := &job.tracks[i]
					if t.reply != nil {
						t.reply <- overwrite
						t.reply, t.conflictPath = nil, ""
						q.rev++
					}
				}
				q.confirming = false
				return
			}
			if q.confirmTrack >= 0 && q.confirmTrack < len(job.tracks) {
				track := &job.tracks[q.confirmTrack]
				if track.reply != nil {
					track.reply <- overwrite
					track.reply, track.conflictPath = nil, ""
					q.rev++
				}
			}
			q.confirming = false
		}
		switch k {
		case "up", "left", "k":
			q.choice = max(0, q.choice-1)
		case "down", "right", "j":
			q.choice = min(4, q.choice+1)
		case "home", "g":
			q.choice = 0
		case "end", "G":
			q.choice = 4
		case "s", "1":
			resolve(false, false)
		case "o", "2":
			resolve(true, false)
		case "S", "3":
			resolve(false, true)
		case "O", "4":
			resolve(true, true)
		case "5":
			q.confirming = false
		case "enter":
			if q.choice == 4 {
				q.confirming = false
				return nil
			}
			resolve(q.choice == 1 || q.choice == 3, q.choice >= 2)
		case "x":
			return m.cancelJob(jobIdx)
		}
		return nil
	}

	halfPage := max(1, (m.height-4)/2)
	move := func(next int) {
		if count <= 0 {
			q.cursor = 0
			return
		}
		q.cursor = min(max(0, next), count-1)
	}
	switch k {
	case "/":
		if len(q.items) > 0 {
			m.filterActive = true
			runes := []rune(m.filterQuery)
			m.filterInput = textInput{value: runes, at: len(runes)}
		}
		return nil
	case "g":
		if m.pendingG {
			m.pendingG = false
			move(0)
		} else {
			m.pendingG = true
		}
		return nil
	case "G":
		move(count - 1)
	case "up", "k":
		move(q.cursor - 1)
	case "down", "j":
		move(q.cursor + 1)
	case "ctrl+u":
		move(q.cursor - halfPage)
	case "ctrl+d":
		move(q.cursor + halfPage)
	case "pgup":
		move(q.cursor - max(1, m.height-10))
	case "pgdown":
		move(q.cursor + max(1, m.height-10))
	case "home":
		move(0)
	case "end":
		move(count - 1)
	case "enter":
		if real >= 0 && real < len(q.items) {
			if i := q.items[real].pendingConflict(); i >= 0 {
				q.confirming, q.choice = true, 0
				q.confirmJobKey = q.items[real].jobKey(real)
				q.confirmTrack = i
			}
		}
	case "x":
		if real >= 0 && real < len(q.items) {
			return m.cancelJob(real)
		}
	case "r":
		if real >= 0 && real < len(q.items) {
			return m.retryJob(real)
		}
	case "R":
		return m.retryAllJobs()
	case "c":
		if q.completedCount() == 0 {
			return m.showToast(i18n.T("No completed jobs to clear", "没有可清空的已完成任务"))
		}
		q.actionConfirm = queueActionClearCompleted
		q.actionChoice = 0
		q.actionJobKey = 0
	case "backspace", "delete":
		if real >= 0 && real < len(q.items) && !q.items[real].deleting {
			q.actionConfirm = queueActionDeleteJob
			q.actionChoice = 0
			q.actionJobKey = q.items[real].jobKey(real)
		}
	}
	return nil
}

func (q *downloadQueue) syncTableCache(width int, indices []int, filter string) {
	viewWidth := max(1, width)
	c := &q.tableCache
	lang := i18n.Current()
	if c.valid && c.lang == lang && c.width == viewWidth && c.rev == q.rev && c.filter == filter && c.count == len(q.items) {
		return
	}
	grid := q.buildTable(viewWidth, indices)
	*c = queueTableCache{valid: true, lang: lang, width: viewWidth, rev: q.rev, filter: filter, count: len(q.items), grid: grid}
}

func (q *downloadQueue) table(width int, indices []int, filter string) table {
	viewWidth := max(1, width)
	c := &q.tableCache
	lang := i18n.Current()
	if c.valid && c.lang == lang && c.width == viewWidth && c.rev == q.rev && c.filter == filter && c.count == len(q.items) {
		return c.grid
	}
	return q.buildTable(viewWidth, indices)
}

func (q *downloadQueue) buildTable(viewWidth int, indices []int) table {
	artistCap := max(12, (viewWidth*22)/100)
	qualityCap := max(10, (viewWidth*18)/100)
	columns := []column{
		{label: i18n.T("Title", "标题"), min: 10, weight: 46},
		{label: i18n.T("Artist", "艺人"), min: 6, max: artistCap, weight: 28},
		{label: i18n.T("Source", "来源"), min: 5},
		{label: i18n.T("Quality", "音质"), min: 6, max: qualityCap, weight: 16},
		{label: i18n.T("Status", "状态")},
		{label: i18n.T("Tracks", "曲目"), right: true},
	}
	count := len(q.items)
	if indices != nil {
		count = len(indices)
	}
	rows := make([][]string, 0, count)
	tones := make([][]cellTone, 0, count)
	for pos := range count {
		idx := pos
		if indices != nil {
			idx = indices[pos]
		}
		job := q.items[idx]
		rows = append(rows, []string{
			job.displayName(),
			job.displayArtist(),
			job.displaySource(),
			job.displayQuality(),
			job.label(),
			fmt.Sprintf("%d/%d", job.finished(), len(job.tracks)),
		})
		tones = append(tones, []cellTone{toneDefault, toneDefault, toneMuted, toneDefault, job.tone(), toneMuted})
	}
	return newTable(viewWidth, columns, rows, tones)
}

func (m *Model) queueHeading(width int) string {
	if m.client == nil {
		return i18n.T("Download Queue", "下载队列")
	}
	slots := m.client.DownloadActivity()
	counts := i18n.Tf("Active %d/%d", "并发 %d/%d", slots.Active, slots.Limit)
	heading := i18n.T("Download Queue · ", "下载队列 · ") + counts
	if ansi.StringWidth(heading) <= width {
		return heading
	}
	if ansi.StringWidth(counts) <= width {
		return counts
	}
	return fmt.Sprintf("%d/%d", slots.Active, slots.Limit)
}

func (q *downloadQueue) body(width, height int, split bool, indices []int, filter string, scroll tableScroll, th theme) []string {
	if len(q.items) == 0 {
		return []string{th.mutedText(i18n.T("No download jobs", "暂无下载任务"))}
	}
	grid := q.table(width, indices, filter)
	if len(grid.rows) == 0 {
		return []string{th.mutedText(i18n.T("No matching jobs", "没有匹配的任务"))}
	}
	visCursor := min(max(0, q.cursor), len(grid.rows)-1)
	real := visCursor
	if indices != nil {
		real = indices[visCursor]
	}
	job := &q.items[real]

	if split {
		space := max(1, height-1)
		lines, _ := grid.render(visCursor, space, width, q.scrollOff, scroll, th)
		return lines
	}

	// Single-pane layout: job table above, unified detail block below.
	minRows := min(len(grid.rows), max(2, height/2))
	detailBudget := max(0, height-1-minRows-1)
	if detailBudget == 0 && height >= 6 {
		detailBudget = 2
	}
	details := job.details(width, detailBudget, th)
	if len(details) != 0 {
		details = append([]string{""}, details...)
	}
	space := max(1, height-len(details)-1)
	lines, _ := grid.render(visCursor, space, width, q.scrollOff, scroll, th)
	return append(lines, details...)
}

func (q *downloadQueue) syncScroll(width, height int, split bool, indices []int, filter string, th theme) {
	if len(q.items) == 0 {
		q.scrollOff = 0
		return
	}
	rowCount := len(q.items)
	if indices != nil {
		rowCount = len(indices)
	}
	if rowCount == 0 {
		q.scrollOff = 0
		return
	}
	visCursor := min(max(0, q.cursor), rowCount-1)
	if split {
		space := max(1, height-1)
		q.scrollOff = scrollWindow(visCursor, rowCount, space, q.scrollOff)
		return
	}
	real := visCursor
	if indices != nil {
		real = indices[visCursor]
	}
	minRows := min(rowCount, max(2, height/2))
	detailBudget := max(0, height-1-minRows-1)
	if detailBudget == 0 && height >= 6 {
		detailBudget = 2
	}
	details := q.items[real].details(width, detailBudget, th)
	detailLines := len(details)
	if detailLines != 0 {
		detailLines++
	}
	space := max(1, height-detailLines-1)
	q.scrollOff = scrollWindow(visCursor, rowCount, space, q.scrollOff)
}

func (j queueItem) pathForDisplay(path string) string {
	if j.output == "" || !filepath.IsAbs(path) {
		return path
	}
	root, err := filepath.Abs(j.output)
	if err != nil {
		return path
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(relative) {
		// The downloader uses the resolved directory for file operations and checkpoints.
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return path
		}
		relative, err = filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(relative) {
			return path
		}
	}
	if os.IsPathSeparator(j.output[len(j.output)-1]) {
		return j.output + relative
	}
	return j.output + string(filepath.Separator) + relative
}

func (j queueItem) pendingConflict() int {
	for i, track := range j.tracks {
		if track.reply != nil {
			return i
		}
	}
	return -1
}

func (j queueItem) label() string {
	if j.pendingConflict() >= 0 {
		return "! " + i18n.T("Conflict", "待确认")
	}
	switch j.state() {
	case queued:
		return "· " + i18n.T("Queued", "等待中")
	case downloading:
		var active int
		var phase string
		for _, track := range j.tracks {
			if track.state == downloading {
				active++
				phase = track.progress.Phase
			}
		}
		if active > 1 {
			return "› " + i18n.Tf("Active %d", "进行中 %d 首", active)
		}
		switch phase {
		case download.PhaseDownload():
			return "› " + i18n.T("Downloading", "传输中")
		case download.PhaseWaitConn():
			return "› " + i18n.T("Connecting", "连接中")
		case download.PhaseTagging():
			return "› " + i18n.T("Tagging", "写入标签")
		default:
			return "› " + i18n.T("Preparing", "准备中")
		}
	case needsGrant:
		return "! " + i18n.T("Needs fd_sp", "待更新凭证")
	case rateLimited:
		return "· " + i18n.T("Rate limited", "限流等待")
	case canceling:
		return "· " + i18n.T("Canceling", "取消中")
	case completed:
		return "✓ " + i18n.T("Done", "已完成")
	case downloadFailed:
		return "✕ " + i18n.T("Failed", "已失败")
	default:
		return "· " + i18n.T("Canceled", "已取消")
	}
}

func (j queueItem) tone() cellTone {
	if j.pendingConflict() >= 0 {
		return toneWarn
	}
	switch j.state() {
	case completed:
		return toneOK
	case downloading:
		return toneAccent
	case downloadFailed:
		return toneDanger
	case needsGrant, rateLimited:
		return toneWarn
	default:
		return toneMuted
	}
}

func (j queueItem) previewLines(width, height int, th theme) []string {
	var formatLabel string
	if len(j.tracks) > 0 {
		formatLabel = j.tracks[0].task.Format.Label
	}
	var skipped int
	for _, track := range j.tracks {
		if track.skipped {
			skipped++
		}
	}
	done := j.finished()
	fields := []previewField{
		{label: i18n.T("Status", "状态"), value: j.label(), tone: j.tone()},
		{label: i18n.T("Quality", "音质"), value: formatLabel},
		{label: i18n.T("Tracks", "曲目"), value: fmt.Sprintf("%d/%d", done, len(j.tracks))},
	}
	if done > 0 {
		fields = append(fields, previewField{
			label: i18n.T("Result", "结果"),
			value: i18n.Tf("Saved %d · Skipped %d", "已保存 %d 首 · 跳过 %d 首", done-skipped, skipped),
		})
	}
	var extra []string
	if ci := j.pendingConflict(); ci >= 0 {
		extra = append(extra, th.warnText(i18n.T("File already exists", "文件已存在")))
		if p := j.tracks[ci].conflictPath; p != "" {
			extra = append(extra, strings.Split(ansi.Hardwrap(safe(p), width, true), "\n")...)
		}
	}
	state := j.state()
	for _, track := range j.tracks {
		if track.state == state && track.issue != "" && state != canceled {
			for _, part := range strings.Split(ansi.Hardwrap(safe(track.issue), width, true), "\n") {
				extra = append(extra, th.warnText(part))
			}
			break
		}
	}
	for _, track := range j.tracks {
		if track.state == downloading {
			progress := track.progress
			if progress.Total > 0 {
				barW := min(12, max(6, width/3))
				extra = append(extra, th.progressBar(progress.Bytes, progress.Total, barW)+" "+progressLine(progress.Bytes, progress.Total))
				extra = append(extra, th.mutedText(safe(track.task.Track.Title)))
			} else {
				label := safe(progress.Phase)
				if progress.Bytes > 0 {
					label = progressLine(progress.Bytes, progress.Total)
				}
				extra = append(extra, label+" · "+safe(track.task.Track.Title))
			}
		}
	}
	if done > 0 && j.last.Path != "" {
		extra = append(extra, th.mutedText(i18n.T("Saved Path", "保存路径")))
		extra = append(extra, strings.Split(ansi.Hardwrap(safe(j.last.Path), width, true), "\n")...)
	}
	if done > 0 && j.last.Warning != "" {
		for _, part := range strings.Split(ansi.Hardwrap(safe(j.last.Warning), width, true), "\n") {
			extra = append(extra, th.warnText(part))
		}
	}
	var subParts []string
	if artist := j.displayArtist(); artist != "" && artist != "—" {
		subParts = append(subParts, artist)
	}
	if src := j.displaySource(); src != "" && src != "—" {
		subParts = append(subParts, src)
	}
	card := previewCard{
		title:    j.displayName(),
		subtitle: strings.Join(subParts, " · "),
		subTone:  toneMuted,
		fields:   fields,
		extra:    extra,
	}
	return renderPreviewCard(card, width, height, th)
}

func (j queueItem) details(width, height int, th theme) []string {
	if height == 0 {
		return nil
	}
	formatLabel := j.displayQuality()
	heading := safe(j.displayName())
	if artist := j.displayArtist(); artist != "" && artist != "—" {
		heading += " · " + safe(artist)
	}
	if formatLabel != "" && formatLabel != "—" {
		heading += " · " + safe(formatLabel)
	}
	lines := []string{th.heading(heading)}
	if ci := j.pendingConflict(); ci >= 0 {
		if height > 1 {
			lines = append(lines, th.warnText(i18n.T("File conflict requires confirmation", "有同名文件待确认")))
		}
		if p := j.tracks[ci].conflictPath; p != "" && len(lines) < height {
			lines = append(lines, strings.Split(ansi.Hardwrap(safe(p), width, true), "\n")...)
		}
		return lines[:min(height, len(lines))]
	}
	state := j.state()
	for _, track := range j.tracks {
		if track.state == state && track.issue != "" && state != canceled {
			lines = append(lines, th.warnText(safe(track.issue)))
			break
		}
	}
	for _, track := range j.tracks {
		if track.state == downloading && len(lines) < height {
			progress := track.progress
			if progress.Total > 0 {
				bar := th.progressBar(progress.Bytes, progress.Total, 12)
				lines = append(lines, bar+" "+progressLine(progress.Bytes, progress.Total)+" · "+safe(track.task.Track.Title))
			} else {
				label := safe(progress.Phase)
				if progress.Bytes > 0 {
					label = progressLine(progress.Bytes, progress.Total)
				}
				lines = append(lines, label+" · "+safe(track.task.Track.Title))
			}
		}
	}
	if done := j.finished(); done > 0 && len(lines) < height {
		var skipped int
		for _, track := range j.tracks {
			if track.skipped {
				skipped++
			}
		}
		lines = append(lines, th.mutedText(i18n.Tf("Saved %d · Skipped %d", "已保存 %d 首 · 跳过 %d 首", done-skipped, skipped)))
		if j.last.Path != "" {
			lines = append(lines, strings.Split(ansi.Hardwrap(safe(j.last.Path), width, true), "\n")...)
		}
		if j.last.Warning != "" {
			lines = append(lines, th.warnText(safe(j.last.Warning)))
		}
	}
	return lines[:min(height, len(lines))]
}

func (q *downloadQueue) summaryOnStatus(width int, now time.Time, th theme) string {
	if len(q.items) == 0 {
		idle := i18n.T("Queue 0", "队列 0")
		return th.statusText(toneMuted, ansi.Truncate(idle, width, "…"))
	}
	var done, failed int
	var waiting string
	for _, job := range q.items {
		state := job.state()
		switch {
		case state == completed:
			done++
		case state == downloadFailed:
			failed++
		case state == needsGrant:
			waiting = i18n.T("Credential needed", "凭证待更新")
		case job.pendingConflict() >= 0:
			waiting = i18n.T("Conflict pending", "同名待确认")
		}
	}
	if retry := q.cooldown(); waiting == "" && retry.After(now) {
		left := (retry.Sub(now) + time.Second - 1) / time.Second
		waiting = i18n.Tf("Cooldown %02d:%02d", "限流 %02d:%02d", left/60, left%60)
	}
	speed := speedLabel(q.speed)
	sep := th.statusText(toneMuted, " · ")
	failTone := toneMuted
	if failed > 0 {
		failTone = toneDanger
	}
	build := func(jobs, doneLbl, failLbl string, includeWaiting bool) (string, int) {
		parts := []string{
			th.statusText(toneMuted, jobs),
			th.statusText(toneMuted, doneLbl),
			th.statusText(failTone, failLbl),
			th.statusText(toneMuted, speed),
		}
		if includeWaiting && waiting != "" {
			parts = append(parts, th.statusText(toneWarn, waiting))
		}
		out := strings.Join(parts, sep)
		return out, ansi.StringWidth(out)
	}
	if out, w := build(
		i18n.Tf("Jobs %d", "总任务 %d", len(q.items)),
		i18n.Tf("Done %d", "已完成 %d", done),
		i18n.Tf("Failed %d", "已失败 %d", failed),
		true,
	); w <= width {
		return out
	}
	if out, w := build(
		i18n.Tf("Jobs %d", "总 %d", len(q.items)),
		i18n.Tf("Done %d", "完 %d", done),
		i18n.Tf("Fail %d", "败 %d", failed),
		true,
	); w <= width {
		return out
	}
	compact := i18n.Tf("%d/%d/%d %s", "总%d 完%d 败%d %s", len(q.items), done, failed, speed)
	return th.statusText(toneMuted, ansi.Truncate(compact, width, "…"))
}

func speedLabel(speed float64) string {
	const kib = 1024
	switch {
	case speed >= kib*kib:
		return fmt.Sprintf("%.1f MiB/s", speed/(kib*kib))
	case speed >= kib:
		return fmt.Sprintf("%.1f KiB/s", speed/kib)
	default:
		return fmt.Sprintf("%.0f B/s", speed)
	}
}
