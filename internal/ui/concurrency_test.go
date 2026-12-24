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
				StatusCode: 200, ContentLength: 64, Body: pendingAudio{req.Context()},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected request to %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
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
	if len(m.queue.items) != 1 || len(m.queue.runs) != 2 {
		t.Fatalf("expected 1 album job with 2 active tracks, got items=%d runs=%d", len(m.queue.items), len(m.queue.runs))
	}
	qobuzID := m.queue.items[0].id
	if m.queue.track(trackKey{job: qobuzID, track: 2}).state != queued {
		t.Fatal("third track should be awaiting a concurrency slot")
	}
	assertCounts("并发 2/2")

	drain := func(key trackKey) {
		t.Helper()
		events := m.queue.runs[key].events
		for {
			select {
			case event, ok := <-events:
				if !ok {
					t.Fatal("worker closed without reporting cancellation")
				}
				m.Update(event)
				if _, active := m.queue.runs[key]; !active {
					return
				}
			case <-ctx.Done():
				t.Fatal("worker did not stop")
			}
		}
	}
	// Releasing one slot lets the third track start while the second is still streaming.
	first := trackKey{job: qobuzID, track: 0}
	m.queue.runs[first].cancel()
	drain(first)
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatal("the next track did not use the freed download slot")
	}
	assertCounts("并发 2/2")

	m.cancelJob(0)
	for _, key := range []trackKey{{job: qobuzID, track: 1}, {job: qobuzID, track: 2}} {
		drain(key)
	}
	if m.queue.items[0].state() != canceled {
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
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"token":"cf","user_agent":"ua"}`))}, nil
		case "https://flacdownloader.com/prepare":
			defer func() { _ = req.Body.Close() }()
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				return nil, err
			}
			if payload["renovar"] == true {
				renews.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sp":%q}`, fresh)))}, nil
			}
			if payload["sp"] != fresh {
				return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_sp"}`))}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"t":"permit","quedan":7}`))}, nil
		case "https://flacdownloader.com/qobuz-asset", "https://flacdownloader.com/tidal-asset":
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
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

	for len(m.queue.runs) > 0 {
		for _, run := range m.queue.runs {
			if msg := nextEvent(run.events)(); msg != nil {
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
		items: []queueItem{
			{tracks: []queueTrack{{state: downloading, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "1"}}}}},
			{tracks: []queueTrack{{state: queued, task: download.Task{Track: site.Track{Source: site.Tidal, ID: "2"}}}}},
			{tracks: []queueTrack{{state: queued, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "3"}}}}},
		},
		runs:  map[trackKey]downloadRun{{job: 0}: {id: 1}},
		runID: 1,
	}
	retry := time.Now().Add(time.Minute)
	m.handleWorker(workerEvent{
		key: trackKey{job: 0},
		id:  1,
		err: &site.HTTPError{Status: http.StatusTooManyRequests, Endpoint: "/prepare", Host: "flacdownloader.com", RetryAt: retry},
	})
	if m.queue.items[0].tracks[0].state != rateLimited {
		t.Fatalf("state = %v, want rateLimited", m.queue.items[0].tracks[0].state)
	}
	if len(m.queue.runs) != 0 || m.queue.wakeAt.IsZero() {
		t.Fatalf("queued jobs should stay cooled with wake timer scheduled, runs=%d wakeAt=%v", len(m.queue.runs), m.queue.wakeAt)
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
		items: []queueItem{
			{output: "./downloads", resolvedOutput: resolveOutputDir("./downloads"), tracks: []queueTrack{{task: task, state: downloading}}},
			{output: absOut, resolvedOutput: resolveOutputDir(absOut), tracks: []queueTrack{{task: task, state: queued}}},
		},
		runs:  map[trackKey]downloadRun{{job: 0}: {id: 1}},
		runID: 1,
	}
	if !m.queue.taskRunning(trackKey{job: 1}) {
		t.Fatal("equivalent output paths were not deduplicated by taskRunning")
	}
}

