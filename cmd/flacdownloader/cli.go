package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type cliOptions struct {
	configPath  string
	showVersion bool
	debug       bool
	quality     string
	outputDir   string
	overwrite   bool
	url         string
}

// reorderArgs moves known flags ahead of positional arguments so both
// `flacdownloader <url> -q flac_cd -o dir` and `flacdownloader -q flac_cd <url>` work.
func reorderArgs(args []string) []string {
	valueFlags := map[string]bool{
		"-config": true, "--config": true,
		"-q": true, "--q": true, "-quality": true, "--quality": true,
		"-o": true, "--o": true, "-output": true, "--output": true,
	}
	var flags, positional []string
	sawDoubleDash := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			sawDoubleDash = true
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && valueFlags[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	if sawDoubleDash {
		return append(append(flags, "--"), positional...)
	}
	return append(flags, positional...)
}

func parseCLI(args []string, stderr io.Writer) (cliOptions, error) {
	var opts cliOptions
	fs := flag.NewFlagSet("flacdownloader", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, i18n.T(
			"Usage: flacdownloader [options] [track_or_album_url]",
			"用法：flacdownloader [选项] [单曲或专辑链接]",
		))
		fs.PrintDefaults()
	}

	fs.StringVar(&opts.configPath, "config", "", i18n.T("path to the configuration file", "配置文件路径"))
	fs.BoolVar(&opts.showVersion, "version", false, i18n.T("print version and exit", "输出版本并退出"))
	debugUsage := i18n.T("enable debug mode (show fd_sp status and quota)", "启用调试模式（顶部显示 fd_sp 状态与剩余额度）")
	fs.BoolVar(&opts.debug, "d", false, debugUsage)
	fs.BoolVar(&opts.debug, "debug", false, debugUsage)
	qualityUsage := i18n.T("preferred quality policy for direct URL download (max, flac_high, flac_cd, mp3_320, mp3_128)", "命令行直下模式的音质策略（max、flac_high、flac_cd、mp3_320、mp3_128）")
	fs.StringVar(&opts.quality, "q", "", qualityUsage)
	fs.StringVar(&opts.quality, "quality", "", qualityUsage)
	outputUsage := i18n.T("output directory override for direct URL download", "命令行直下模式的保存目录（覆盖配置中的 output_dir）")
	fs.StringVar(&opts.outputDir, "o", "", outputUsage)
	fs.StringVar(&opts.outputDir, "output", "", outputUsage)
	fs.BoolVar(&opts.overwrite, "overwrite", false, i18n.T("overwrite existing files without prompting (default: skip)", "遇到同名文件直接覆盖（默认跳过，不交互询问）"))

	if err := fs.Parse(reorderArgs(args)); err != nil {
		return cliOptions{}, err
	}
	if fs.NArg() > 1 {
		fs.Usage()
		return cliOptions{}, i18n.Error("at most one track or album URL is accepted", "最多只支持传入一个单曲或专辑链接")
	}
	if fs.NArg() == 1 {
		opts.url = strings.TrimSpace(fs.Arg(0))
	}
	if opts.quality != "" {
		norm, err := config.NormalizePreferPolicy(opts.quality)
		if err != nil {
			return cliOptions{}, err
		}
		opts.quality = norm
	}
	return opts, nil
}

