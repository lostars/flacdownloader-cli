package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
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
	fs.SetOutput(io.Discard)
	printUsage := func() {
		fs.SetOutput(stderr)
		_, _ = fmt.Fprintln(stderr, i18n.T(
			"Usage: flacdownloader [options] [track_or_album_url]",
			"用法：flacdownloader [选项] [单曲或专辑链接]",
		))
		fs.PrintDefaults()
		fs.SetOutput(io.Discard)
	}
	fs.Usage = func() {}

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
		if errors.Is(err, flag.ErrHelp) {
			printUsage()
		}
		return cliOptions{}, err
	}
	if fs.NArg() > 1 {
		return cliOptions{}, i18n.Error("at most one track or album URL is accepted", "最多只支持传入一个单曲或专辑链接")
	}
	if fs.NArg() == 1 {
		opts.url = strings.TrimSpace(fs.Arg(0))
		if opts.url == "" {
			return cliOptions{}, i18n.Error("URL argument cannot be empty", "链接参数不能为空")
		}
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

	target, err := download.ResolveDirectURL(ctx, client, opts.url, policy)
	if err != nil {
		return err
	}
	if len(target.Tasks) == 0 {
		return i18n.Error("no tracks found to download", "未找到可下载的曲目")
	}

	tty := isTTYWriter(out)
	if tty {
		_, _ = fmt.Fprintf(out, "%s · %s · %s\n", target.Label, target.Format.Label, outputDir)
	} else {
		_, _ = fmt.Fprintln(out, i18n.Tf(
			"Downloading %s (%d track(s), %s) -> %s",
			"开始下载 %s（共 %d 首，%s）-> %s",
			target.Label, len(target.Tasks), target.Format.Label, outputDir,
		))
	}
	if target.SkippedUnavailable > 0 {
		_, _ = fmt.Fprintln(out, i18n.Tf(
			"Skipped %d track(s) unavailable in current region",
			"已自动跳过 %d 首当前地区不可用的曲目",
			target.SkippedUnavailable,
		))
	}

	tracks := make([]download.TrackState, len(target.Tasks))
	for i, t := range target.Tasks {
		tracks[i] = download.TrackState{Task: t, State: download.StateQueued}
	}
	sched := download.NewScheduler(client, paths.State, cfg, nil)
	sched.AddJob(download.Job{
		Title:     target.Label,
		OutputDir: outputDir,
		Tracks:    tracks,
	}, false)

	var saveWarn string
	prevLines := 0
	lastFrame := ""

	hooks := download.BatchHooks{
		OnGrantRefreshed: func(_ string, updatedCfg config.Config) {
			if paths.Config != "" {
				if saveErr := config.Save(paths.Config, updatedCfg); saveErr != nil {
					saveWarn = i18n.Tf("Warning: failed to save refreshed credential: %v", "提示：保存刷新后的凭证失败：%v", saveErr)
					if !tty {
						_, _ = fmt.Fprintln(out, saveWarn)
					}
				}
			}
		},
		OnTrackDone: func(idx int, track download.TrackState) {
			if tty {
				return
			}
			total := len(sched.Jobs[0].Tracks)
			switch track.State {
			case download.StateCompleted:
				if track.Skipped {
					_, _ = fmt.Fprintf(out, "[%d/%d] %s — %s (%s)\n", idx+1, total, track.Task.Track.Title, i18n.T("SKIPPED", "已跳过"), track.Result.Path)
				} else {
					_, _ = fmt.Fprintf(out, "[%d/%d] %s — %s (%s)\n", idx+1, total, track.Task.Track.Title, i18n.T("DONE", "完成"), track.Result.Path)
					if track.Result.Warning != "" {
						_, _ = fmt.Fprintf(out, "  %s: %s\n", i18n.T("Warning", "提示"), track.Result.Warning)
					}
				}
			case download.StateFailed, download.StateNeedsGrant:
				_, _ = fmt.Fprintf(out, "[%d/%d] %s — %s: %v\n", idx+1, total, track.Task.Track.Title, i18n.T("FAILED", "失败"), track.Err)
			}
		},
	}

	if tty {
		hooks.TickInterval = 250 * time.Millisecond
		hooks.OnRender = func(s *download.Scheduler, final bool) {
			job := &s.Jobs[0]
			now := time.Now()
			var saved, skipped, failed, active int
			for _, tr := range job.Tracks {
				switch tr.State {
				case download.StateCompleted:
					if tr.Skipped {
						skipped++
					} else {
						saved++
					}
				case download.StateFailed, download.StateNeedsGrant:
					failed++
				case download.StateDownloading, download.StateCanceling:
					active++
				}
			}
			cooldownUntil := s.EarliestCooldown()
			done := saved + skipped
			statusText := i18n.T("Downloading", "下载中")
			switch {
			case final && failed > 0:
				statusText = i18n.T("Failed", "部分失败")
			case final:
				statusText = i18n.T("Done", "已完成")
			case !cooldownUntil.IsZero() && cooldownUntil.After(now) && active == 0:
				left := (cooldownUntil.Sub(now) + time.Second - 1) / time.Second
				statusText = i18n.Tf("Cooldown %02d:%02d", "限流 %02d:%02d", left/60, left%60)
			case active == 0 && done+failed < len(job.Tracks):
				statusText = i18n.T("Queued", "等待中")
			}

			var dynamicLines []string
			summary := i18n.Tf(
				"Status: %s · Tracks: %d/%d · Saved %d · Skipped %d · Failed %d · %s",
				"状态：%s · 曲目：%d/%d · 已保存 %d · 跳过 %d · 失败 %d · %s",
				statusText, done, len(job.Tracks), saved, skipped, failed, formatCLISpeed(s.Speed.Speed),
			)
			dynamicLines = append(dynamicLines, summary)
			for i, tr := range job.Tracks {
				if tr.State == download.StateDownloading {
					p := tr.Progress
					phase := p.Phase
					if p.Bytes > 0 {
						phase = formatCLIProgress(p.Bytes, p.Total)
					}
					if phase == "" {
						phase = i18n.T("Preparing download", "准备下载")
					}
					dynamicLines = append(dynamicLines, fmt.Sprintf("  [%d/%d] %s · %s", i+1, len(job.Tracks), phase, tr.Task.Track.Title))
				}
			}
			var finalLines []string
			if final {
				if job.Last.Path != "" {
					finalLines = append(finalLines, i18n.Tf("Saved Path: %s", "保存路径：%s", job.Last.Path))
				}
				if saveWarn != "" {
					finalLines = append(finalLines, saveWarn)
				}
				for i, tr := range job.Tracks {
					if (tr.State == download.StateFailed || tr.State == download.StateNeedsGrant) && tr.Err != nil {
						finalLines = append(finalLines, fmt.Sprintf("  [%d/%d] %s — %s: %v", i+1, len(job.Tracks), tr.Task.Track.Title, i18n.T("FAILED", "失败"), tr.Err))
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
	}

	batchErr := download.RunBatch(ctx, sched, opts.overwrite, hooks)

	if !tty && len(sched.Jobs[0].Tracks) > 1 {
		var saved, skipped, failed int
		for _, tr := range sched.Jobs[0].Tracks {
			switch tr.State {
			case download.StateCompleted:
				if tr.Skipped {
					skipped++
				} else {
					saved++
				}
			case download.StateFailed, download.StateNeedsGrant:
				failed++
			}
		}
		_, _ = fmt.Fprintln(out, i18n.Tf(
			"Finished: %d saved, %d skipped, %d failed",
			"下载结束：成功 %d 首，跳过 %d 首，失败 %d 首",
			saved, skipped, failed,
		))
	}
	return batchErr
}
