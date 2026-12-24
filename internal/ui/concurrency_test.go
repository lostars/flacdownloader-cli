package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/site"
)

type audioTestTransport func(*http.Request) (*http.Response, error)

func (f audioTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type pendingAudio struct{ context.Context }

func (b pendingAudio) Read([]byte) (int, error) {
	<-b.Done()
	return 0, b.Err()
}

func (pendingAudio) Close() error { return nil }

func TestQueueShowsDefaultLimitAndLiveParallelConnections(t *testing.T) {
	cfg := config.Defaults()
	cfg.FDSP = grant(time.Now().Add(time.Minute))
	m := testModel(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m.ctx = ctx
	reached := make(chan string, 4)
	transport := audioTestTransport(func(req *http.Request) (*http.Response, error) {
		var result string
		switch {
		case req.URL.Path == "/prepare":
			result = `{"t":"concurrency-test"}`
		case req.URL.Path == "/qobuz-asset" || req.URL.Path == "/tidal-asset":
			defer func() { _ = req.Body.Close() }()
			var params struct{ URL string }
			if err := json.NewDecoder(req.Body).Decode(&params); err != nil {
				return nil, err
			}
			id := strings.TrimPrefix(params.URL, "https://catalog.example/track/")
			result = fmt.Sprintf(`{"u":"https://cdn.example/audio/%s","n":"%s.flac","s":64}`, id, id)
		case strings.HasPrefix(req.URL.Path, "/audio/") || req.URL.Path == "/cdn":
			reached <- req.URL.Hostname()
			return &http.Response{
				StatusCode: http.StatusOK, ContentLength: 64, Body: pendingAudio{req.Context()},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected request to %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(result))}, nil
	})
	m.client = site.New(&http.Client{Transport: transport}, 0)
	m.Update(key(tea.KeyTab))
	assertCounts := func(want string) {
		t.Helper()
		if content := ansi.Strip(m.View().Content); !strings.Contains(content, want) {
			t.Fatalf("queue did not show %q:\n%s", want, content)
		}
	}
	assertCounts("并发 0/2")

	album := site.Album{ID: "qobuz", Title: "Qobuz"}
	var tasks []download.Task
	for i := range 3 {
		id := fmt.Sprintf("qobuz-%d", i+1)
		tasks = append(tasks, download.Task{
			Track:  site.Track{ID: site.ID(id), Source: site.Qobuz, URL: "https://catalog.example/track/" + id},
			Format: site.Format{ID: "6", Label: "FLAC"},
			Album:  &album,
		})
	}
	m.enqueue(tasks, album.Title)
	for range 2 {
		select {
		case <-reached:
		case <-ctx.Done():
			t.Fatal("parallel audio requests timed out")
		}
	}
	if len(m.queue.sched.Jobs) != 1 || len(m.queue.sched.Runs) != 2 {
		t.Fatalf("expected 1 album job with 2 active tracks, got items=%d runs=%d", len(m.queue.sched.Jobs), len(m.queue.sched.Runs))
	}
	qobuzID := m.queue.sched.Jobs[0].ID
	if m.queue.track(trackKey{Job: qobuzID, Track: 2}).State != queued {
		t.Fatal("third track should be awaiting a concurrency slot")
	}
	assertCounts("并发 2/2")

	drain := func(key trackKey) {
		t.Helper()
		events := m.queue.sched.Runs[key].Events
		for {
			select {
			case event, ok := <-events:
				if !ok {
					t.Fatal("worker closed without reporting cancellation")
				}
				m.Update(event)
				if _, active := m.queue.sched.Runs[key]; !active {
					return
				}
			case <-ctx.Done():
				t.Fatal("worker did not stop")
			}
		}
	}
	// Releasing one slot lets the third track start while the second is still streaming.
	first := trackKey{Job: qobuzID, Track: 0}
	m.queue.sched.Runs[first].Cancel()
	drain(first)
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("the next track did not use the freed download slot")
	}
	assertCounts("并发 2/2")

	m.cancelJob(0)
	for _, key := range []trackKey{{Job: qobuzID, Track: 1}, {Job: qobuzID, Track: 2}} {
		drain(key)
	}
	if m.queue.sched.Jobs[0].State() != canceled {
		t.Fatal("canceling the album left tracks in the queue")
	}
	assertCounts("并发 0/2")
}

func TestParallelWorkersShareRefreshedGrantWithoutCfgRace(t *testing.T) {
	cfg := config.Defaults()
	cfg.FDSP = grant(time.Now().Add(-time.Minute))
	cfg.CFBypassForScrapingServer = "https://bypass.example"
	cfg.CFBypassForScrapingServerToken = "tok"
	m := testModel(t, cfg)
	if err := config.Save(m.paths.Config, m.cfg); err != nil {
		t.Fatal(err)
	}
	fresh := grant(time.Now().Add(time.Hour))
	var turnstiles, renews atomic.Int32
	m.client = site.New(&http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://bypass.example/turnstile":
			turnstiles.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":"cf","user_agent":"ua"}`))}, nil
		case "https://flacdownloader.com/prepare":
			defer func() { _ = req.Body.Close() }()
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				return nil, err
			}
			if payload["renovar"] == true {
				renews.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sp":%q}`, fresh)))}, nil
			}
			if payload["sp"] != fresh {
				return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_sp"}`))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"permit","quedan":7}`))}, nil
		case "https://flacdownloader.com/qobuz-asset", "https://flacdownloader.com/tidal-asset":
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})}, 0)

	m.enqueue([]download.Task{
		{Track: site.Track{ID: "1", Source: site.Qobuz}, Format: site.Format{ID: "6", Label: "FLAC"}},
		{Track: site.Track{ID: "2", Source: site.Tidal}, Format: site.Format{ID: "6", Label: "FLAC"}},
	}, "concurrent")

	// Exercise UI updates on the foreground while workers concurrently refresh fd_sp.
	m.Update(key(tea.KeyTab))
	_ = m.View()
	m.Update(key(tea.KeyTab))

	m.statusPending = true // prevent 1s statusTick sleeps while manually stepping tea.Cmds
	var runCmd func(tea.Cmd)
	runCmd = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, sub := range msg {
				runCmd(sub)
			}
		case configSaved, workerEvent:
			_, next := m.Update(msg)
			runCmd(next)
		}
	}

	for len(m.queue.sched.Runs) > 0 {
		for _, run := range m.queue.sched.Runs {
			if msg := nextEvent(run.Events)(); msg != nil {
				_, cmd := m.Update(msg)
				runCmd(cmd)
			}
		}
	}
	if turnstiles.Load() != 1 || renews.Load() != 1 {
		t.Fatalf("bypass refresh was not serialized: turnstiles=%d renews=%d", turnstiles.Load(), renews.Load())
	}
	if m.cfg.FDSP != fresh {
		t.Fatalf("model grant = %q, want %q", m.cfg.FDSP, fresh)
	}
	saved, err := config.Load(m.paths.Config)
	if err != nil || saved.FDSP != fresh {
		t.Fatalf("saved grant = %q, err = %v", saved.FDSP, err)
	}
}

