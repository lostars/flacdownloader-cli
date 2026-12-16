package ui

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type maintenanceStatus bool

type startupCheckWarning string

type stateSaved struct {
	err error
}

// startupTask describes an asynchronous background task launched once when the
// interactive CLI starts. New startup checks or maintenance operations can be
// added simply by appending a startupTask entry in startupTasks().
type startupTask struct {
	name    string
	timeout time.Duration
	run     func(ctx context.Context) tea.Msg
}

func (m *Model) startupTasks() []startupTask {
	// Snapshot all Model fields synchronously on the main goroutine before
	// handing closures to Bubble Tea's background workers (avoids data races
	// with Update() mutating m.cfg.FDSP, etc.).
	client := m.client
	baseCtx := m.ctx
	cfg := m.cfg
	stateDir := m.paths.State

	return []startupTask{
		{
			name:    "maintenance",
			timeout: 8 * time.Second,
			run: func(ctx context.Context) tea.Msg {
				if client == nil {
					return maintenanceStatus(false)
				}
				enabled, err := client.Maintenance(ctx)
				return maintenanceStatus(enabled && err == nil)
			},
		},
		{
			name:    "config-check",
			timeout: 8 * time.Second,
			run: func(ctx context.Context) tea.Msg {
				return checkStartupConfig(ctx, baseCtx, client, cfg)
			},
		},
		{
			name:    "stale-checkpoints",
			timeout: 15 * time.Second,
			run: func(_ context.Context) tea.Msg {
				_, _ = download.CleanStaleCheckpoints(stateDir, download.DefaultStaleCheckpointAge)
				return nil
			},
		},
	}
}

func (m *Model) runStartupTasks() []tea.Cmd {
	tasks := m.startupTasks()
	cmds := make([]tea.Cmd, 0, len(tasks))
	baseCtx := m.ctx
	for _, task := range tasks {
		t := task
		cmds = append(cmds, func() tea.Msg {
			ctx := baseCtx
			var cancel context.CancelFunc
			if t.timeout > 0 {
				ctx, cancel = context.WithTimeout(baseCtx, t.timeout)
				defer cancel()
			}
			return t.run(ctx)
		})
	}
	return cmds
}

func (m *Model) startupCheck() tea.Cmd {
	for _, task := range m.startupTasks() {
		if task.name == "config-check" {
			t := task
			baseCtx := m.ctx
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(baseCtx, t.timeout)
				defer cancel()
				return t.run(ctx)
			}
		}
	}
	return nil
}

func checkStartupConfig(ctx, baseCtx context.Context, client interface {
	CheckBypass(context.Context, string, string) error
}, cfg config.Config) tea.Msg {
	if server := strings.TrimSpace(cfg.CFBypassForScrapingServer); server != "" {
		if client == nil {
			return nil
		}
		if err := client.CheckBypass(ctx, server, cfg.CFBypassForScrapingServerToken); err != nil {
			if baseCtx.Err() != nil {
				return nil
			}
			return startupCheckWarning(i18n.Tf("Bypass check failed: %s", "Bypass 检查失败：%s", err.Error()))
		}
		return nil
	}

	grant := strings.TrimSpace(cfg.FDSP)
	if grant == "" {
		return startupCheckWarning(i18n.T("fd_sp is not configured; set fd_sp or bypass server before downloading", "未配置 fd_sp，下载前请配置 fd_sp 或 bypass 服务"))
	}
	exp, err := config.Expiry(grant)
	if err != nil {
		return startupCheckWarning(i18n.T("fd_sp format is invalid; check your config", "fd_sp 格式无效，请检查配置"))
	}
	if !exp.After(time.Now()) {
		return startupCheckWarning(i18n.T("fd_sp has expired; please renew it", "fd_sp 已过期，请更新配置"))
	}
	return nil
}

type persistedJob struct {
	ID        int              `json:"id"`
	Title     string           `json:"title"`
	Name      string           `json:"name,omitempty"`
	Artist    string           `json:"artist,omitempty"`
	Source    site.Source      `json:"source,omitempty"`
	Quality   string           `json:"quality,omitempty"`
	Format    site.Format      `json:"format"`
	Output    string           `json:"output"`
	Album     *site.Album      `json:"album,omitempty"`
	SavedPath string           `json:"saved_path,omitempty"`
	Warning   string           `json:"warning,omitempty"`
	Tracks    []persistedTrack `json:"tracks"`
}

