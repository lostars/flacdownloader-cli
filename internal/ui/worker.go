package ui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type jobState = download.TaskState

const (
	queued         = download.StateQueued
	downloading    = download.StateDownloading
	needsGrant     = download.StateNeedsGrant
	rateLimited    = download.StateRateLimited
	canceling      = download.StateCanceling
	completed      = download.StateCompleted
	downloadFailed = download.StateFailed
	canceled       = download.StateCanceled
)

const (
	conflictAsk          = download.ConflictAsk
	conflictSkipAll      = download.ConflictSkipAll
	conflictOverwriteAll = download.ConflictOverwriteAll
)

type queueAction uint8

const (
	queueActionNone queueAction = iota
	queueActionDeleteJob
)

type (
	queueItem   = download.Job
	queueTrack  = download.TrackState
	trackKey    = download.TrackKey
	downloadRun = download.Run
	workerEvent = download.WorkerEvent
)

func jobDisplayName(j queueItem) string {
	if s := strings.TrimSpace(j.Name); s != "" {
		return s
	}
	if len(j.Tracks) > 0 {
		if alb := j.Tracks[0].Task.Album; alb != nil && strings.TrimSpace(alb.Title) != "" {
			return strings.TrimSpace(albumTitle(*alb))
		}
		if t := strings.TrimSpace(trackTitle(j.Tracks[0].Task.Track)); t != "" {
			return t
		}
	}
	return strings.TrimSpace(j.Title)
}

func jobDisplayArtist(j queueItem) string {
	if s := strings.TrimSpace(j.Artist); s != "" {
		return s
	}
	if len(j.Tracks) > 0 {
		if alb := j.Tracks[0].Task.Album; alb != nil && strings.TrimSpace(alb.Artist) != "" {
			return strings.TrimSpace(alb.Artist)
		}
		if a := strings.TrimSpace(j.Tracks[0].Task.Track.Artist); a != "" {
			return a
		}
	}
	return "—"
}

func jobSourceValue(j queueItem) site.Source {
	if j.Source != "" {
		return j.Source
	}
	if len(j.Tracks) > 0 {
		if alb := j.Tracks[0].Task.Album; alb != nil && alb.Source != "" {
			return alb.Source
		}
		return j.Tracks[0].Task.Track.Source
	}
	return ""
}

func jobDisplaySource(j queueItem) string {
	if s := jobSourceValue(j); s != "" {
		return s.String()
	}
	return "—"
}

func jobDisplayQuality(j queueItem) string {
	if s := strings.TrimSpace(j.Quality); s != "" {
		return s
	}
	if len(j.Tracks) > 0 {
		if lbl := strings.TrimSpace(j.Tracks[0].Task.Format.Label); lbl != "" {
			return lbl
		}
	}
	return "—"
}

type downloadQueue struct {
	sched download.Scheduler

	open, confirming bool
	cursor, choice   int
	scrollOff        int
	confirmJobKey    int
	confirmTrack     int

	actionConfirm queueAction
	actionChoice  int
	actionJobKey  int

	rev        int
	tableCache queueTableCache
}

type queueTableCache struct {
	valid  bool
	lang   i18n.Lang
	width  int
	rev    int
	filter string
	count  int
	grid   table
}

func nextEvent(events <-chan workerEvent) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		if !ok {
			return nil
		}
		return event
	}
}

func (m *Model) syncScheduler() {
	s := &m.queue.sched
	s.Site = m.client
	s.StateDir = m.paths.State
	s.Cfg = m.cfg
	s.Covers = m.covers
}

func (q *downloadQueue) findJobIndex(keyJob int) int {
	return q.sched.FindJobIndex(keyJob)
}

func (q *downloadQueue) track(key trackKey) *queueTrack {
	return q.sched.Track(key)
}

func (q *downloadQueue) completedCount() int {
	return q.sched.CompletedCount()
}

func (q *downloadQueue) taskRunning(key trackKey) bool {
	return q.sched.TaskRunning(key)
}