func TestRateLimitCoolingPausesQueuedDownloads(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 2
	m := testModel(t, cfg)
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Jobs: []queueItem{
				{Tracks: []queueTrack{{State: downloading, Task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "1"}}}}},
				{Tracks: []queueTrack{{State: queued, Task: download.Task{Track: site.Track{Source: site.Tidal, ID: "2"}}}}},
				{Tracks: []queueTrack{{State: queued, Task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "3"}}}}},
			},
			Runs:  map[trackKey]downloadRun{{Job: 0}: {ID: 1}},
			RunID: 1,
		},
	}
	retry := time.Now().Add(time.Minute)
	m.handleWorker(workerEvent{
		Key:   trackKey{Job: 0},
		RunID: 1,
		Err:   &site.HTTPError{Status: http.StatusTooManyRequests, Endpoint: "/prepare", Host: "flacdownloader.com", RetryAt: retry},
	})
	if m.queue.sched.Jobs[0].Tracks[0].State != rateLimited {
		t.Fatalf("state = %v, want rateLimited", m.queue.sched.Jobs[0].Tracks[0].State)
	}
	if len(m.queue.sched.Runs) != 0 || m.queue.sched.WakeAt.IsZero() {
		t.Fatalf("queued jobs should stay cooled with wake timer scheduled, runs=%d wakeAt=%v", len(m.queue.sched.Runs), m.queue.sched.WakeAt)
	}
}

