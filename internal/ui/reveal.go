package ui

import (
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/i18n"
)

type revealResult struct {
	err error
}

var revealFileFn = revealInFileManager

func isRemoteSSHSession(getenv func(string) string) bool {
	return strings.TrimSpace(getenv("SSH_CONNECTION")) != "" ||
		strings.TrimSpace(getenv("SSH_TTY")) != "" ||
		strings.TrimSpace(getenv("SSH_CLIENT")) != ""
}

// windowsExplorerCmdLine builds a raw Windows CreateProcess command line for
// explorer.exe. Explorer uses a custom parser where /select,"<path>" must keep
// the quotes around the path alone so paths with spaces or commas (such as
// multi-artist filenames) are selected instead of split on commas.
func windowsExplorerCmdLine(path string, isDir bool) string {
	clean := strings.ReplaceAll(path, `"`, "")
	if isDir {
		return `explorer.exe "` + clean + `"`
	}
	return `explorer.exe /select,"` + clean + `"`
}

func (m *Model) revealSelectedJob() tea.Cmd {
	real := m.realIndex(queuePage, m.queue.cursor)
	if real < 0 || real >= len(m.queue.sched.Jobs) {
		return nil
	}
	target := strings.TrimSpace(m.queue.sched.Jobs[real].Last.Path)
	if target == "" {
		return m.showToast(i18n.T("No saved file path yet", "该任务尚无已保存路径"))
	}
	if isRemoteSSHSession(os.Getenv) {
		return m.showToast(i18n.T("Remote SSH session; press y to copy path", "远程 SSH 会话无法打开本地目录，请按 y 复制路径"))
	}
	if !revealSupported(os.Getenv) {
		return m.showToast(i18n.T("No desktop environment; press y to copy path", "当前无桌面环境，请按 y 复制路径"))
	}
	info, err := os.Stat(target)
	if err != nil {
		return m.showToast(i18n.T("Saved file no longer exists", "保存的文件已不存在"))
	}
	isDir := info.IsDir()
	baseCtx := m.ctx
	fn := revealFileFn
	return func() tea.Msg {
		return revealResult{err: fn(baseCtx, target, isDir)}
	}
}

func (m *Model) handleRevealResult(msg revealResult) {
	if msg.err != nil {
		m.showToast(i18n.Tf("Failed to open folder: %s (press y to copy path)", "打开目录失败：%s（可按 y 复制路径）", msg.err.Error()))
		return
	}
	m.showToast(i18n.T("Opened in file manager", "已在文件管理器中定位"))
}