func (m *Model) enqueue(tasks []download.Task, name string) tea.Cmd {
	m.syncScheduler()
	q := &m.queue
	var itemName, artist, quality string
	var source site.Source
	if len(tasks) > 0 {
		first := tasks[0]
		quality = strings.TrimSpace(first.Format.Label)
		if first.Album != nil {
			itemName = strings.TrimSpace(albumTitle(*first.Album))
			artist = strings.TrimSpace(first.Album.Artist)
			source = first.Album.Source
		}
		if itemName == "" {
			itemName = strings.TrimSpace(trackTitle(first.Track))
		}
		if artist == "" {
			artist = strings.TrimSpace(first.Track.Artist)
		}
		if source == "" {
			source = first.Track.Source
		}
	}
	if itemName == "" {
		itemName = name
	}
	tracks := make([]queueTrack, len(tasks))
	for i, task := range tasks {
		tracks[i].Task = task
	}
	job := queueItem{
		Title:          name,
		Name:           itemName,
		Artist:         artist,
		Source:         source,
		Quality:        quality,
		OutputDir:      m.cfg.OutputDir,
		ResolvedOutput: download.ResolveOutputDir(m.cfg.OutputDir),
		Tracks:         tracks,
	}
	// Newest jobs appear at the top of the queue.
	q.sched.AddJob(job, true)
	if q.open && len(q.sched.Jobs) > 1 {
		q.cursor = min(q.cursor+1, len(q.sched.Jobs)-1)
	} else {
		q.cursor = 0
		q.scrollOff = 0
	}
	q.rev++
	m.bodyCache = nil
	m.showAdded()
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) enqueueBatchTracks(tasks []download.Task, failed int) tea.Cmd {
	if len(tasks) == 0 {
		return nil
	}
	m.syncScheduler()
	q := &m.queue
	resolvedOut := download.ResolveOutputDir(m.cfg.OutputDir)
	// Prepend in reverse order so the top-to-bottom selection order is preserved at the top of the queue.
	for _, task := range slices.Backward(tasks) {
		name := strings.TrimSpace(trackTitle(task.Track))
		job := queueItem{
			Title:          name,
			Name:           name,
			Artist:         strings.TrimSpace(task.Track.Artist),
			Source:         task.Track.Source,
			Quality:        strings.TrimSpace(task.Format.Label),
			OutputDir:      m.cfg.OutputDir,
			ResolvedOutput: resolvedOut,
			Tracks:         []queueTrack{{Task: task}},
		}
		q.sched.AddJob(job, true)
	}
	if q.open && len(q.sched.Jobs) > len(tasks) {
		q.cursor = min(q.cursor+len(tasks), len(q.sched.Jobs)-1)
	} else {
		q.cursor = 0
		q.scrollOff = 0
	}
	clear(m.selected)
	m.catalogRev++
	q.rev++
	m.bodyCache = nil
	m.showAdded()
	if failed > 0 {
		m.showToast(i18n.Tf("Enqueued %d track(s) (%d skipped)", "已批量加入 %d 首曲目（跳过 %d 首）", len(tasks), failed))
	} else {
		m.showToast(i18n.Tf("Enqueued %d track(s)", "已批量加入 %d 首曲目", len(tasks)))
	}
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) startQueued() tea.Cmd {
	if m.quitting {
		return nil
	}
	m.syncScheduler()
	q := &m.queue
	started, wakeAt, changed := q.sched.Dispatch(m.ctx, download.DispatchOptions{})
	if changed {
		q.rev++
	}
	commands := make([]tea.Cmd, 0, len(started)+1)
	for _, s := range started {
		commands = append(commands, nextEvent(s.Run.Events))
	}
	if !wakeAt.Equal(q.sched.WakeAt) {
		q.sched.WakeAt = wakeAt
		if !wakeAt.IsZero() {
			commands = append(commands, tea.Tick(max(0, time.Until(wakeAt)), func(time.Time) tea.Msg {
				return queueWake{wakeAt}
			}))
		}
	}
	return tea.Batch(commands...)
}