func TestTaskRunningNormalizesEquivalentOutputPaths(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	m := testModel(t, config.Defaults())
	absOut, err := filepath.Abs("./downloads")
	if err != nil {
		t.Fatal(err)
	}
	task := download.Task{Track: site.Track{Source: site.Qobuz, ID: "dup"}, Format: site.Format{ID: "6", Label: "FLAC"}}
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Jobs: []queueItem{
				{OutputDir: "./downloads", ResolvedOutput: download.ResolveOutputDir("./downloads"), Tracks: []queueTrack{{Task: task, State: downloading}}},
				{OutputDir: absOut, ResolvedOutput: download.ResolveOutputDir(absOut), Tracks: []queueTrack{{Task: task, State: queued}}},
			},
			Runs:  map[trackKey]downloadRun{{Job: 0}: {ID: 1}},
			RunID: 1,
		},
	}
	if !m.queue.taskRunning(trackKey{Job: 1}) {
		t.Fatal("equivalent output paths were not deduplicated by taskRunning")
	}
}

func TestRateLimitCoolingIsolatesNonSiteHostsBySource(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 2
	m := testModel(t, cfg)
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Jobs: []queueItem{
				{ID: 1, Tracks: []queueTrack{{State: downloading, Task: download.Task{Track: site.Track{Source: site.Tidal, ID: "t1"}}}}},
				{ID: 2, Tracks: []queueTrack{{State: queued, Task: download.Task{Track: site.Track{Source: site.Tidal, ID: "t2"}}}}},
				{ID: 3, Tracks: []queueTrack{{State: queued, Task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "q1"}}}}},
			},
			Runs:  map[trackKey]downloadRun{{Job: 1}: {ID: 1}},
			RunID: 1,
		},
	}
	retry := time.Now().Add(time.Minute)
	m.handleWorker(workerEvent{
		Key:   trackKey{Job: 1},
		RunID: 1,
		Err:   &site.HTTPError{Status: http.StatusTooManyRequests, Endpoint: "media", Host: "api.tidal.com", RetryAt: retry},
	})
	if m.queue.sched.Jobs[0].Tracks[0].State != rateLimited {
		t.Fatalf("tidal track 1 state = %v, want rateLimited", m.queue.sched.Jobs[0].Tracks[0].State)
	}
	if m.queue.sched.Jobs[1].Tracks[0].State != queued {
		t.Fatalf("tidal track 2 should stay cooled, got state=%v", m.queue.sched.Jobs[1].Tracks[0].State)
	}
	if m.queue.sched.Jobs[2].Tracks[0].State != downloading {
		t.Fatalf("healthy qobuz track should start immediately despite tidal host cooldown, got state=%v", m.queue.sched.Jobs[2].Tracks[0].State)
	}
	if m.queue.sched.WakeAt.IsZero() {
		t.Fatal("expected wake timer scheduled for cooled tidal track")
	}
	for _, run := range m.queue.sched.Runs {
		if run.Cancel != nil {
			run.Cancel()
		}
		if run.Events != nil {
			for range run.Events {
			}
		}
	}
}

