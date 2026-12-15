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
	cfg.AlbumTrackIntervalMS = 0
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
	assertCounts("站点 0/2 · 源站 0/2")

	for _, source := range []site.Source{site.Qobuz, site.Tidal} {
		album := site.Album{ID: site.ID(source), Title: source.String()}
		var tasks []download.Task
		for i := range 3 {
			id := fmt.Sprintf("%s-%d", source, i+1)
			tasks = append(tasks, download.Task{
				Track:  site.Track{ID: site.ID(id), Source: source, URL: "https://catalog.example/track/" + id},
				Format: site.Format{ID: "6", Label: "FLAC"},
				Album:  &album,
			})
		}
		m.enqueue(tasks, album.Title)
	}
	requests := make(map[string]int)
	for range 4 {
		select {
		case host := <-reached:
			requests[host]++
		case <-ctx.Done():
			t.Fatalf("parallel audio requests timed out: %v", requests)
		}
	}
	if requests["cdn.example"] != 2 || requests["dl.flacdownloader.com"] != 2 {
		t.Fatalf("unexpected audio concurrency: %v", requests)
	}
	if len(m.queue.items) != 2 || len(m.queue.runs) != 4 {
		t.Fatal("each album should be one queue entry with two active tracks and one awaiting a slot")
	}
	qobuzIdx, deezerIdx := 1, 0
	qobuzID, deezerID := m.queue.items[qobuzIdx].id, m.queue.items[deezerIdx].id
	if m.queue.track(trackKey{job: qobuzID, track: 2}).state != queued ||
		m.queue.track(trackKey{job: deezerID, track: 2}).state != queued {
		t.Fatal("each album should be one queue entry with two active tracks and one awaiting a slot")
	}
	assertCounts("站点 2/2 · 源站 2/2")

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
	// Releasing one source slot lets the third track start while the second is still streaming.
	first := trackKey{job: qobuzID, track: 0}
	m.queue.runs[first].cancel()
	drain(first)
	select {
	case host := <-reached:
		if host != "cdn.example" {
			t.Fatalf("the wrong group advanced: %s", host)
		}
	case <-ctx.Done():
		t.Fatal("the next track did not use the freed download slot")
	}
	assertCounts("站点 2/2 · 源站 2/2")

	m.cancelJob(deezerIdx)
	drain(trackKey{job: deezerID, track: 0})
	drain(trackKey{job: deezerID, track: 1})
	if m.queue.items[deezerIdx].state() != canceled {
		t.Fatal("canceling the album left tracks in the queue")
	}
	assertCounts("站点 0/2 · 源站 2/2")

	m.cancelJob(qobuzIdx)
	for _, key := range []trackKey{{job: qobuzID, track: 1}, {job: qobuzID, track: 2}} {
		drain(key)
	}
	assertCounts("站点 0/2 · 源站 0/2")
}

func TestParallelWorkersShareRefreshedGrantWithoutCfgRace(t *testing.T) {
	cfg := config.Defaults()
	cfg.AlbumTrackIntervalMS = 0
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

func TestRateLimitCoolingUsesErrorHostGroup(t *testing.T) {
	cfg := config.Defaults()
	cfg.SiteDownloadConcurrency = 2
	cfg.SourceDownloadConcurrency = 2
	m := testModel(t, cfg)
	m.queue = downloadQueue{
		items: []queueItem{
			{tracks: []queueTrack{{state: downloading, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "1"}}}}},
			{tracks: []queueTrack{{state: queued, task: download.Task{Track: site.Track{Source: site.Tidal, ID: "2"}}}}},
			{tracks: []queueTrack{{state: queued, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "3"}}}}},
		},
		runs:  map[trackKey]downloadRun{{job: 0}: {id: 1, group: sourceGroup}},
		runID: 1,
	}
	retry := time.Now().Add(time.Minute)
	m.handleWorker(workerEvent{
		key: trackKey{job: 0},
		id:  1,
		err: &site.HTTPError{Status: http.StatusTooManyRequests, Endpoint: "/prepare", Host: "flacdownloader.com", RetryAt: retry},
	})
	if m.queue.items[0].tracks[0].retryGroup != siteGroup {
		t.Fatalf("retryGroup = %d, want siteGroup (%d)", m.queue.items[0].tracks[0].retryGroup, siteGroup)
	}
	if _, started := m.queue.runs[trackKey{job: 1}]; started {
		t.Fatal("site group job should stay cooled when flacdownloader.com returned 429")
	}
	if _, started := m.queue.runs[trackKey{job: 2}]; !started {
		t.Fatal("source group job should not be cooled by a site host 429")
	}
	if run, ok := m.queue.runs[trackKey{job: 2}]; ok {
		run.cancel()
		for range run.events {
		}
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
		runs:  map[trackKey]downloadRun{{job: 0}: {id: 1, group: sourceGroup}},
		runID: 1,
	}
	if !m.queue.taskRunning(trackKey{job: 1}) {
		t.Fatal("equivalent output paths were not deduplicated by taskRunning")
	}
}