func (m *Model) handleWorker(msg workerEvent) tea.Cmd {
	m.syncScheduler()
	q := &m.queue
	run, ok := q.sched.Runs[msg.Key]
	if !ok || msg.RunID != run.ID {
		return nil
	}
	out := q.sched.HandleEvent(msg, time.Now())
	if out.Kind == download.EventIgnored {
		return nil
	}
	switch out.Kind {
	case download.EventProgress:
		var dispatch, saveCmd tea.Cmd
		if out.GrantRefreshed {
			m.applyGrant(out.NewGrant, out.GrantExpiry)
			saveCmd = m.persistConfig()
			dispatch = m.startQueued()
		}
		if out.PhaseChanged || out.StateChanged {
			q.rev++
		}
		if out.Remaining != nil {
			m.remain = out.Remaining
		}
		return tea.Batch(nextEvent(run.Events), saveCmd, dispatch)

	case download.EventConflict:
		q.rev++
		if !q.open {
			m.showToast(i18n.T("File conflict awaiting confirmation — press Tab to resolve", "有同名文件待确认，按 Tab 处理"))
		}
		return nextEvent(run.Events)
	}

	q.rev++
	if q.confirming && q.confirmJobKey == msg.Key.Job && q.confirmTrack == msg.Key.Track {
		q.confirming = false
	}

	var extraCmd tea.Cmd
	if out.DeletingJobFinished {
		extraCmd = m.finalizeDeletingJob(msg.Key.Job)
	}
	if m.quitting {
		if len(q.sched.Runs) == 0 {
			var seq []tea.Cmd
			if extraCmd != nil {
				seq = append(seq, extraCmd)
			}
			if saveCmd := m.persistStateNow(); saveCmd != nil {
				seq = append(seq, saveCmd)
			}
			seq = append(seq, tea.Quit)
			return tea.Sequence(seq...)
		}
		return extraCmd
	}
	return tea.Batch(extraCmd, m.startQueued(), m.persistState())
}

type queueWake struct{ at time.Time }

func (m *Model) wakeQueue(msg queueWake) tea.Cmd {
	if !m.queue.sched.Wake(msg.at) {
		return nil
	}
	return m.startQueued()
}

func (m *Model) cancelJob(index int) tea.Cmd {
	q := &m.queue
	if index >= 0 && index < len(q.sched.Jobs) {
		jk := q.sched.Jobs[index].JobKey(index)
		if q.confirming && q.confirmJobKey == jk {
			q.confirming = false
		}
	}
	q.sched.CancelJob(index)
	q.rev++
	return tea.Batch(m.startQueued(), m.persistState())
}

func (q *downloadQueue) cancelRun(key trackKey) {
	if q.confirming && q.confirmJobKey == key.Job && q.confirmTrack == key.Track {
		q.confirming = false
	}
	q.sched.CancelRun(key)
}

func (m *Model) retryJob(index int) tea.Cmd {
	if !m.queue.sched.RetryJob(index) {
		return nil
	}
	m.queue.rev++
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) retryAllJobs() tea.Cmd {
	retried := m.queue.sched.RetryAll()
	if retried == 0 {
		return m.showToast(i18n.T("No failed or canceled jobs to retry", "没有可重试的失败或已取消任务"))
	}
	m.queue.rev++
	m.showToast(i18n.Tf("Retrying %d jobs", "已重试 %d 个任务", retried))
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) clearCompletedJobs() tea.Cmd {
	removed := m.queue.sched.ClearCompleted()
	if removed == 0 {
		return m.showToast(i18n.T("No completed jobs to clear", "没有可清空的已完成任务"))
	}
	m.queue.rev++
	m.clampCursor(queuePage)
	m.showToast(i18n.Tf("Cleared %d completed job(s)", "已清空 %d 个已完成任务", removed))
	return m.persistState()
}

