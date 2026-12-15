package ui

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type jobState uint8

const (
	queued jobState = iota
	downloading
	needsGrant
	rateLimited
	canceling
	completed
	downloadFailed
	canceled
)

const (
	siteGroup = iota
	sourceGroup
)

const (
	conflictAsk uint8 = iota
	conflictSkipAll
	conflictOverwriteAll
)

type queueAction uint8

const (
	queueActionNone queueAction = iota
	queueActionClearCompleted
	queueActionDeleteJob
)

type queueItem struct {
	id                            int
	title, output, resolvedOutput string
	name, artist, quality         string
	source                        site.Source
	tracks                        []queueTrack
	nextAt                        time.Time
	last                          download.Result
	conflictPolicy                uint8
	deleting                      bool
}

type queueTrack struct {
	task         download.Task
	state        jobState
	issue        string
	retryAt      time.Time
	retryGroup   int
	progress     download.Event
	conflictPath string
	reply        chan bool
	skipped      bool
}

func (j queueItem) jobKey(index int) int {
	if j.id > 0 {
		return j.id
	}
	return index
}

func (j queueItem) displayName() string {
	if s := strings.TrimSpace(j.name); s != "" {
		return s
	}
	if len(j.tracks) > 0 {
		if alb := j.tracks[0].task.Album; alb != nil && strings.TrimSpace(alb.Title) != "" {
			return strings.TrimSpace(albumTitle(*alb))
		}
		if t := strings.TrimSpace(trackTitle(j.tracks[0].task.Track)); t != "" {
			return t
		}
	}
	return strings.TrimSpace(j.title)
}

func (j queueItem) displayArtist() string {
	if s := strings.TrimSpace(j.artist); s != "" {
		return s
	}
	if len(j.tracks) > 0 {
		if alb := j.tracks[0].task.Album; alb != nil && strings.TrimSpace(alb.Artist) != "" {
			return strings.TrimSpace(alb.Artist)
		}
		if a := strings.TrimSpace(j.tracks[0].task.Track.Artist); a != "" {
			return a
		}
	}
	return "—"
}

func (j queueItem) sourceValue() site.Source {
	if j.source != "" {
		return j.source
	}
	if len(j.tracks) > 0 {
		if alb := j.tracks[0].task.Album; alb != nil && alb.Source != "" {
			return alb.Source
		}
		return j.tracks[0].task.Track.Source
	}
	return ""
}

func (j queueItem) displaySource() string {
	if s := j.sourceValue(); s != "" {
		return s.String()
	}
	return "—"
}

func (j queueItem) displayQuality() string {
	if s := strings.TrimSpace(j.quality); s != "" {
		return s
	}
	if len(j.tracks) > 0 {
		if lbl := strings.TrimSpace(j.tracks[0].task.Format.Label); lbl != "" {
			return lbl
		}
	}
	return "—"
}

func (j queueItem) state() jobState {
	var states [canceled + 1]bool
	for _, track := range j.tracks {
		states[track.state] = true
	}
	for _, state := range [...]jobState{canceling, needsGrant, downloading, rateLimited, queued, canceled, downloadFailed} {
		if states[state] {
			return state
		}
	}
	return completed
}

func (j queueItem) finished() int {
	var total int
	for _, track := range j.tracks {
		if track.state == completed {
			total++
		}
	}
	return total
}

type trackKey struct {
	job, track int
}

