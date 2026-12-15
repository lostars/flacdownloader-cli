package ui

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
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

type queueItem struct {
	title, output, resolvedOutput string
	tracks                        []queueTrack
	nextAt                        time.Time
	last                          download.Result
	conflictPolicy                uint8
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
	items  []queueItem
	runs   map[trackKey]downloadRun
	runID  int
	wakeAt time.Time

	open, confirming bool
	cursor, choice   int
	scrollOff        int
	confirmTrack     int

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

func (m *Model) enqueue(tasks []download.Task, name string) tea.Cmd {
	q := &m.queue
	job := queueItem{
		title:          name,
		output:         m.cfg.OutputDir,
		resolvedOutput: resolveOutputDir(m.cfg.OutputDir),
		tracks:         make([]queueTrack, len(tasks)),
	}
	for i, task := range tasks {
		job.tracks[i].task = task
	}
	q.items = append(q.items, job)
	q.rev++
	m.bodyCache = nil
	m.showToast(i18n.Tf("Added to download queue #%d", "已加入下载队列 #%d", len(q.items)))
	return m.startQueued()
}

func (q *downloadQueue) track(key trackKey) *queueTrack {
	return &q.items[key.job].tracks[key.track]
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
	for _, job := range q.items {
		for i := range job.tracks {
			track := &job.tracks[i]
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
			for j := range job.tracks {
				// Bound workers still preparing a URL or waiting on a different group.
				if len(q.runs)-limits[siteGroup] >= limits[sourceGroup] {
					break jobs
				}
				track := &job.tracks[j]
				key := trackKey{job: i, track: j}
				group := downloadGroup(track.task)
				if track.state != queued || active[group] >= limits[group] || cooling[group] || q.taskRunning(key) {
					continue
				}
				if job.nextAt.After(now) {
					wakeBy(job.nextAt)
					break
				}
				commands = append(commands, m.startTrack(key, group))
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
	jobOut := q.outputKey(key.job)
	task := q.track(key).task
	for other := range q.runs {
		current := q.track(other).task
		if jobOut == q.outputKey(other.job) && task.Track.Source == current.Track.Source &&
			task.Track.ID == current.Track.ID && task.Format.ID == current.Format.ID &&
			(task.Album == nil && current.Album == nil ||
				task.Album != nil && current.Album != nil && task.Album.ID == current.Album.ID) {
			return true
		}
	}
	return false
}

func (m *Model) startTrack(key trackKey, group int) tea.Cmd {
	q := &m.queue
	track := q.track(key)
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
		OutputDir: q.items[key.job].output,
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
	track := q.track(msg.key)
	job := &q.items[msg.key.job]
	switch {
	case msg.progress != nil:
		var dispatch, saveCmd tea.Cmd
		if track.state != canceling {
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
		if track.state != canceling {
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
		}
		return nextEvent(run.events)
	}

	delete(q.runs, msg.key)
	q.rev++
	track.reply, track.conflictPath = nil, ""
	if q.cursor == msg.key.job && q.confirmTrack == msg.key.track {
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
		case track.state == canceling || errors.Is(msg.err, context.Canceled):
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
	if m.quitting {
		if len(q.runs) == 0 {
			return tea.Quit
		}
		return nil
	}
	cmd := m.startQueued()
	if len(q.runs) == 0 {
		q.speed, q.received, q.sampledAt = 0, 0, time.Time{}
	}
	return cmd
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
	for _, job := range m.queue.items {
		for i := range job.tracks {
			track := &job.tracks[i]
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
	for i := range job.tracks {
		track := &job.tracks[i]
		switch track.state {
		case downloading:
			key := trackKey{job: index, track: i}
			q.cancelRun(key, q.runs[key])
		case queued, needsGrant, rateLimited:
			track.state = canceled
		}
	}
	q.rev++
	return m.startQueued()
}

func (q *downloadQueue) cancelRun(key trackKey, run downloadRun) {
	if q.cursor == key.job && q.confirmTrack == key.track {
		q.confirming = false
	}
	track := q.track(key)
	track.state, track.reply, track.conflictPath = canceling, nil, ""
	q.rev++
	run.cancel()
}

func (m *Model) retryJob(index int) tea.Cmd {
	job := &m.queue.items[index]
	if state := job.state(); state != canceled && state != downloadFailed {
		return nil
	}
	for i := range job.tracks {
		track := &job.tracks[i]
		if track.state == canceled || track.state == downloadFailed {
			track.state, track.issue = queued, ""
		}
	}
	job.nextAt = time.Time{}
	job.conflictPolicy = conflictAsk
	m.queue.rev++
	return m.startQueued()
}

func (m *Model) retryAllJobs() tea.Cmd {
	retried := 0
	for idx := range m.queue.items {
		job := &m.queue.items[idx]
		if state := job.state(); state != canceled && state != downloadFailed {
			continue
		}
		changed := false
		for i := range job.tracks {
			track := &job.tracks[i]
			if track.state == canceled || track.state == downloadFailed {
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
	return m.startQueued()
}

func (q *downloadQueue) hasRetryable() bool {
	for _, job := range q.items {
		if st := job.state(); st == canceled || st == downloadFailed {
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