func TestRestoredNeedsGrantDoesNotDeadlockNewDownloads(t *testing.T) {
	stopRuns := func(m *Model) {
		for _, run := range m.queue.sched.Runs {
			if run.Cancel != nil {
				run.Cancel()
			}
			if run.Events != nil {
				for range run.Events {
				}
			}
		}
	}
	saveNeedsGrantState := func(t *testing.T, statePath string) {
		t.Helper()
		raw := encodeQueueState([]queueItem{
			{
				ID:        1,
				Title:     "Old Track",
				OutputDir: t.TempDir(),
				Tracks: []queueTrack{{
					Task:  download.Task{Track: site.Track{Source: site.Qobuz, ID: "old1", Title: "Old Track"}, Format: site.Format{ID: "6", Label: "FLAC"}},
					State: needsGrant,
					Issue: "expired",
				}},
			},
		})
		if err := config.SaveState(statePath, config.AppState{
			Version:   config.AppStateVersion,
			QueueJobs: raw,
		}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("updated config normalizes restored needs_grant and allows new downloads", func(t *testing.T) {
		root := t.TempDir()
		paths := config.Paths{
			Config: filepath.Join(root, "config.yaml"),
			State:  filepath.Join(root, "state"),
		}
		saveNeedsGrantState(t, paths.StateFile())

		cfg := config.Defaults()
		cfg.OutputDir = filepath.Join(root, "out")
		cfg.CFBypassForScrapingServer = "http://127.0.0.1:8080"
		client := site.New(&http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}, 0)
		m := New(t.Context(), client, cfg, paths)
		if len(m.queue.sched.Jobs) != 1 || m.queue.sched.Jobs[0].Tracks[0].State != downloadFailed {
			t.Fatalf("restored needs_grant with bypass should normalize to downloadFailed, got %+v", m.queue.sched.Jobs)
		}

		m.enqueue([]download.Task{{
			Track:  site.Track{Source: site.Qobuz, ID: "new1", Title: "New Track"},
			Format: site.Format{ID: "6", Label: "FLAC"},
		}}, "New Track")
		if m.queue.sched.Jobs[0].Tracks[0].State != downloading {
			t.Fatalf("new track should start immediately, got state=%v", m.queue.sched.Jobs[0].Tracks[0].State)
		}
		stopRuns(m)
	})

	t.Run("unchanged config keeps needs_grant visible without deadlocking new downloads", func(t *testing.T) {
		root := t.TempDir()
		paths := config.Paths{
			Config: filepath.Join(root, "config.yaml"),
			State:  filepath.Join(root, "state"),
		}
		saveNeedsGrantState(t, paths.StateFile())

		cfg := config.Defaults()
		cfg.OutputDir = filepath.Join(root, "out")
		client := site.New(&http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}, 0)
		m := New(t.Context(), client, cfg, paths)
		if len(m.queue.sched.Jobs) != 1 || m.queue.sched.Jobs[0].Tracks[0].State != needsGrant {
			t.Fatalf("restored needs_grant without valid grant should remain needsGrant, got %+v", m.queue.sched.Jobs)
		}
		if m.queue.sched.GrantRejected {
			t.Fatal("fresh session should start with grantRejected=false")
		}

		m.enqueue([]download.Task{{
			Track:  site.Track{Source: site.Qobuz, ID: "new2", Title: "New Track 2"},
			Format: site.Format{ID: "6", Label: "FLAC"},
		}}, "New Track 2")
		if m.queue.sched.Jobs[0].Tracks[0].State != downloading {
			t.Fatalf("new track should not be silently deadlocked by historical needs_grant, got state=%v", m.queue.sched.Jobs[0].Tracks[0].State)
		}
		stopRuns(m)
	})

	t.Run("same-session rejection still pauses queued siblings until explicit retry", func(t *testing.T) {
		cfg := config.Defaults()
		cfg.DownloadConcurrency = 2
		m := testModel(t, cfg)
		m.queue = downloadQueue{
			sched: download.Scheduler{
				Jobs: []queueItem{
					{ID: 1, Tracks: []queueTrack{
						{State: downloading, Task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "1"}}},
						{State: queued, Task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "2"}}},
					}},
				},
				Runs:  map[trackKey]downloadRun{{Job: 1, Track: 0}: {ID: 1, Grant: cfg.FDSP}},
				RunID: 1,
			},
		}
		m.handleWorker(workerEvent{
			Key:   trackKey{Job: 1, Track: 0},
			RunID: 1,
			Err:   &site.HTTPError{Status: http.StatusForbidden, Code: "invalid_token", Endpoint: "/prepare"},
		})
		if !m.queue.sched.GrantRejected || m.queue.sched.Jobs[0].Tracks[1].State != queued || len(m.queue.sched.Runs) != 0 {
			t.Fatalf("same-session credential rejection should pause siblings: rejected=%v sibling=%v runs=%d",
				m.queue.sched.GrantRejected, m.queue.sched.Jobs[0].Tracks[1].State, len(m.queue.sched.Runs))
		}
		m.retryJob(0)
		if m.queue.sched.GrantRejected || len(m.queue.sched.Runs) == 0 {
			t.Fatalf("explicit retryJob should clear grantRejected and restart: rejected=%v runs=%d", m.queue.sched.GrantRejected, len(m.queue.sched.Runs))
		}
		stopRuns(m)
	})
}