func TestRateLimitCoolingIsolatesNonSiteHostsBySource(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 2
	m := testModel(t, cfg)
	m.queue = downloadQueue{
		items: []queueItem{
			{id: 1, tracks: []queueTrack{{state: downloading, task: download.Task{Track: site.Track{Source: site.Tidal, ID: "t1"}}}}},
			{id: 2, tracks: []queueTrack{{state: queued, task: download.Task{Track: site.Track{Source: site.Tidal, ID: "t2"}}}}},
			{id: 3, tracks: []queueTrack{{state: queued, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "q1"}}}}},
		},
		runs:  map[trackKey]downloadRun{{job: 1}: {id: 1}},
		runID: 1,
	}
	retry := time.Now().Add(time.Minute)
	m.handleWorker(workerEvent{
		key: trackKey{job: 1},
		id:  1,
		err: &site.HTTPError{Status: http.StatusTooManyRequests, Endpoint: "media", Host: "api.tidal.com", RetryAt: retry},
	})
	if m.queue.items[0].tracks[0].state != rateLimited {
		t.Fatalf("tidal track 1 state = %v, want rateLimited", m.queue.items[0].tracks[0].state)
	}
	if m.queue.items[1].tracks[0].state != queued {
		t.Fatalf("tidal track 2 should stay cooled, got state=%v", m.queue.items[1].tracks[0].state)
	}
	if m.queue.items[2].tracks[0].state != downloading {
		t.Fatalf("healthy qobuz track should start immediately despite tidal host cooldown, got state=%v", m.queue.items[2].tracks[0].state)
	}
	if m.queue.wakeAt.IsZero() {
		t.Fatal("expected wake timer scheduled for cooled tidal track")
	}
	for _, run := range m.queue.runs {
		if run.cancel != nil {
			run.cancel()
		}
		if run.events != nil {
			for range run.events {
			}
		}
	}
}

func TestRestoredNeedsGrantDoesNotDeadlockNewDownloads(t *testing.T) {
	stopRuns := func(m *Model) {
		for _, run := range m.queue.runs {
			if run.cancel != nil {
				run.cancel()
			}
			if run.events != nil {
				for range run.events {
				}
			}
		}
	}
	saveNeedsGrantState := func(t *testing.T, statePath string) {
		t.Helper()
		raw := encodeQueueState([]queueItem{
			{
				id:     1,
				title:  "Old Track",
				output: t.TempDir(),
				tracks: []queueTrack{{
					task:  download.Task{Track: site.Track{Source: site.Qobuz, ID: "old1", Title: "Old Track"}, Format: site.Format{ID: "6", Label: "FLAC"}},
					state: needsGrant,
					issue: "expired",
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
		if len(m.queue.items) != 1 || m.queue.items[0].tracks[0].state != downloadFailed {
			t.Fatalf("restored needs_grant with bypass should normalize to downloadFailed, got %+v", m.queue.items)
		}

		m.enqueue([]download.Task{{
			Track:  site.Track{Source: site.Qobuz, ID: "new1", Title: "New Track"},
			Format: site.Format{ID: "6", Label: "FLAC"},
		}}, "New Track")
		if m.queue.items[0].tracks[0].state != downloading {
			t.Fatalf("new track should start immediately, got state=%v", m.queue.items[0].tracks[0].state)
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
		if len(m.queue.items) != 1 || m.queue.items[0].tracks[0].state != needsGrant {
			t.Fatalf("restored needs_grant without valid grant should remain needsGrant, got %+v", m.queue.items)
		}
		if m.grantRejected {
			t.Fatal("fresh session should start with grantRejected=false")
		}

		m.enqueue([]download.Task{{
			Track:  site.Track{Source: site.Qobuz, ID: "new2", Title: "New Track 2"},
			Format: site.Format{ID: "6", Label: "FLAC"},
		}}, "New Track 2")
		if m.queue.items[0].tracks[0].state != downloading {
			t.Fatalf("new track should not be silently deadlocked by historical needs_grant, got state=%v", m.queue.items[0].tracks[0].state)
		}
		stopRuns(m)
	})

	t.Run("same-session rejection still pauses queued siblings until explicit retry", func(t *testing.T) {
		cfg := config.Defaults()
		cfg.DownloadConcurrency = 2
		m := testModel(t, cfg)
		m.queue = downloadQueue{
			items: []queueItem{
				{id: 1, tracks: []queueTrack{
					{state: downloading, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "1"}}},
					{state: queued, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "2"}}},
				}},
			},
			runs:  map[trackKey]downloadRun{{job: 1, track: 0}: {id: 1, grant: cfg.FDSP}},
			runID: 1,
		}
		m.handleWorker(workerEvent{
			key: trackKey{job: 1, track: 0},
			id:  1,
			err: &site.HTTPError{Status: http.StatusForbidden, Code: "invalid_token", Endpoint: "/prepare"},
		})
		if !m.grantRejected || m.queue.items[0].tracks[1].state != queued || len(m.queue.runs) != 0 {
			t.Fatalf("same-session credential rejection should pause siblings: rejected=%v sibling=%v runs=%d",
				m.grantRejected, m.queue.items[0].tracks[1].state, len(m.queue.runs))
		}
		m.retryJob(0)
		if m.grantRejected || len(m.queue.runs) == 0 {
			t.Fatalf("explicit retryJob should clear grantRejected and restart: rejected=%v runs=%d", m.grantRejected, len(m.queue.runs))
		}
		stopRuns(m)
	})
}