type persistedTrack struct {
	Track   site.Track `json:"track"`
	State   string     `json:"state"`
	Issue   string     `json:"issue,omitempty"`
	Skipped bool       `json:"skipped,omitempty"`
}

func encodeTrackState(st jobState) string {
	switch st {
	case completed:
		return "completed"
	case downloadFailed:
		return "failed"
	case needsGrant:
		return "needs_grant"
	default:
		return "canceled"
	}
}

func decodeTrackState(raw string) jobState {
	switch raw {
	case "completed":
		return completed
	case "failed":
		return downloadFailed
	case "needs_grant":
		return needsGrant
	default:
		return canceled
	}
}

func encodeQueueState(items []queueItem) json.RawMessage {
	if len(items) == 0 {
		return nil
	}
	out := make([]persistedJob, 0, len(items))
	for _, job := range items {
		if job.deleting || len(job.tracks) == 0 {
			continue
		}
		var alb *site.Album
		if job.tracks[0].task.Album != nil {
			copyAlb := *job.tracks[0].task.Album
			copyAlb.Tracks = nil
			alb = &copyAlb
		}
		pj := persistedJob{
			ID:        job.id,
			Title:     job.title,
			Name:      job.displayName(),
			Artist:    job.displayArtist(),
			Source:    job.sourceValue(),
			Quality:   job.displayQuality(),
			Format:    job.tracks[0].task.Format,
			Output:    job.output,
			Album:     alb,
			SavedPath: job.last.Path,
			Warning:   job.last.Warning,
			Tracks:    make([]persistedTrack, 0, len(job.tracks)),
		}
		for _, t := range job.tracks {
			pj.Tracks = append(pj.Tracks, persistedTrack{
				Track:   t.task.Track,
				State:   encodeTrackState(t.state),
				Issue:   t.issue,
				Skipped: t.skipped,
			})
		}
		out = append(out, pj)
	}
	if len(out) == 0 {
		return nil
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return data
}

func decodeQueueState(raw json.RawMessage) ([]queueItem, int) {
	if len(raw) == 0 {
		return nil, 0
	}
	var saved []persistedJob
	if err := json.Unmarshal(raw, &saved); err != nil {
		return nil, 0
	}
	items := make([]queueItem, 0, len(saved))
	maxID := 0
	for _, pj := range saved {
		if len(pj.Tracks) == 0 {
			continue
		}
		id := pj.ID
		if id > maxID {
			maxID = id
		}
		var alb *site.Album
		if pj.Album != nil {
			copyAlb := *pj.Album
			alb = &copyAlb
		}
		tracks := make([]queueTrack, 0, len(pj.Tracks))
		for _, pt := range pj.Tracks {
			tracks = append(tracks, queueTrack{
				task: download.Task{
					Track:  pt.Track,
					Format: pj.Format,
					Album:  alb,
				},
				state:   decodeTrackState(pt.State),
				issue:   pt.Issue,
				skipped: pt.Skipped,
			})
		}
		items = append(items, queueItem{
			id:             id,
			title:          pj.Title,
			name:           pj.Name,
			artist:         pj.Artist,
			source:         pj.Source,
			quality:        pj.Quality,
			output:         pj.Output,
			resolvedOutput: resolveOutputDir(pj.Output),
			tracks:         tracks,
			last: download.Result{
				Path:    pj.SavedPath,
				Warning: pj.Warning,
			},
		})
	}
	// Ensure every restored job has a unique positive ID.
	for i := range items {
		if items[i].id <= 0 {
			maxID++
			items[i].id = maxID
		}
	}
	return items, maxID
}

func (m *Model) persistState() tea.Cmd {
	statePath := m.paths.StateFile()
	if statePath == "" {
		return nil
	}
	if m.stateSavePending {
		m.stateSaveDirty = true
		return nil
	}
	m.stateSavePending = true
	history := append([]string(nil), m.searchHistory...)
	queueRaw := encodeQueueState(m.queue.items)
	return func() tea.Msg {
		err := config.SaveState(statePath, config.AppState{
			Version:       config.AppStateVersion,
			SearchHistory: history,
			QueueJobs:     queueRaw,
		})
		return stateSaved{err: err}
	}
}