type downloadQueue struct {
	items     []queueItem
	runs      map[trackKey]downloadRun
	runID     int
	nextJobID int
	wakeAt    time.Time

	open, confirming bool
	cursor, choice   int
	scrollOff        int
	confirmJobKey    int
	confirmTrack     int

	actionConfirm queueAction
	actionChoice  int
	actionJobKey  int

	sampledAt time.Time
	received  int64
	speed     float64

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

type downloadRun struct {
	id     int
	group  int
	cancel context.CancelFunc
	events chan workerEvent
	grant  string
}

type workerEvent struct {
	key      trackKey
	id       int
	progress *download.Event
	path     string
	reply    chan bool
	result   download.Result
	err      error
}

type reporter struct {
	ctx context.Context
	key trackKey
	id  int
	out chan<- workerEvent
}

func (r reporter) Progress(event download.Event) {
	select {
	case r.out <- workerEvent{key: r.key, id: r.id, progress: &event}:
	case <-r.ctx.Done():
	}
}

func (r reporter) Overwrite(ctx context.Context, path string) (bool, error) {
	reply := make(chan bool, 1)
	select {
	case r.out <- workerEvent{key: r.key, id: r.id, path: path, reply: reply}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case yes := <-reply:
		return yes, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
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

func resolveOutputDir(dir string) string {
	if dir == "" {
		return ""
	}
	if expanded, err := config.ExpandPath(dir); err == nil {
		dir = expanded
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func (q *downloadQueue) findJobIndex(keyJob int) int {
	if keyJob > 0 {
		for i := range q.items {
			if q.items[i].id == keyJob {
				return i
			}
		}
	}
	if keyJob >= 0 && keyJob < len(q.items) && q.items[keyJob].id == 0 {
		return keyJob
	}
	return -1
}

func (q *downloadQueue) track(key trackKey) *queueTrack {
	idx := q.findJobIndex(key.job)
	if idx < 0 || key.track < 0 || key.track >= len(q.items[idx].tracks) {
		return nil
	}
	return &q.items[idx].tracks[key.track]
}

func (q *downloadQueue) hasActiveRunsForJob(jobKey int) bool {
	for k := range q.runs {
		if k.job == jobKey {
			return true
		}
	}
	return false
}

func (q *downloadQueue) completedCount() int {
	n := 0
	for _, job := range q.items {
		if !job.deleting && job.state() == completed {
			n++
		}
	}
	return n
}

func (m *Model) enqueue(tasks []download.Task, name string) tea.Cmd {
	q := &m.queue
	q.nextJobID++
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
	job := queueItem{
		id:             q.nextJobID,
		title:          name,
		name:           itemName,
		artist:         artist,
		source:         source,
		quality:        quality,
		output:         m.cfg.OutputDir,
		resolvedOutput: resolveOutputDir(m.cfg.OutputDir),
		tracks:         make([]queueTrack, len(tasks)),
	}
	for i, task := range tasks {
		job.tracks[i].task = task
	}
	// Newest jobs appear at the top of the queue.
	q.items = append([]queueItem{job}, q.items...)
	if q.open && len(q.items) > 1 {
		q.cursor = min(q.cursor+1, len(q.items)-1)
	} else {
		q.cursor = 0
		q.scrollOff = 0
	}
	q.rev++
	m.bodyCache = nil
	m.showToast(i18n.Tf("Added to download queue #%d", "已加入下载队列 #%d", job.id))
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) startQueued() tea.Cmd {
	q := &m.queue
	if m.quitting {
		return nil
	}
	limits := [2]int{m.cfg.SiteDownloadConcurrency, m.cfg.SourceDownloadConcurrency}
	now := time.Now()
	var wakeAt time.Time
	wakeBy := func(at time.Time) {
		if wakeAt.IsZero() || at.Before(wakeAt) {
			wakeAt = at
		}
	}
	var active [2]int
	var cooling [2]bool
	var waitingForGrant bool
	for _, run := range q.runs {
		active[run.group]++
	}
	for i := range q.items {
		job := &q.items[i]
		if job.deleting {
			continue
		}
		for j := range job.tracks {
			track := &job.tracks[j]
			switch track.state {
			case needsGrant:
				waitingForGrant = true
			case rateLimited:
				if track.retryAt.After(now) {
					cooling[track.retryGroup] = true
					wakeBy(track.retryAt)
				} else {
					track.state, track.issue = queued, ""
					q.rev++
				}
			}
		}
	}

	var commands []tea.Cmd
	if !waitingForGrant {
		interval := time.Duration(m.cfg.AlbumTrackIntervalMS) * time.Millisecond
	jobs:
		for i := range q.items {
			job := &q.items[i]
			if job.deleting {
				continue
			}
			jk := job.jobKey(i)
			for j := range job.tracks {
				// Bound workers still preparing a URL or waiting on a different group.
				if len(q.runs)-limits[siteGroup] >= limits[sourceGroup] {
					break jobs
				}
				track := &job.tracks[j]
				key := trackKey{job: jk, track: j}
				group := downloadGroup(track.task)
				if track.state != queued || active[group] >= limits[group] || cooling[group] || q.taskRunning(key) {
					continue
				}
				if job.nextAt.After(now) {
					wakeBy(job.nextAt)
					break
				}
				commands = append(commands, m.startTrack(i, key, group))
				active[group]++
				if len(job.tracks) > 1 && interval > 0 {
					job.nextAt = time.Now().Add(interval)
				}
			}
		}
	}
	if !wakeAt.Equal(q.wakeAt) {
		q.wakeAt = wakeAt
		if !wakeAt.IsZero() {
			commands = append(commands, tea.Tick(max(0, time.Until(wakeAt)), func(time.Time) tea.Msg {
				return queueWake{wakeAt}
			}))
		}
	}
	return tea.Batch(commands...)
}

// Use the first delivery path until the worker has selected an audio URL.
func downloadGroup(task download.Task) int {
	if task.Track.Source == site.Qobuz {
		return sourceGroup
	}
	return siteGroup
}

func (q *downloadQueue) outputKey(index int) string {
	job := &q.items[index]
	if job.resolvedOutput != "" {
		return job.resolvedOutput
	}
	return resolveOutputDir(job.output)
}

func (q *downloadQueue) taskRunning(key trackKey) bool {
	jobIdx := q.findJobIndex(key.job)
	if jobIdx < 0 || key.track < 0 || key.track >= len(q.items[jobIdx].tracks) {
		return false
	}
	jobOut := q.outputKey(jobIdx)
	task := q.items[jobIdx].tracks[key.track].task
	for other := range q.runs {
		otherIdx := q.findJobIndex(other.job)
		if otherIdx < 0 || other.track < 0 || other.track >= len(q.items[otherIdx].tracks) {
			continue
		}
		current := q.items[otherIdx].tracks[other.track].task
		if jobOut == q.outputKey(otherIdx) && task.Track.Source == current.Track.Source &&
			task.Track.ID == current.Track.ID && task.Format.ID == current.Format.ID &&
			(task.Album == nil && current.Album == nil ||
				task.Album != nil && current.Album != nil && task.Album.ID == current.Album.ID) {
			return true
		}
	}
	return false
}

func (m *Model) startTrack(jobIndex int, key trackKey, group int) tea.Cmd {
	q := &m.queue
	job := &q.items[jobIndex]
	track := &job.tracks[key.track]
	task := track.task
	track.state, track.issue = downloading, ""
	track.progress = download.Event{Phase: i18n.T("Preparing download", "准备下载")}
	parent := m.ctx
	ctx, cancel := context.WithCancel(parent)
	events := make(chan workerEvent, 8)
	q.runID++
	id := q.runID
	if q.runs == nil {
		q.runs = make(map[trackKey]downloadRun)
	}
	q.runs[key] = downloadRun{id: id, group: group, cancel: cancel, events: events, grant: m.cfg.FDSP}
	if q.sampledAt.IsZero() {
		q.sampledAt = time.Now()
	}
	manager := download.Manager{
		Site:      m.client,
		StateDir:  m.paths.State,
		OutputDir: job.output,
		Cfg:       m.cfg,
		Covers:    m.covers,
	}
	q.rev++

	go func() {
		defer cancel()
		defer close(events)
		result, err := manager.Download(ctx, task, reporter{ctx: ctx, key: key, id: id, out: events})
		select {
		case events <- workerEvent{key: key, id: id, result: result, err: err}:
		case <-parent.Done():
		}
	}()
	return nextEvent(events)
}

func (m *Model) handleWorker(msg workerEvent) tea.Cmd {
	q := &m.queue
	run, ok := q.runs[msg.key]
	if !ok || msg.id != run.id {
		return nil
	}
	jobIdx := q.findJobIndex(msg.key.job)
	if jobIdx < 0 || msg.key.track < 0 || msg.key.track >= len(q.items[jobIdx].tracks) {
		delete(q.runs, msg.key)
		return nil
	}
	job := &q.items[jobIdx]
	track := &job.tracks[msg.key.track]
	switch {
	case msg.progress != nil:
		var dispatch, saveCmd tea.Cmd
		if track.state != canceling && !job.deleting {
			progress := *msg.progress
			var grantSaved bool
			grantSaved, saveCmd = m.savePreparedGrant(run.grant, progress.Grant)
			progress.Grant = ""
			if track.progress.Phase != progress.Phase {
				q.rev++
			}
			track.progress = progress
			q.received += progress.Received
			if progress.Remaining != nil && (grantSaved || run.grant == m.cfg.FDSP) {
				m.remain = progress.Remaining
			}
			groupChanged := false
			if host := progress.MediaHost; host != "" {
				group := sourceGroup
				if site.IsSiteHost(host) {
					group = siteGroup
				}
				if run.group != group {
					run.group = group
					q.runs[msg.key] = run
					groupChanged = true
				}
			}
			if grantSaved {
				dispatch = m.resumeWithGrant()
			} else if groupChanged {
				dispatch = m.startQueued()
			}
		}
		return tea.Batch(nextEvent(run.events), saveCmd, dispatch)
	case msg.reply != nil:
		if track.state != canceling && !job.deleting {
			switch job.conflictPolicy {
			case conflictSkipAll:
				msg.reply <- false
				q.rev++
			case conflictOverwriteAll:
				msg.reply <- true
				q.rev++
			default:
				track.reply, track.conflictPath = msg.reply, job.pathForDisplay(msg.path)
				q.rev++
			}
		} else {
			msg.reply <- false
		}
		return nextEvent(run.events)
	}

	delete(q.runs, msg.key)
	q.rev++
	track.reply, track.conflictPath = nil, ""
	if q.confirming && q.confirmJobKey == msg.key.job && q.confirmTrack == msg.key.track {
		q.confirming = false
	}
	if msg.err == nil {
		track.state, track.skipped = completed, msg.result.Skipped
		job.last = msg.result
		if msg.result.Path != "" {
			savedPath := msg.result.Path
			if abs, err := filepath.Abs(savedPath); err == nil {
				savedPath = abs
			}
			if track.task.Album != nil {
				savedPath = filepath.Dir(savedPath)
			}
			job.last.Path = savedPath
		}
	} else {
		var response *site.HTTPError
		switch {
		case track.state == canceling || job.deleting || errors.Is(msg.err, context.Canceled):
			track.state = canceled
		case errors.Is(msg.err, site.ErrCredential) && run.grant != m.cfg.FDSP:
			track.state = queued
		case errors.Is(msg.err, site.ErrCredential):
			track.state, track.issue = needsGrant, msg.err.Error()
			m.grantRejected = true
		case errors.As(msg.err, &response) && response.Status == http.StatusTooManyRequests && !response.RetryAt.IsZero():
			if response.RetryAt.After(time.Now()) {
				track.state, track.issue, track.retryAt = rateLimited, msg.err.Error(), response.RetryAt
				retryGroup := run.group
				if response.Host != "" {
					if site.IsSiteHost(response.Host) {
						retryGroup = siteGroup
					} else {
						retryGroup = sourceGroup
					}
				}
				track.retryGroup = retryGroup
			} else {
				track.state = queued
			}
		default:
			track.state, track.issue = downloadFailed, msg.err.Error()
		}
	}

	var extraCmd tea.Cmd
	if job.deleting && !q.hasActiveRunsForJob(msg.key.job) {
		extraCmd = m.finalizeDeletingJob(msg.key.job)
	}
	if m.quitting {
		if len(q.runs) == 0 {
			return tea.Quit
		}
		return extraCmd
	}
	cmd := m.startQueued()
	if len(q.runs) == 0 {
		q.speed, q.received, q.sampledAt = 0, 0, time.Time{}
	}
	return tea.Batch(extraCmd, cmd, m.persistState())
}

type queueWake struct{ at time.Time }

func (m *Model) wakeQueue(msg queueWake) tea.Cmd {
	if !msg.at.Equal(m.queue.wakeAt) {
		return nil
	}
	m.queue.wakeAt = time.Time{}
	return m.startQueued()
}

func (m *Model) resumeWithGrant() tea.Cmd {
	for i := range m.queue.items {
		if m.queue.items[i].deleting {
			continue
		}
		for j := range m.queue.items[i].tracks {
			track := &m.queue.items[i].tracks[j]
			if track.state == needsGrant {
				track.state, track.issue = queued, ""
			}
		}
	}
	m.queue.rev++
	return m.startQueued()
}

func (m *Model) cancelJob(index int) tea.Cmd {
	q := &m.queue
	job := &q.items[index]
	jk := job.jobKey(index)
	for i := range job.tracks {
		track := &job.tracks[i]
		switch track.state {
		case downloading:
			key := trackKey{job: jk, track: i}
			q.cancelRun(key, q.runs[key])
		case queued, needsGrant, rateLimited:
			track.state = canceled
		}
	}
	q.rev++
	return tea.Batch(m.startQueued(), m.persistState())
}

func (q *downloadQueue) cancelRun(key trackKey, run downloadRun) {
	if q.confirming && q.confirmJobKey == key.job && q.confirmTrack == key.track {
		q.confirming = false
	}
	track := q.track(key)
	if track != nil {
		track.state = canceling
		if track.reply != nil {
			track.reply <- false
			track.reply, track.conflictPath = nil, ""
		}
	}
	if run.cancel != nil {
		run.cancel()
	}
}

func (m *Model) retryJob(index int) tea.Cmd {
	job := &m.queue.items[index]
	if job.deleting {
		return nil
	}
	if state := job.state(); state != canceled && state != downloadFailed && state != needsGrant {
		return nil
	}
	for i := range job.tracks {
		track := &job.tracks[i]
		if track.state == canceled || track.state == downloadFailed || track.state == needsGrant {
			track.state, track.issue = queued, ""
		}
	}
	job.nextAt = time.Time{}
	job.conflictPolicy = conflictAsk
	m.queue.rev++
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) retryAllJobs() tea.Cmd {
	retried := 0
	for idx := range m.queue.items {
		job := &m.queue.items[idx]
		if job.deleting {
			continue
		}
		if state := job.state(); state != canceled && state != downloadFailed && state != needsGrant {
			continue
		}
		changed := false
		for i := range job.tracks {
			track := &job.tracks[i]
			if track.state == canceled || track.state == downloadFailed || track.state == needsGrant {
				track.state, track.issue = queued, ""
				changed = true
			}
		}
		if changed {
			job.nextAt = time.Time{}
			job.conflictPolicy = conflictAsk
			retried++
		}
	}
	if retried == 0 {
		return m.showToast(i18n.T("No failed or canceled jobs to retry", "没有可重试的失败或已取消任务"))
	}
	m.queue.rev++
	m.showToast(i18n.Tf("Retrying %d jobs", "已重试 %d 个任务", retried))
	return tea.Batch(m.startQueued(), m.persistState())
}

func (m *Model) clearCompletedJobs() tea.Cmd {
	q := &m.queue
	kept := make([]queueItem, 0, len(q.items))
	removed := 0
	for _, job := range q.items {
		if !job.deleting && job.state() == completed {
			removed++
			continue
		}
		kept = append(kept, job)
	}
	if removed == 0 {
		return m.showToast(i18n.T("No completed jobs to clear", "没有可清空的已完成任务"))
	}
	q.items = kept
	q.rev++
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
	job := &q.items[idx]
	jk := job.jobKey(idx)
	if q.confirming && q.confirmJobKey == jk {
		q.confirming = false
	}
	if q.hasActiveRunsForJob(jk) {
		job.deleting = true
		for i := range job.tracks {
			track := &job.tracks[i]
			switch track.state {
			case downloading:
				key := trackKey{job: jk, track: i}
				q.cancelRun(key, q.runs[key])
			case queued, needsGrant, rateLimited:
				track.state = canceled
			}
		}
		q.rev++
		m.showToast(i18n.T("Stopping job and removing temporary files…", "正在停止任务并清理临时文件…"))
		return m.startQueued()
	}
	return m.removeJobAndCleanup(idx)
}

func (m *Model) finalizeDeletingJob(jobKey int) tea.Cmd {
	idx := m.queue.findJobIndex(jobKey)
	if idx < 0 {
		return nil
	}
	return m.removeJobAndCleanup(idx)
}

func (m *Model) removeJobAndCleanup(idx int) tea.Cmd {
	q := &m.queue
	job := q.items[idx]
	var unfinished []download.Task
	for _, t := range job.tracks {
		if t.state != completed {
			unfinished = append(unfinished, t.task)
		}
	}
	q.items = append(q.items[:idx], q.items[idx+1:]...)
	q.rev++
	m.clampCursor(queuePage)

	var cleanCmd tea.Cmd
	if len(unfinished) > 0 {
		stateDir, outputDir, cfg := m.paths.State, job.output, m.cfg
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
	for _, job := range q.items {
		if job.deleting {
			continue
		}
		if st := job.state(); st == canceled || st == downloadFailed || st == needsGrant {
			return true
		}
	}
	return false
}

func (q *downloadQueue) unfinishedCounts() (active, waiting int) {
	for _, job := range q.items {
		for _, track := range job.tracks {
			switch track.state {
			case downloading, canceling:
				active++
			case queued, rateLimited, needsGrant:
				waiting++
			}
		}
	}
	if active == 0 && len(q.runs) > 0 {
		active = len(q.runs)
	}
	return active, waiting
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
	cleanup := m.clearKittyCover()
	m.quitting = true
	if len(m.queue.runs) == 0 {
		if cleanup != nil {
			return tea.Sequence(cleanup, tea.Quit)
		}
		return tea.Quit
	}
	for key, run := range m.queue.runs {
		m.queue.cancelRun(key, run)
	}
	return cleanup
}

func (q *downloadQueue) sample(now time.Time) {
	if len(q.runs) != 0 && !q.sampledAt.IsZero() && now.After(q.sampledAt) {
		q.speed = float64(q.received) / now.Sub(q.sampledAt).Seconds()
	} else {
		q.speed = 0
	}
	q.received, q.sampledAt = 0, now
}

func (q *downloadQueue) cooldown() time.Time {
	var retryAt time.Time
	for _, job := range q.items {
		for _, track := range job.tracks {
			if track.state == rateLimited && (retryAt.IsZero() || track.retryAt.Before(retryAt)) {
				retryAt = track.retryAt
			}
		}
	}
	return retryAt
}