func resolveDirectTasks(ctx context.Context, client *site.Client, rawURL, policy string) ([]download.Task, site.Format, string, int, error) {
	source := site.SourceForURL(rawURL)
	if source == "" {
		return nil, site.Format{}, "", 0, i18n.Error(
			"unsupported URL: please provide a Qobuz, TIDAL, or Deezer track or album URL",
			"不支持的链接：请提供 Qobuz、TIDAL 或 Deezer 的单曲或专辑链接",
		)
	}

	// Check Qobuz or TIDAL album URLs first.
	if source == site.Qobuz {
		if id, err := site.AlbumID(rawURL); err == nil {
			album, err := client.Album(ctx, id)
			if err != nil {
				return nil, site.Format{}, "", 0, err
			}
			available := album.AvailableTracks()
			if len(available) == 0 {
				return nil, site.Format{}, "", 0, i18n.Error("all tracks in this album are unavailable in the current region", "该专辑所有曲目在当前地区均不可用")
			}
			format, ok := site.SelectFormat(album.Formats(), policy)
			if !ok {
				return nil, site.Format{}, "", 0, i18n.Error("no downloadable format available for this album", "此专辑没有可下载的音质格式")
			}
			tasks := make([]download.Task, 0, len(available))
			for _, t := range available {
				alb := album
				tasks = append(tasks, download.Task{Track: t, Format: format, Album: &alb})
			}
			label := album.Title
			if album.Artist != "" {
				label = album.Artist + " - " + label
			}
			return tasks, format, label, len(album.Tracks) - len(available), nil
		}
	}
	if source == site.Tidal {
		if id, err := site.TidalAlbumID(rawURL); err == nil {
			album, err := client.TidalAlbum(ctx, id)
			if err != nil {
				return nil, site.Format{}, "", 0, err
			}
			available := album.AvailableTracks()
			if len(available) == 0 {
				return nil, site.Format{}, "", 0, i18n.Error("all tracks in this album are unavailable in the current region", "该专辑所有曲目在当前地区均不可用")
			}
			var opts []site.Format
			for _, t := range available {
				if t.Lossless == nil || *t.Lossless {
					fetched, fmtErr := client.Formats(ctx, t)
					if fmtErr != nil && ctx.Err() != nil {
						return nil, site.Format{}, "", 0, ctx.Err()
					}
					if fmtErr == nil {
						opts = fetched
					}
					break
				}
			}
			if len(opts) == 0 {
				opts = album.Formats()
			}
			format, ok := site.SelectFormat(opts, policy)
			if !ok {
				return nil, site.Format{}, "", 0, i18n.Error("no downloadable format available for this album", "此专辑没有可下载的音质格式")
			}
			tasks := make([]download.Task, 0, len(available))
			for _, t := range available {
				alb := album
				tasks = append(tasks, download.Task{Track: t, Format: format, Album: &alb})
			}
			label := album.Title
			if album.Artist != "" {
				label = album.Artist + " - " + label
			}
			return tasks, format, label, len(album.Tracks) - len(available), nil
		}
	}

	track, err := client.Resolve(ctx, source, rawURL)
	if err != nil {
		return nil, site.Format{}, "", 0, err
	}
	if !track.Available() {
		return nil, site.Format{}, "", 0, i18n.Error("this track is unavailable in the current region", "此曲在当前地区不可用")
	}
	opts, err := client.Formats(ctx, track)
	if err != nil {
		return nil, site.Format{}, "", 0, err
	}
	format, ok := site.SelectFormat(opts, policy)
	if !ok {
		return nil, site.Format{}, "", 0, i18n.Error("no downloadable format available for this track", "此曲目没有可下载的音质格式")
	}
	label := track.Title
	if track.Artist != "" {
		label = track.Artist + " - " + label
	}
	return []download.Task{{Track: track, Format: format}}, format, label, 0, nil
}

type cliTrackState uint8

const (
	cliQueued cliTrackState = iota
	cliDownloading
	cliRateLimited
	cliCompleted
	cliFailed
)

type cliTrackSlot struct {
	task     download.Task
	state    cliTrackState
	progress download.Event
	result   download.Result
	err      error
	retryAt  time.Time
}

type cliWorkerMsg struct {
	index    int
	progress *download.Event
	done     bool
	result   download.Result
	err      error
}

type cliWorkerObserver struct {
	index     int
	overwrite bool
	out       chan<- cliWorkerMsg
}

func (o cliWorkerObserver) Progress(ev download.Event) {
	copyEv := ev
	o.out <- cliWorkerMsg{index: o.index, progress: &copyEv}
}

func (o cliWorkerObserver) Overwrite(_ context.Context, _ string) (bool, error) {
	return o.overwrite, nil
}

func isTTYWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(f.Fd())
}

func ttyWidth(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		if width, _, err := term.GetSize(f.Fd()); err == nil && width > 0 {
			return width
		}
	}
	return 80
}

var cliLineSanitizer = strings.NewReplacer("\r", " ", "\n", " ")

func cliSingleLine(s string, maxW int) string {
	s = cliLineSanitizer.Replace(s)
	if maxW > 0 {
		s = ansi.Truncate(s, maxW, "…")
	}
	return s
}

