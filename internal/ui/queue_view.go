package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *Model) queueKey(key tea.KeyPressMsg) tea.Cmd {
	q := &m.queue
	if len(q.items) == 0 {
		return nil
	}
	job := &q.items[q.cursor]
	if q.confirming {
		switch key.String() {
		case "up", "left", "k":
			q.choice = 0
		case "down", "right", "j":
			q.choice = 1
		case "enter":
			track := &job.tracks[q.confirmTrack]
			if track.reply != nil {
				track.reply <- q.choice == 1
				track.reply, track.conflictPath = nil, ""
				q.rev++
			}
			q.confirming = false
		case "x":
			return m.cancelJob(q.cursor)
		}
		return nil
	}

	switch key.String() {
	case "up", "k":
		q.cursor = max(0, q.cursor-1)
	case "down", "j":
		q.cursor = min(len(q.items)-1, q.cursor+1)
	case "pgup":
		q.cursor = max(0, q.cursor-max(1, m.height-10))
	case "pgdown":
		q.cursor = min(len(q.items)-1, q.cursor+max(1, m.height-10))
	case "home":
		q.cursor = 0
	case "end":
		q.cursor = len(q.items) - 1
	case "left":
		q.pan = max(0, q.pan-4)
	case "right":
		q.pan = min(q.pan+4, q.table(m.width).maxPan(m.width))
	case "enter":
		if i := job.pendingConflict(); i >= 0 {
			q.confirming, q.choice = true, 0
			q.confirmTrack = i
		}
	case "x":
		return m.cancelJob(q.cursor)
	case "r":
		return m.retryJob(q.cursor)
	}
	return nil
}

func (q *downloadQueue) table(width int) table {
	c := &q.tableCache
	if c.valid && c.width == width && c.rev == q.rev && c.count == len(q.items) {
		return c.grid
	}
	columns := []column{{label: "任务", min: 6, max: 48}, {label: "状态"}, {label: "曲目"}}
	rows := make([][]string, 0, len(q.items))
	for i, job := range q.items {
		rows = append(rows, []string{
			fmt.Sprintf("#%d %s", i+1, job.title),
			job.label(),
			fmt.Sprintf("%d/%d", job.finished(), len(job.tracks)),
		})
	}
	grid := newTable(width, columns, rows)
	*c = queueTableCache{valid: true, width: width, rev: q.rev, count: len(q.items), grid: grid}
	return grid
}

func (m *Model) queueHeading(width int) string {
	site, source := m.client.DownloadActivity()
	counts := fmt.Sprintf("站点 %d/%d · 源站 %d/%d", site.Active, site.Limit, source.Active, source.Limit)
	heading := "下载队列 · " + counts
	if ansi.StringWidth(heading) <= width {
		return heading
	}
	if ansi.StringWidth(counts) <= width {
		return counts
	}
	return fmt.Sprintf("站%d/%d 源%d/%d", site.Active, site.Limit, source.Active, source.Limit)
}

