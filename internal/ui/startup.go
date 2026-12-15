package ui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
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
	return []startupTask{
		{
			name:    "maintenance",
			timeout: 8 * time.Second,
			run: func(ctx context.Context) tea.Msg {
				if m.client == nil {
					return maintenanceStatus(false)
				}
				enabled, err := m.client.Maintenance(ctx)
				return maintenanceStatus(enabled && err == nil)
			},
		},
		{
			name:    "config-check",
			timeout: 8 * time.Second,
			run:     m.runStartupConfigCheck,
		},
		{
			name:    "stale-checkpoints",
			timeout: 15 * time.Second,
			run:     m.runStaleCheckpointCleanup,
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
	cfg := m.cfg
	client := m.client
	ctxBase := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctxBase, 8*time.Second)
		defer cancel()
		return checkStartupConfig(ctx, ctxBase, client, cfg)
	}
}

func (m *Model) runStartupConfigCheck(ctx context.Context) tea.Msg {
	return checkStartupConfig(ctx, m.ctx, m.client, m.cfg)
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

func (m *Model) runStaleCheckpointCleanup(_ context.Context) tea.Msg {
	_, _ = download.CleanStaleCheckpoints(m.paths.State, download.DefaultStaleCheckpointAge)
	return nil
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
	return func() tea.Msg {
		err := config.SaveState(statePath, config.AppState{
			Version:       config.AppStateVersion,
			SearchHistory: history,
		})
		return stateSaved{err: err}
	}
}
