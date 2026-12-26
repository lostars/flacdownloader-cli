package download

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type TaskState uint8

const (
	StateQueued TaskState = iota
	StateDownloading
	StateNeedsGrant
	StateRateLimited
	StateCanceling
	StateCompleted
	StateFailed
	StateCanceled
)

type ConflictPolicy uint8

const (
	ConflictAsk ConflictPolicy = iota
	ConflictSkipAll
	ConflictOverwriteAll
)

type TrackKey struct {
	Job   int
	Track int
}

type WorkerEvent struct {
	Key      TrackKey
	RunID    int
	Progress *Event
	Path     string
	Reply    chan bool
	Result   Result
	Err      error
}

type Run struct {
	ID     int
	Cancel context.CancelFunc
	Events chan WorkerEvent
	Grant  string
}

const MaxRateLimitRetries = 6

type TrackState struct {
	Task             Task
	State            TaskState
	Issue            string
	RetryAt          time.Time
	RetryHost        string
	RateLimitRetries int
	Progress         Event
	Result           Result
	Err              error
	ConflictPath     string
	Reply            chan bool
	Skipped          bool
}

type Job struct {
	ID             int
	Title          string
	OutputDir      string
	ResolvedOutput string
	Name           string
	Artist         string
	Quality        string
	Source         site.Source
	Tracks         []TrackState
	Last           Result
	ConflictPolicy ConflictPolicy
	Deleting       bool
}

func (j Job) JobKey(index int) int {
	if j.ID > 0 {
		return j.ID
	}
	return index
}

func (j Job) State() TaskState {
	var states [StateCanceled + 1]bool
	for _, track := range j.Tracks {
		states[track.State] = true
	}
	for _, state := range [...]TaskState{StateCanceling, StateNeedsGrant, StateDownloading, StateRateLimited, StateQueued, StateCanceled, StateFailed} {
		if states[state] {
			return state
		}
	}
	return StateCompleted
}

func (j Job) Finished() int {
	var total int
	for _, track := range j.Tracks {
		if track.State == StateCompleted {
			total++
		}
	}
	return total
}

func (j Job) PendingConflict() int {
	for i, track := range j.Tracks {
		if track.Reply != nil {
			return i
		}
	}
	return -1
}

func (j Job) DisplayPath(path string) string {
	if j.OutputDir == "" || !filepath.IsAbs(path) {
		return path
	}
	root, err := filepath.Abs(j.OutputDir)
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
	if os.IsPathSeparator(j.OutputDir[len(j.OutputDir)-1]) {
		return j.OutputDir + relative
	}
	return j.OutputDir + string(filepath.Separator) + relative
}