func (m *Model) deleteJobByKey(jobKey int) tea.Cmd {
	q := &m.queue
	idx := q.findJobIndex(jobKey)
	if idx < 0 {
		return nil
	}
	jk := q.sched.Jobs[idx].JobKey(idx)
	if q.confirming && q.confirmJobKey == jk {
		q.confirming = false
	}
	removed, unfinished, outputDir := q.sched.DeleteJob(jobKey)
	if !removed {
		q.rev++
		m.showToast(i18n.T("Stopping job and removing temporary files…", "正在停止任务并清理临时文件…"))
		return m.startQueued()
	}
	return m.finishRemovedJob(unfinished, outputDir)
}

func (m *Model) finalizeDeletingJob(jobKey int) tea.Cmd {
	idx := m.queue.findJobIndex(jobKey)
	if idx < 0 {
		return nil
	}
	unfinished, outputDir := m.queue.sched.RemoveJob(idx)
	return m.finishRemovedJob(unfinished, outputDir)
}

func (m *Model) finishRemovedJob(unfinished []download.Task, outputDir string) tea.Cmd {
	m.queue.rev++
	m.clampCursor(queuePage)

	var cleanCmd tea.Cmd
	if len(unfinished) > 0 {
		stateDir, cfg := m.paths.State, m.cfg
		tasksCopy := unfinished
		cleanCmd = func() tea.Msg {
			download.CleanupTasksTempFiles(stateDir, outputDir, cfg, tasksCopy)
			return nil
		}
		m.showToast(i18n.T("Deleted job and cleaned temporary files", "已删除任务并清理临时文件"))
	} else {
		m.showToast(i18n.T("Deleted completed job", "已删除已完成任务"))
	}
	return tea.Batch(cleanCmd, m.persistState())
}

func (q *downloadQueue) hasRetryable() bool {
	return q.sched.HasRetryable()
}

func (q *downloadQueue) unfinishedCounts() (active, waiting int) {
	return q.sched.UnfinishedCounts()
}

func (q *downloadQueue) hasUnfinished() bool {
	active, waiting := q.unfinishedCounts()
	return active > 0 || waiting > 0
}

func (m *Model) requestQuit() tea.Cmd {
	if m.queue.hasUnfinished() {
		m.quitConfirm = true
		m.quitChoice = 0
		return nil
	}
	return m.quit()
}

func (m *Model) quitConfirmKey(k string) tea.Cmd {
	switch k {
	case "up", "k", "left":
		m.quitChoice = 0
	case "down", "j", "right":
		m.quitChoice = 1
	case "1", "n", "esc":
		m.quitConfirm = false
	case "2", "y", "q", "ctrl+c":
		m.quitConfirm = false
		return m.quit()
	case "enter":
		confirm := m.quitChoice == 1
		m.quitConfirm = false
		if confirm {
			return m.quit()
		}
	}
	return nil
}

func (m *Model) quit() tea.Cmd {
	m.quitConfirm = false
	if m.cancel != nil {
		m.cancel()
	}
	m.cancelCoverFetch()
	rawCleanup := m.resetRawCover()
	kittyCleanup := m.clearKittyCover()
	var cleanup tea.Cmd
	switch {
	case rawCleanup != nil && kittyCleanup != nil:
		cleanup = tea.Batch(rawCleanup, kittyCleanup)
	case rawCleanup != nil:
		cleanup = rawCleanup
	default:
		cleanup = kittyCleanup
	}
	m.quitting = true
	if len(m.queue.sched.Runs) == 0 {
		if cleanup != nil {
			return tea.Sequence(cleanup, tea.Quit)
		}
		return tea.Quit
	}
	for key := range m.queue.sched.Runs {
		m.queue.cancelRun(key)
	}
	return cleanup
}

func (q *downloadQueue) sample(now time.Time) {
	q.sched.Speed.Sample(len(q.sched.Runs) > 0, now)
}

func (q *downloadQueue) cooldown() time.Time {
	return q.sched.EarliestCooldown()
}