func formatCLITTYFrame(dynamicLines, finalLines []string, termWidth, prevLines int, final bool) (string, int) {
	maxW := max(1, termWidth-1)
	var buf strings.Builder
	if prevLines > 0 {
		fmt.Fprintf(&buf, "\r\x1b[%dA\x1b[J", prevLines)
	}
	for _, line := range dynamicLines {
		buf.WriteString(cliSingleLine(line, maxW))
		buf.WriteByte('\n')
	}
	if final {
		for _, line := range finalLines {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
		return buf.String(), 0
	}
	return buf.String(), len(dynamicLines)
}

func formatCLIBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatCLISpeed(bps float64) string {
	switch {
	case bps >= 1<<20:
		return fmt.Sprintf("%.1f MB/s", bps/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0f KB/s", bps/(1<<10))
	case bps > 0:
		return fmt.Sprintf("%.0f B/s", bps)
	default:
		return "0 KB/s"
	}
}

func formatCLIProgressBar(bytes, total int64, width int) string {
	if width <= 0 {
		return ""
	}
	var filled int
	if total > 0 && bytes > 0 {
		filled = int((bytes * int64(width)) / total)
		if filled > width {
			filled = width
		}
		if filled == 0 {
			filled = 1
		}
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func formatCLIProgress(bytes, total int64) string {
	if total > 0 {
		pct := min(100, int((bytes*100)/total))
		return fmt.Sprintf("%s %3d%% (%s / %s)", formatCLIProgressBar(bytes, total, 12), pct, formatCLIBytes(bytes), formatCLIBytes(total))
	}
	return formatCLIBytes(bytes)
}

func runDirectDownload(ctx context.Context, client *site.Client, cfg config.Config, paths config.Paths, opts cliOptions, out io.Writer) error {
	outputDir := cfg.OutputDir
	if strings.TrimSpace(opts.outputDir) != "" {
		outputDir = opts.outputDir
	}
	policy := cfg.PreferPolicy
	if opts.quality != "" {
		policy = opts.quality
	}
	if policy == "" {
		policy = "max"
	}

	tasks, format, label, skippedUnavail, err := resolveDirectTasks(ctx, client, opts.url, policy)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		return i18n.Error("no tracks found to download", "未找到可下载的曲目")
	}

	tty := isTTYWriter(out)
	if tty {
		_, _ = fmt.Fprintf(out, "%s · %s · %s\n", label, format.Label, outputDir)
	} else {
		_, _ = fmt.Fprintln(out, i18n.Tf(
			"Downloading %s (%d track(s), %s) -> %s",
			"开始下载 %s（共 %d 首，%s）-> %s",
			label, len(tasks), format.Label, outputDir,
		))
	}
	if skippedUnavail > 0 {
		_, _ = fmt.Fprintln(out, i18n.Tf(
			"Skipped %d track(s) unavailable in current region",
			"已自动跳过 %d 首当前地区不可用的曲目",
			skippedUnavail,
		))
	}

	slots := make([]cliTrackSlot, len(tasks))
	for i, t := range tasks {
		slots[i] = cliTrackSlot{task: t, state: cliQueued}
	}
	covers := download.NewCoverCache(0, 0)
	limit := max(1, cfg.DownloadConcurrency)

	msgCh := make(chan cliWorkerMsg, 64)
	running := make(map[int]struct{})
	var savedPath string
	var saveWarn string
	var receivedSinceSample int64
	var speed float64
	lastSample := time.Now()
	prevLines := 0
	lastFrame := ""

	renderTTY := func(final bool) {
		if !tty {
			return
		}
		now := time.Now()
		var saved, skipped, failed, active int
		var cooldownUntil time.Time
		for _, s := range slots {
			switch s.state {
			case cliCompleted:
				if s.result.Skipped {
					skipped++
				} else {
					saved++
				}
			case cliFailed:
				failed++
			case cliDownloading:
				active++
			case cliRateLimited:
				if s.retryAt.After(now) && (cooldownUntil.IsZero() || s.retryAt.Before(cooldownUntil)) {
					cooldownUntil = s.retryAt
				}
			}
		}
		done := saved + skipped
		statusText := i18n.T("Downloading", "下载中")
		switch {
		case final && failed > 0:
			statusText = i18n.T("Failed", "部分失败")
		case final:
			statusText = i18n.T("Done", "已完成")
		case !cooldownUntil.IsZero() && active == 0:
			left := (cooldownUntil.Sub(now) + time.Second - 1) / time.Second
			statusText = i18n.Tf("Cooldown %02d:%02d", "限流 %02d:%02d", left/60, left%60)
		case active == 0 && done+failed < len(slots):
			statusText = i18n.T("Queued", "等待中")
		}

		var dynamicLines []string
		summary := i18n.Tf(
			"Status: %s · Tracks: %d/%d · Saved %d · Skipped %d · Failed %d · %s",
			"状态：%s · 曲目：%d/%d · 已保存 %d · 跳过 %d · 失败 %d · %s",
			statusText, done, len(slots), saved, skipped, failed, formatCLISpeed(speed),
		)
		dynamicLines = append(dynamicLines, summary)
		for i, s := range slots {
			if s.state == cliDownloading {
				p := s.progress
				phase := p.Phase
				if p.Bytes > 0 {
					phase = formatCLIProgress(p.Bytes, p.Total)
				}
				if phase == "" {
					phase = i18n.T("Preparing download", "准备下载")
				}
				dynamicLines = append(dynamicLines, fmt.Sprintf("  [%d/%d] %s · %s", i+1, len(slots), phase, s.task.Track.Title))
			}
		}
		var finalLines []string
		if final {
			if savedPath != "" {
				finalLines = append(finalLines, i18n.Tf("Saved Path: %s", "保存路径：%s", savedPath))
			}
			if saveWarn != "" {
				finalLines = append(finalLines, saveWarn)
			}
			for i, s := range slots {
				if s.state == cliFailed && s.err != nil {
					finalLines = append(finalLines, fmt.Sprintf("  [%d/%d] %s — %s: %v", i+1, len(slots), s.task.Track.Title, i18n.T("FAILED", "失败"), s.err))
				}
			}
		}

		w := ttyWidth(out)
		frameKey := fmt.Sprintf("%d\x00%s", w, strings.Join(dynamicLines, "\n"))
		if !final && frameKey == lastFrame {
			return
		}
		payload, nextPrev := formatCLITTYFrame(dynamicLines, finalLines, w, prevLines, final)
		_, _ = io.WriteString(out, payload)
		prevLines = nextPrev
		lastFrame = frameKey
	}

	dispatch := func() time.Time {
		if ctx.Err() != nil {
			return time.Time{}
		}
		now := time.Now()
		var wakeAt time.Time
		wakeBy := func(at time.Time) {
			if wakeAt.IsZero() || at.Before(wakeAt) {
				wakeAt = at
			}
		}
		var cooling bool
		for i := range slots {
			if slots[i].state == cliRateLimited {
				if slots[i].retryAt.After(now) {
					cooling = true
					wakeBy(slots[i].retryAt)
				} else {
					slots[i].state = cliQueued
					slots[i].err = nil
				}
			}
		}
		if cooling {
			return wakeAt
		}
		for i := range slots {
			if len(running) >= limit {
				break
			}
			if slots[i].state != cliQueued {
				continue
			}
			slots[i].state = cliDownloading
			slots[i].progress = download.Event{Phase: i18n.T("Preparing download", "准备下载")}
			running[i] = struct{}{}

			mgr := download.Manager{
				Site:      client,
				Covers:    covers,
				Cfg:       cfg,
				StateDir:  paths.State,
				OutputDir: outputDir,
			}
			idx := i
			task := slots[i].task
			go func() {
				res, dlErr := mgr.Download(ctx, task, cliWorkerObserver{
					index:     idx,
					overwrite: opts.overwrite,
					out:       msgCh,
				})
				msgCh <- cliWorkerMsg{index: idx, done: true, result: res, err: dlErr}
			}()
		}
		return wakeAt
	}

	allSettled := func() bool {
		if len(running) > 0 {
			return false
		}
		for _, s := range slots {
			if s.state == cliQueued || s.state == cliDownloading || s.state == cliRateLimited {
				return false
			}
		}
		return true
	}

	wakeAt := dispatch()
	renderTTY(false)

	var wakeTimer *time.Timer
	var wakeC <-chan time.Time
	resetWake := func(at time.Time) {
		if wakeTimer != nil {
			wakeTimer.Stop()
			wakeTimer = nil
			wakeC = nil
		}
		if !at.IsZero() {
			wakeTimer = time.NewTimer(max(0, time.Until(at)))
			wakeC = wakeTimer.C
		}
	}
	defer func() {
		if wakeTimer != nil {
			wakeTimer.Stop()
		}
	}()
	resetWake(wakeAt)

	var ticker *time.Ticker
	var tickC <-chan time.Time
	if tty {
		ticker = time.NewTicker(250 * time.Millisecond)
		tickC = ticker.C
		defer ticker.Stop()
	}

	doneCh := ctx.Done()
	for !allSettled() {
		select {
		case msg := <-msgCh:
			slot := &slots[msg.index]
			if msg.progress != nil {
				ev := *msg.progress
				if ev.Grant != "" && ev.Grant != cfg.FDSP {
					if exp, err := config.Expiry(ev.Grant); err == nil && exp.After(time.Now()) {
						cfg.FDSP = ev.Grant
						client.SetGrant(ev.Grant)
						if paths.Config != "" {
							if saveErr := config.Save(paths.Config, cfg); saveErr != nil {
								saveWarn = i18n.Tf("Warning: failed to save refreshed credential: %v", "提示：保存刷新后的凭证失败：%v", saveErr)
								if !tty {
									_, _ = fmt.Fprintln(out, saveWarn)
								}
							}
						}
					}
				}
				slot.progress = ev
				receivedSinceSample += ev.Received
				continue
			}

			delete(running, msg.index)
			if msg.err == nil {
				slot.state = cliCompleted
				slot.result = msg.result
				if msg.result.Path != "" {
					p := msg.result.Path
					if abs, err := filepath.Abs(p); err == nil {
						p = abs
					}
					if slot.task.Album != nil {
						p = filepath.Dir(p)
					}
					savedPath = p
				}
				if !tty {
					if msg.result.Skipped {
						_, _ = fmt.Fprintf(out, "[%d/%d] %s — %s (%s)\n", msg.index+1, len(slots), slot.task.Track.Title, i18n.T("SKIPPED", "已跳过"), msg.result.Path)
					} else {
						_, _ = fmt.Fprintf(out, "[%d/%d] %s — %s (%s)\n", msg.index+1, len(slots), slot.task.Track.Title, i18n.T("DONE", "完成"), msg.result.Path)
						if msg.result.Warning != "" {
							_, _ = fmt.Fprintf(out, "  %s: %s\n", i18n.T("Warning", "提示"), msg.result.Warning)
						}
					}
				}
			} else {
				var response *site.HTTPError
				if ctx.Err() == nil && errors.As(msg.err, &response) && response.Status == http.StatusTooManyRequests && !response.RetryAt.IsZero() {
					if response.RetryAt.After(time.Now()) {
						slot.state = cliRateLimited
						slot.retryAt = response.RetryAt
					} else {
						slot.state = cliQueued
						slot.err = nil
					}
				} else {
					slot.state = cliFailed
					slot.err = msg.err
					if !tty {
						_, _ = fmt.Fprintf(out, "[%d/%d] %s — %s: %v\n", msg.index+1, len(slots), slot.task.Track.Title, i18n.T("FAILED", "失败"), msg.err)
					}
				}
			}

			if ctx.Err() != nil {
				for i := range slots {
					if slots[i].state == cliQueued || slots[i].state == cliRateLimited {
						slots[i].state = cliFailed
						slots[i].err = ctx.Err()
					}
				}
			} else {
				resetWake(dispatch())
			}
			renderTTY(false)

		case <-wakeC:
			resetWake(dispatch())
			renderTTY(false)

		case now := <-tickC:
			if dt := now.Sub(lastSample).Seconds(); dt > 0 {
				speed = float64(receivedSinceSample) / dt
				receivedSinceSample = 0
				lastSample = now
			}
			renderTTY(false)

		case <-doneCh:
			doneCh = nil
			for i := range slots {
				if slots[i].state == cliQueued || slots[i].state == cliRateLimited {
					slots[i].state = cliFailed
					slots[i].err = ctx.Err()
				}
			}
			// Wait for active goroutines to finish cleanly before returning.
			if len(running) == 0 {
				renderTTY(true)
				return ctx.Err()
			}
		}
	}

	speed = 0
	renderTTY(true)

	var saved, skipped, failed int
	var firstErr error
	for _, s := range slots {
		switch s.state {
		case cliCompleted:
			if s.result.Skipped {
				skipped++
			} else {
				saved++
			}
		case cliFailed:
			failed++
			if firstErr == nil {
				firstErr = s.err
			}
		}
	}
	if !tty && len(slots) > 1 {
		_, _ = fmt.Fprintln(out, i18n.Tf(
			"Finished: %d saved, %d skipped, %d failed",
			"下载结束：成功 %d 首，跳过 %d 首，失败 %d 首",
			saved, skipped, failed,
		))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failed > 0 {
		return firstErr
	}
	return nil
}