func (q *downloadQueue) body(width, height int) []string {
	var lines []string
	if len(q.items) == 0 {
		return []string{"暂无下载任务"}
	}

	job := &q.items[q.cursor]
	if q.confirming {
		track := &job.tracks[q.confirmTrack]
		lines = append(lines, "文件已存在")
		lines = append(lines, strings.Split(ansi.Hardwrap(safe(track.conflictPath), width, true), "\n")...)
		choices := []string{"跳过", "覆盖"}
		for i, choice := range choices {
			if i == q.choice {
				lines = append(lines, activeRowMarker+choice)
			} else {
				lines = append(lines, tableGap+choice)
			}
		}
		return append(lines, dim+"↑↓ 选择 · Enter 确认 · x 取消任务 · Esc 返回队列"+reset)
	}

	grid := q.table(width)
	details := job.details(width, max(0, height-4))
	help := "↑↓ 选择 · x 取消 · r 重试 · Esc 返回"
	if job.pendingConflict() >= 0 {
		help = "Enter 处理同名文件 · x 取消 · Esc 返回"
	} else if job.state() == needsGrant {
		help = "x 取消 · Esc 返回"
	}
	if grid.maxPan(width) > 0 {
		help = "←→ 横移 · " + help
	}
	if len(details) != 0 {
		details = append([]string{""}, details...)
	}
	space := max(1, height-len(details)-2)
	lines = append(lines, grid.lines(q.cursor, space, width, tableScroll{pan: q.pan})...)
	lines = append(lines, details...)
	return append(lines, dim+help+reset)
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
		return "待确认"
	}
	switch j.state() {
	case queued:
		if j.nextAt.After(time.Now()) {
			return "专辑间隔"
		}
		return "等待中"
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
			return fmt.Sprintf("进行中 %d 首", active)
		}
		switch phase {
		case "下载":
			return "传输中"
		case "等待下载连接":
			return "等连接"
		case "写入元数据":
			return "写标签"
		default:
			return "准备中"
		}
	case needsGrant:
		return "待更新凭证"
	case rateLimited:
		return "限流等待"
	case canceling:
		return "取消中"
	case completed:
		return "已完成"
	case downloadFailed:
		return "已失败"
	default:
		return "已取消"
	}
}

func (j queueItem) details(width, height int) []string {
	if height == 0 {
		return nil
	}
	lines := []string{bold + safe(j.title) + " · " + safe(j.tracks[0].task.Format.Label) + reset}
	if j.pendingConflict() >= 0 {
		if height > 1 {
			lines = append(lines, yellow+"有同名文件待确认"+reset)
		}
		return lines
	}
	state := j.state()
	for _, track := range j.tracks {
		if track.state == state && track.issue != "" && state != canceled {
			lines = append(lines, yellow+safe(track.issue)+reset)
			break
		}
	}
	for _, track := range j.tracks {
		if track.state == downloading && len(lines) < height {
			progress := track.progress
			label := safe(progress.Phase)
			if progress.Bytes > 0 && len(j.tracks) > 1 {
				label = progressLine(progress.Bytes, progress.Total, 0)
			}
			lines = append(lines, label+" · "+safe(track.task.Track.Title))
			if progress.Bytes > 0 && len(j.tracks) == 1 {
				lines = append(lines, progressLine(progress.Bytes, progress.Total, width))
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
		lines = append(lines, fmt.Sprintf("已保存 %d 首 · 跳过 %d 首", done-skipped, skipped))
		if j.last.Path != "" {
			lines = append(lines, strings.Split(ansi.Hardwrap(safe(j.last.Path), width, true), "\n")...)
		}
		if j.last.Warning != "" {
			lines = append(lines, yellow+safe(j.last.Warning)+reset)
		}
	}
	return lines[:min(height, len(lines))]
}

func (q *downloadQueue) summary(width int, now time.Time) string {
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
			waiting = " · 凭证待更新"
		case job.pendingConflict() >= 0:
			waiting = " · 同名待确认"
		}
	}
	if retry := q.cooldown(); waiting == "" && retry.After(now) {
		left := (retry.Sub(now) + time.Second - 1) / time.Second
		waiting = fmt.Sprintf(" · 限流 %02d:%02d", left/60, left%60)
	}
	speed := speedLabel(q.speed)
	line := fmt.Sprintf("下载队列 · 总任务 %d · 已完成 %d · 已失败 %d · 总速度 %s%s", len(q.items), done, failed, speed, waiting)
	if ansi.StringWidth(line) > width {
		line = fmt.Sprintf("总 %d · 完 %d · 败 %d · %s%s", len(q.items), done, failed, speed, waiting)
	}
	if ansi.StringWidth(line) > width {
		line = fmt.Sprintf("总%d 完%d 败%d %s", len(q.items), done, failed, speed)
	}
	return line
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