// ResolveOutputDir expands ~ and resolves symlinks for consistent task identity matching.
func ResolveOutputDir(dir string) string {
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

// NormalizeSavedPath converts a completed download path to an absolute path
// (or its album directory when isAlbum is true).
func NormalizeSavedPath(path string, isAlbum bool) string {
	if path == "" {
		return ""
	}
	saved := path
	if abs, err := filepath.Abs(saved); err == nil {
		saved = abs
	}
	if isAlbum {
		saved = filepath.Dir(saved)
	}
	return saved
}

// TryRefreshGrant validates a candidate refreshed fd_sp grant against the
// worker's initial grant and the current config grant.
func TryRefreshGrant(prevGrant, currentGrant, candidate string, now time.Time) (time.Time, bool) {
	if candidate == "" || candidate == prevGrant || candidate == currentGrant {
		return time.Time{}, false
	}
	expiry, err := config.Expiry(candidate)
	if err != nil || !expiry.After(now) {
		return time.Time{}, false
	}
	return expiry, true
}

// SpeedMeter samples rolling download throughput in bytes per second.
type SpeedMeter struct {
	SampledAt time.Time
	Received  int64
	Speed     float64
}

func (m *SpeedMeter) Add(n int64) {
	m.Received += n
}

func (m *SpeedMeter) Start(now time.Time) {
	if m.SampledAt.IsZero() {
		m.SampledAt = now
	}
}

func (m *SpeedMeter) Sample(active bool, now time.Time) float64 {
	if active && !m.SampledAt.IsZero() && now.After(m.SampledAt) {
		m.Speed = float64(m.Received) / now.Sub(m.SampledAt).Seconds()
	} else {
		m.Speed = 0
	}
	m.Received = 0
	m.SampledAt = now
	return m.Speed
}

func (m *SpeedMeter) Reset() {
	m.Speed = 0
	m.Received = 0
	m.SampledAt = time.Time{}
}

type ErrorOutcome struct {
	State         TaskState
	Issue         string
	RetryAt       time.Time
	RetryHost     string
	GrantRejected bool
}

// ClassifyError maps a download failure to its canonical next TaskState.
func ClassifyError(err error, runGrant, currentGrant string, canceling bool, now time.Time) ErrorOutcome {
	if err == nil {
		return ErrorOutcome{State: StateCompleted}
	}
	var response *site.HTTPError
	switch {
	case canceling || errors.Is(err, context.Canceled):
		return ErrorOutcome{State: StateCanceled}
	case errors.Is(err, site.ErrCredential) && runGrant != currentGrant:
		return ErrorOutcome{State: StateQueued}
	case errors.Is(err, site.ErrCredential):
		return ErrorOutcome{State: StateNeedsGrant, Issue: err.Error(), GrantRejected: true}
	case errors.As(err, &response) && response.Status == http.StatusTooManyRequests && !response.RetryAt.IsZero():
		if response.RetryAt.After(now) {
			return ErrorOutcome{
				State:     StateRateLimited,
				Issue:     err.Error(),
				RetryAt:   response.RetryAt,
				RetryHost: response.Host,
			}
		}
		return ErrorOutcome{State: StateQueued}
	default:
		return ErrorOutcome{State: StateFailed, Issue: err.Error()}
	}
}

type DispatchOptions struct {
	// Sink receives events from all newly started workers when non-nil (CLI batch mode).
	// When nil, each worker creates its own buffered Events channel (TUI tea.Cmd mode).
	Sink chan<- WorkerEvent
	// Overwrite handles existing-file prompts synchronously when non-nil (CLI mode).
	// When nil, Overwrite sends a WorkerEvent with a Reply channel (TUI interactive mode).
	Overwrite func(context.Context, string) (bool, error)
}

type StartedRun struct {
	Key TrackKey
	Run Run
}

type EventKind uint8

const (
	EventIgnored EventKind = iota
	EventProgress
	EventConflict
	EventDone
)

type EventOutcome struct {
	Kind                EventKind
	Key                 TrackKey
	JobIndex            int
	PhaseChanged        bool
	StateChanged        bool
	GrantRefreshed      bool
	NewGrant            string
	GrantExpiry         time.Time
	Remaining           *int
	GrantRejected       bool
	DeletingJobFinished bool
	Result              Result
	Err                 error
}

type schedulerObserver struct {
	ctx       context.Context
	key       TrackKey
	runID     int
	out       chan<- WorkerEvent
	overwrite func(context.Context, string) (bool, error)
}

func (o schedulerObserver) Progress(ev Event) {
	copyEv := ev
	select {
	case o.out <- WorkerEvent{Key: o.key, RunID: o.runID, Progress: &copyEv}:
	case <-o.ctx.Done():
	}
}

func (o schedulerObserver) Overwrite(ctx context.Context, path string) (bool, error) {
	if o.overwrite != nil {
		return o.overwrite(ctx, path)
	}
	reply := make(chan bool, 1)
	select {
	case o.out <- WorkerEvent{Key: o.key, RunID: o.runID, Path: path, Reply: reply}:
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

// Scheduler coordinates concurrent track downloads, per-host/per-source HTTP 429
// cooldowns, credential rejection gating, duplicate-task deduplication, speed
// sampling, and worker goroutine lifecycle.
//
// Scheduler is single-threaded and owned by its host event loop (Bubble Tea's
// Update loop in TUI, or RunBatch's select loop in CLI).
type Scheduler struct {
	Site          *site.Client
	StateDir      string
	Cfg           config.Config
	Covers        *CoverCache
	GrantRejected bool

	Jobs      []Job
	Runs      map[TrackKey]Run
	RunID     int
	NextJobID int
	WakeAt    time.Time
	Speed     SpeedMeter
}

func NewScheduler(siteClient *site.Client, stateDir string, cfg config.Config, covers *CoverCache) *Scheduler {
	if covers == nil {
		covers = NewCoverCache(0, 0)
	}
	return &Scheduler{
		Site:     siteClient,
		StateDir: stateDir,
		Cfg:      cfg,
		Covers:   covers,
	}
}

func (s *Scheduler) SetGrant(grant string) {
	s.Cfg.FDSP = grant
	s.GrantRejected = false
	if s.Site != nil {
		s.Site.SetGrant(grant)
	}
}

// RestoreJobs loads persisted jobs into Scheduler and normalizes historical
// StateNeedsGrant entries to StateFailed when current config already has a
// bypass server or unexpired fd_sp.
func (s *Scheduler) RestoreJobs(jobs []Job, maxID int, now time.Time) {
	expiry, _ := config.Expiry(s.Cfg.FDSP)
	normalizeGrant := strings.TrimSpace(s.Cfg.CFBypassForScrapingServer) != "" || expiry.After(now)
	for i := range jobs {
		if jobs[i].ResolvedOutput == "" && jobs[i].OutputDir != "" {
			jobs[i].ResolvedOutput = ResolveOutputDir(jobs[i].OutputDir)
		}
		if normalizeGrant {
			for j := range jobs[i].Tracks {
				if jobs[i].Tracks[j].State == StateNeedsGrant {
					jobs[i].Tracks[j].State = StateFailed
				}
			}
		}
	}
	s.Jobs = jobs
	s.NextJobID = maxID
}

// AddJob inserts a job into the scheduler (at index 0 when prepend is true,
// or appended at the end when false) and returns its assigned job ID.
func (s *Scheduler) AddJob(job Job, prepend bool) int {
	s.NextJobID++
	job.ID = s.NextJobID
	if job.ResolvedOutput == "" && job.OutputDir != "" {
		job.ResolvedOutput = ResolveOutputDir(job.OutputDir)
	}
	if prepend {
		s.Jobs = append([]Job{job}, s.Jobs...)
	} else {
		s.Jobs = append(s.Jobs, job)
	}
	return job.ID
}

func (s *Scheduler) FindJobIndex(keyJob int) int {
	if keyJob > 0 {
		for i := range s.Jobs {
			if s.Jobs[i].ID == keyJob {
				return i
			}
		}
	}
	if keyJob >= 0 && keyJob < len(s.Jobs) && s.Jobs[keyJob].ID == 0 {
		return keyJob
	}
	return -1
}

func (s *Scheduler) Track(key TrackKey) *TrackState {
	idx := s.FindJobIndex(key.Job)
	if idx < 0 || key.Track < 0 || key.Track >= len(s.Jobs[idx].Tracks) {
		return nil
	}
	return &s.Jobs[idx].Tracks[key.Track]
}

func (s *Scheduler) HasActiveRunsForJob(jobKey int) bool {
	for k := range s.Runs {
		if k.Job == jobKey {
			return true
		}
	}
	return false
}

func (s *Scheduler) outputKey(index int) string {
	job := &s.Jobs[index]
	if job.ResolvedOutput != "" {
		return job.ResolvedOutput
	}
	return ResolveOutputDir(job.OutputDir)
}

func (s *Scheduler) TaskRunning(key TrackKey) bool {
	jobIdx := s.FindJobIndex(key.Job)
	if jobIdx < 0 || key.Track < 0 || key.Track >= len(s.Jobs[jobIdx].Tracks) {
		return false
	}
	jobOut := s.outputKey(jobIdx)
	task := s.Jobs[jobIdx].Tracks[key.Track].Task
	for other := range s.Runs {
		otherIdx := s.FindJobIndex(other.Job)
		if otherIdx < 0 || other.Track < 0 || other.Track >= len(s.Jobs[otherIdx].Tracks) {
			continue
		}
		current := s.Jobs[otherIdx].Tracks[other.Track].Task
		if jobOut == s.outputKey(otherIdx) && task.Track.Source == current.Track.Source &&
			task.Track.ID == current.Track.ID && task.Format.ID == current.Format.ID &&
			(task.Album == nil && current.Album == nil ||
				task.Album != nil && current.Album != nil && task.Album.ID == current.Album.ID) {
			return true
		}
	}
	return false
}

// Dispatch starts queued tracks up to Cfg.DownloadConcurrency while respecting
// credential rejection gating, site vs. per-source HTTP 429 cooldowns, and
// active-task deduplication. It returns newly started runs, the earliest active
// cooldown wake time, and whether any track state changed.
func (s *Scheduler) Dispatch(ctx context.Context, opts DispatchOptions) ([]StartedRun, time.Time, bool) {
	if ctx.Err() != nil {
		return nil, time.Time{}, false
	}
	limit := max(1, s.Cfg.DownloadConcurrency)
	now := time.Now()
	var wakeAt time.Time
	wakeBy := func(at time.Time) {
		if wakeAt.IsZero() || at.Before(wakeAt) {
			wakeAt = at
		}
	}

	var siteCooling bool
	var cooledSources map[site.Source]bool
	changed := false
	for i := range s.Jobs {
		job := &s.Jobs[i]
		if job.Deleting {
			continue
		}
		for j := range job.Tracks {
			track := &job.Tracks[j]
			if track.State == StateRateLimited {
				if track.RetryAt.After(now) {
					wakeBy(track.RetryAt)
					if track.RetryHost == "" || site.IsSiteHost(track.RetryHost) {
						siteCooling = true
					} else {
						if cooledSources == nil {
							cooledSources = make(map[site.Source]bool)
						}
						cooledSources[track.Task.Track.Source] = true
					}
				} else {
					track.State, track.Issue, track.RetryHost, track.Err, track.RateLimitRetries = StateQueued, "", "", nil, 0
					changed = true
				}
			}
		}
	}

	s.reconcileGrantRejected()
	var started []StartedRun
	if !s.GrantRejected && !siteCooling {
	jobs:
		for i := range s.Jobs {
			job := &s.Jobs[i]
			if job.Deleting {
				continue
			}
			jk := job.JobKey(i)
			for j := range job.Tracks {
				if len(s.Runs) >= limit {
					break jobs
				}
				track := &job.Tracks[j]
				key := TrackKey{Job: jk, Track: j}
				if track.State != StateQueued || cooledSources[track.Task.Track.Source] || s.TaskRunning(key) {
					continue
				}
				run := s.startTrack(ctx, i, key, opts)
				started = append(started, StartedRun{Key: key, Run: run})
				changed = true
			}
		}
	}
	return started, wakeAt, changed
}

func (s *Scheduler) startTrack(parent context.Context, jobIndex int, key TrackKey, opts DispatchOptions) Run {
	job := &s.Jobs[jobIndex]
	track := &job.Tracks[key.Track]
	task := track.Task
	track.State, track.Issue, track.Err = StateDownloading, "", nil
	track.Progress = Event{Phase: i18n.T("Preparing download", "准备下载")}
	ctx, cancel := context.WithCancel(parent)
	var ownEvents chan WorkerEvent
	outCh := opts.Sink
	if outCh == nil {
		ownEvents = make(chan WorkerEvent, 8)
		outCh = ownEvents
	}
	s.RunID++
	id := s.RunID
	if s.Runs == nil {
		s.Runs = make(map[TrackKey]Run)
	}
	run := Run{ID: id, Cancel: cancel, Events: ownEvents, Grant: s.Cfg.FDSP}
	s.Runs[key] = run
	s.Speed.Start(time.Now())

	manager := Manager{
		Site:      s.Site,
		StateDir:  s.StateDir,
		OutputDir: job.OutputDir,
		Cfg:       s.Cfg,
		Covers:    s.Covers,
	}
	obs := schedulerObserver{
		ctx:       ctx,
		key:       key,
		runID:     id,
		out:       outCh,
		overwrite: opts.Overwrite,
	}
	go func() {
		defer cancel()
		if ownEvents != nil {
			defer close(ownEvents)
		}
		result, err := manager.Download(ctx, task, obs)
		ev := WorkerEvent{Key: key, RunID: id, Result: result, Err: err}
		if opts.Sink != nil {
			outCh <- ev
			return
		}
		select {
		case outCh <- ev:
		case <-parent.Done():
		}
	}()
	return run
}

// HandleEvent processes a single WorkerEvent and returns the resulting transition
// summary so the host can persist config/state, re-dispatch, or render updates.
func (s *Scheduler) HandleEvent(ev WorkerEvent, now time.Time) EventOutcome {
	run, ok := s.Runs[ev.Key]
	if !ok || ev.RunID != run.ID {
		return EventOutcome{Kind: EventIgnored, Key: ev.Key, JobIndex: -1}
	}
	jobIdx := s.FindJobIndex(ev.Key.Job)
	if jobIdx < 0 || ev.Key.Track < 0 || ev.Key.Track >= len(s.Jobs[jobIdx].Tracks) {
		if ev.Reply != nil {
			ev.Reply <- false
		}
		if run.Cancel != nil {
			run.Cancel()
		}
		delete(s.Runs, ev.Key)
		return EventOutcome{Kind: EventIgnored, Key: ev.Key, JobIndex: -1}
	}

	job := &s.Jobs[jobIdx]
	track := &job.Tracks[ev.Key.Track]
	switch {
	case ev.Progress != nil:
		out := EventOutcome{Kind: EventProgress, Key: ev.Key, JobIndex: jobIdx}
		if track.State != StateCanceling && !job.Deleting {
			progress := *ev.Progress
			if expiry, accepted := TryRefreshGrant(run.Grant, s.Cfg.FDSP, progress.Grant, now); accepted {
				out.GrantRefreshed = true
				out.NewGrant = progress.Grant
				out.GrantExpiry = expiry
				s.SetGrant(progress.Grant)
				s.ResumeWithGrant()
				out.StateChanged = true
			}
			progress.Grant = ""
			if track.Progress.Phase != progress.Phase {
				out.PhaseChanged = true
			}
			track.Progress = progress
			s.Speed.Add(progress.Received)
			if progress.Remaining != nil && (out.GrantRefreshed || run.Grant == s.Cfg.FDSP) {
				out.Remaining = progress.Remaining
			}
		}
		return out

	case ev.Reply != nil:
		out := EventOutcome{Kind: EventConflict, Key: ev.Key, JobIndex: jobIdx, StateChanged: true}
		if track.State != StateCanceling && !job.Deleting {
			switch job.ConflictPolicy {
			case ConflictSkipAll:
				ev.Reply <- false
			case ConflictOverwriteAll:
				ev.Reply <- true
			default:
				track.Reply = ev.Reply
				track.ConflictPath = job.DisplayPath(ev.Path)
			}
		} else {
			ev.Reply <- false
		}
		return out
	}

	delete(s.Runs, ev.Key)
	track.Reply, track.ConflictPath = nil, ""
	out := EventOutcome{
		Kind:         EventDone,
		Key:          ev.Key,
		JobIndex:     jobIdx,
		StateChanged: true,
		Result:       ev.Result,
		Err:          ev.Err,
	}
	if ev.Err == nil {
		track.State = StateCompleted
		track.Skipped = ev.Result.Skipped
		track.Result = ev.Result
		track.Err = nil
		track.RateLimitRetries = 0
		job.Last = ev.Result
		if ev.Result.Path != "" {
			job.Last.Path = NormalizeSavedPath(ev.Result.Path, track.Task.Album != nil)
		}
	} else {
		classified := ClassifyError(ev.Err, run.Grant, s.Cfg.FDSP, track.State == StateCanceling || job.Deleting, now)
		var rateResp *site.HTTPError
		is429 := errors.As(ev.Err, &rateResp) && rateResp.Status == http.StatusTooManyRequests && !rateResp.RetryAt.IsZero()
		if is429 && (classified.State == StateRateLimited || classified.State == StateQueued) {
			track.RateLimitRetries++
			if track.RateLimitRetries > MaxRateLimitRetries {
				limitErr := i18n.Error("rate limited too many times; retry later", "触发限流次数过多，请稍后重试")
				classified = ErrorOutcome{State: StateFailed, Issue: limitErr.Error()}
				out.Err = limitErr
				ev.Err = limitErr
			} else if classified.State == StateQueued && track.RateLimitRetries >= 2 {
				backoff := min(time.Duration(1<<(track.RateLimitRetries-2))*time.Second, 30*time.Second)
				retryAt := now.Add(backoff)
				classified = ErrorOutcome{
					State:     StateRateLimited,
					Issue:     i18n.Tf("site rate limited; retry after %s", "站点限流，可在 %s 后重试", retryAt.Local().Format("15:04:05")),
					RetryAt:   retryAt,
					RetryHost: rateResp.Host,
				}
			}
		} else if classified.State != StateRateLimited {
			track.RateLimitRetries = 0
		}
		track.State = classified.State
		track.Issue = classified.Issue
		track.RetryAt = classified.RetryAt
		track.RetryHost = classified.RetryHost
		track.Err = ev.Err
		if classified.GrantRejected {
			s.GrantRejected = true
			out.GrantRejected = true
		}
	}
	if job.Deleting && !s.HasActiveRunsForJob(ev.Key.Job) {
		out.DeletingJobFinished = true
	}
	if len(s.Runs) == 0 {
		s.Speed.Reset()
	}
	return out
}

func (s *Scheduler) Wake(at time.Time) bool {
	if !at.Equal(s.WakeAt) {
		return false
	}
	s.WakeAt = time.Time{}
	return true
}

func (s *Scheduler) ResumeWithGrant() {
	s.GrantRejected = false
	for i := range s.Jobs {
		if s.Jobs[i].Deleting {
			continue
		}
		for j := range s.Jobs[i].Tracks {
			track := &s.Jobs[i].Tracks[j]
			if track.State == StateNeedsGrant {
				track.State, track.Issue, track.Err, track.RateLimitRetries = StateQueued, "", nil, 0
			}
		}
	}
}

func (s *Scheduler) CancelRun(key TrackKey) {
	run := s.Runs[key]
	if track := s.Track(key); track != nil {
		track.State = StateCanceling
		if track.Reply != nil {
			track.Reply <- false
			track.Reply, track.ConflictPath = nil, ""
		}
	}
	if run.Cancel != nil {
		run.Cancel()
	}
}

func (s *Scheduler) reconcileGrantRejected() {
	if !s.GrantRejected {
		return
	}
	for i := range s.Jobs {
		if s.Jobs[i].Deleting {
			continue
		}
		for j := range s.Jobs[i].Tracks {
			if s.Jobs[i].Tracks[j].State == StateNeedsGrant {
				return
			}
		}
	}
	s.GrantRejected = false
}

func (s *Scheduler) CancelJob(index int) {
	if index < 0 || index >= len(s.Jobs) {
		return
	}
	job := &s.Jobs[index]
	jk := job.JobKey(index)
	for i := range job.Tracks {
		track := &job.Tracks[i]
		switch track.State {
		case StateDownloading:
			s.CancelRun(TrackKey{Job: jk, Track: i})
		case StateQueued, StateNeedsGrant, StateRateLimited:
			track.State, track.RetryHost, track.RateLimitRetries = StateCanceled, "", 0
		}
	}
	s.reconcileGrantRejected()
}

func (s *Scheduler) CancelAll() {
	for key := range s.Runs {
		s.CancelRun(key)
	}
}

func (s *Scheduler) RetryJob(index int) bool {
	if index < 0 || index >= len(s.Jobs) {
		return false
	}
	job := &s.Jobs[index]
	if job.Deleting {
		return false
	}
	if st := job.State(); st != StateCanceled && st != StateFailed && st != StateNeedsGrant {
		return false
	}
	for i := range job.Tracks {
		track := &job.Tracks[i]
		if track.State == StateCanceled || track.State == StateFailed || track.State == StateNeedsGrant {
			if track.State == StateNeedsGrant {
				s.GrantRejected = false
			}
			track.State, track.Issue, track.RetryHost, track.Err, track.RateLimitRetries = StateQueued, "", "", nil, 0
		}
	}
	job.ConflictPolicy = ConflictAsk
	return true
}

func (s *Scheduler) RetryAll() int {
	retried := 0
	for idx := range s.Jobs {
		if s.RetryJob(idx) {
			retried++
		}
	}
	return retried
}

// RetryNeedsGrant re-queues tracks paused on StateNeedsGrant and clears GrantRejected.
func (s *Scheduler) RetryNeedsGrant() int {
	resumed := 0
	for i := range s.Jobs {
		job := &s.Jobs[i]
		if job.Deleting {
			continue
		}
		jobResumed := false
		for j := range job.Tracks {
			track := &job.Tracks[j]
			if track.State == StateNeedsGrant {
				track.State, track.Issue, track.RetryHost, track.Err, track.RateLimitRetries = StateQueued, "", "", nil, 0
				jobResumed = true
			}
		}
		if jobResumed {
			resumed++
		}
	}
	if resumed > 0 || s.GrantRejected {
		s.GrantRejected = false
	}
	return resumed
}

func (s *Scheduler) ClearCompleted() int {
	kept := make([]Job, 0, len(s.Jobs))
	removed := 0
	for _, job := range s.Jobs {
		if !job.Deleting && job.State() == StateCompleted {
			removed++
			continue
		}
		kept = append(kept, job)
	}
	if removed > 0 {
		s.Jobs = kept
	}
	return removed
}

func (s *Scheduler) DeleteJob(jobKey int) (removed bool, unfinished []Task, outputDir string) {
	idx := s.FindJobIndex(jobKey)
	if idx < 0 {
		return false, nil, ""
	}
	job := &s.Jobs[idx]
	jk := job.JobKey(idx)
	if s.HasActiveRunsForJob(jk) {
		job.Deleting = true
		for i := range job.Tracks {
			track := &job.Tracks[i]
			switch track.State {
			case StateDownloading:
				s.CancelRun(TrackKey{Job: jk, Track: i})
			case StateQueued, StateNeedsGrant, StateRateLimited:
				track.State, track.RetryHost = StateCanceled, ""
			}
		}
		s.reconcileGrantRejected()
		return false, nil, ""
	}
	unfinished, outputDir = s.RemoveJob(idx)
	return true, unfinished, outputDir
}

func (s *Scheduler) RemoveJob(idx int) (unfinished []Task, outputDir string) {
	if idx < 0 || idx >= len(s.Jobs) {
		return nil, ""
	}
	job := s.Jobs[idx]
	outputDir = job.OutputDir
	for _, t := range job.Tracks {
		if t.State != StateCompleted {
			unfinished = append(unfinished, t.Task)
		}
	}
	s.Jobs = append(s.Jobs[:idx], s.Jobs[idx+1:]...)
	s.reconcileGrantRejected()
	return unfinished, outputDir
}

func (s *Scheduler) CompletedCount() int {
	n := 0
	for _, job := range s.Jobs {
		if !job.Deleting && job.State() == StateCompleted {
			n++
		}
	}
	return n
}

func (s *Scheduler) HasRetryable() bool {
	for _, job := range s.Jobs {
		if job.Deleting {
			continue
		}
		if st := job.State(); st == StateCanceled || st == StateFailed || st == StateNeedsGrant {
			return true
		}
	}
	return false
}

func (s *Scheduler) UnfinishedCounts() (active, waiting int) {
	for _, job := range s.Jobs {
		for _, track := range job.Tracks {
			switch track.State {
			case StateDownloading, StateCanceling:
				active++
			case StateQueued, StateRateLimited, StateNeedsGrant:
				waiting++
			}
		}
	}
	if active == 0 && len(s.Runs) > 0 {
		active = len(s.Runs)
	}
	return active, waiting
}

func (s *Scheduler) EarliestCooldown() time.Time {
	var earliest time.Time
	for _, job := range s.Jobs {
		for _, track := range job.Tracks {
			if track.State == StateRateLimited && (earliest.IsZero() || track.RetryAt.Before(earliest)) {
				earliest = track.RetryAt
			}
		}
	}
	return earliest
}

// AllSettled reports whether no runs are active and no tracks remain queued or rate-limited.
func (s *Scheduler) AllSettled() bool {
	if len(s.Runs) > 0 {
		return false
	}
	for _, job := range s.Jobs {
		for _, track := range job.Tracks {
			switch track.State {
			case StateQueued, StateDownloading, StateCanceling, StateRateLimited:
				return false
			}
		}
	}
	return true
}
