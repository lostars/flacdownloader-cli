package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/site"
)

func TestQueueGroupsAlbumAndCancelsWaitingAndActiveJobs(t *testing.T) {
	cfg := config.Defaults()
	cfg.SiteDownloadConcurrency = 1
	m := testModel(t, cfg)
	activeCanceled := false
	m.queue = downloadQueue{
		runs:      map[trackKey]downloadRun{{job: 1}: {id: 1, cancel: func() { activeCanceled = true }}},
		runID:     1,
		nextJobID: 1,
		items:     []queueItem{{id: 1, title: "单曲", tracks: []queueTrack{{state: downloading}}}},
	}
	m.page, m.cursor = albumTracks, 1
	m.album = site.Album{ID: "album", Title: "两首歌"}
	m.openFormatModal([]site.Track{{ID: "1"}, {ID: "2"}}, []site.Format{{ID: "6", Label: "FLAC CD"}}, true)
	m.Update(key(tea.KeyEnter))
	if m.displayPage() != albumTracks || m.formatOpen || m.cursor != 1 || len(m.queue.items) != 2 || len(m.queue.runs) != 1 {
		t.Fatal("adding an album changed the foreground or interrupted the active job")
	}
	// Newest enqueued album is prepended at index 0; existing active job moves to index 1.
	album := m.queue.items[0]
	if len(album.tracks) != 2 || album.tracks[0].task.Album.ID != "album" || album.tracks[1].task.Format.ID != "6" || album.state() != queued {
		t.Fatalf("album confirmation produced the wrong queue entry: %+v", album)
	}

	m.Update(key(tea.KeyTab))
	m.Update(key('x'))
	if m.queue.items[0].state() != canceled || len(m.queue.runs) != 1 || activeCanceled {
		t.Fatal("canceling a queued entry stopped another job")
	}
	m.Update(key(tea.KeyDown))
	m.Update(key('x'))
	if m.queue.items[1].state() != canceling || !activeCanceled || len(m.queue.runs) != 1 {
		t.Fatal("active job should remain occupied until cancellation finishes")
	}
	m.Update(key(tea.KeyTab))
	m.Update(workerEvent{key: trackKey{job: 1}, id: 1, err: context.Canceled})
	if m.displayPage() != albumTracks || m.queue.items[1].state() != canceled || len(m.queue.runs) != 0 {
		t.Fatal("canceling the active job changed the foreground")
	}
}

func TestQueueOverlayKeepsLoadingAndInputIndependent(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = query
	m.source = site.Qobuz
	m.Update(tea.PasteMsg{Content: "正在编辑的搜索词"})
	m.Update(key(tea.KeyTab))
	m.Update(tea.PasteMsg{Content: "忽略"})
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'r', Mod: tea.ModCtrl}))
	m.Update(key('u'))
	if m.displayPage() != queuePage {
		t.Fatal("queue overlay should ignore credential shortcuts")
	}
	m.Update(key(tea.KeyTab))
	if m.displayPage() != query || string(m.input.value) != "正在编辑的搜索词" {
		t.Fatal("opening the queue lost the search input")
	}

	cmd := m.load(func(context.Context) loaded {
		return loaded{dest: tracks, tracks: []site.Track{{ID: "1", Title: "背景返回"}}}
	})
	m.Update(key(tea.KeyTab))
	m.Update(cmd())
	if m.displayPage() != queuePage || m.page != tracks {
		t.Fatal("catalog response was discarded while the queue was open")
	}
	m.Update(key(tea.KeyTab))
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "背景返回") {
		t.Fatalf("catalog result was not restored: %s", got)
	}
}

func TestQueueStartsJobsInBothDownloadGroups(t *testing.T) {
	cfg := config.Defaults()
	cfg.SiteDownloadConcurrency = 2
	cfg.SourceDownloadConcurrency = 1
	m := testModel(t, cfg)
	sources := []site.Source{site.Tidal, site.Deezer, site.Tidal, site.Qobuz, site.Qobuz}
	for i, source := range sources {
		track := site.Track{Source: source, ID: site.ID(string(rune('a' + i)))}
		m.queue.items = append(m.queue.items, queueItem{tracks: []queueTrack{{task: download.Task{Track: track}}}})
	}
	if m.startQueued() == nil {
		t.Fatal("queue did not start")
	}
	for i, started := range []bool{true, true, false, true, false} {
		_, ok := m.queue.runs[trackKey{job: i}]
		if ok != started {
			t.Fatalf("job %d started = %v, want %v", i, ok, started)
		}
	}

	// These workers finish without a network request due to their empty formats.
	m.handleWorker(nextEvent(m.queue.runs[trackKey{job: 0}].events)().(workerEvent))
	if _, ok := m.queue.runs[trackKey{job: 2}]; !ok || m.queue.items[4].state() != queued {
		t.Fatal("releasing a site worker did not advance just the site group")
	}
	m.handleWorker(nextEvent(m.queue.runs[trackKey{job: 3}].events)().(workerEvent))
	if _, ok := m.queue.runs[trackKey{job: 4}]; !ok {
		t.Fatal("releasing a source worker did not advance the source group")
	}
	for key, run := range m.queue.runs {
		m.handleWorker(nextEvent(run.events)().(workerEvent))
		if m.queue.items[key.job].state() != downloadFailed {
			t.Fatalf("worker %d was still running", key.job)
		}
	}
}

func TestAlbumStartsNextTrackAfterInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := testModel(t, config.Defaults())
		album := site.Album{ID: "album"}
		tasks := []download.Task{
			{Track: site.Track{ID: "1", Source: site.Qobuz}, Album: &album},
			{Track: site.Track{ID: "2", Source: site.Qobuz}, Album: &album},
		}
		start := time.Now()
		cmd := m.enqueue(tasks, "album")
		if cmd == nil || len(m.queue.runs) != 1 || m.queue.wakeAt.Sub(start) != 1200*time.Millisecond {
			t.Fatal("the first track should start immediately and schedule the second")
		}
		outer, ok := cmd().(tea.BatchMsg)
		if !ok || len(outer) == 0 {
			t.Fatal("the album did not schedule its interval timer")
		}
		inner, ok := outer[0]().(tea.BatchMsg)
		if !ok || len(inner) != 2 {
			t.Fatal("the album did not schedule its interval timer")
		}
		m.Update(inner[1]())
		if time.Since(start) != 1200*time.Millisecond || len(m.queue.runs) != 2 || !m.queue.wakeAt.IsZero() {
			t.Fatal("the second track should start while the first is active, with no timer after the last track")
		}
		jobID := m.queue.items[0].id
		first, second := trackKey{job: jobID, track: 0}, trackKey{job: jobID, track: 1}
		m.handleWorker(workerEvent{key: second, id: m.queue.runs[second].id, result: download.Result{Path: "second.flac"}})
		if m.queue.items[0].state() != downloading || m.queue.items[0].finished() != 1 {
			t.Fatal("the second track finishing early completed the album")
		}
		m.handleWorker(workerEvent{key: first, id: m.queue.runs[first].id, err: errors.New("传输失败")})
		if m.queue.items[0].state() != downloadFailed {
			t.Fatal("the album did not report the failed track")
		}
		m.retryJob(0)
		if _, active := m.queue.runs[first]; !active || len(m.queue.runs) != 1 || m.queue.items[0].finished() != 1 {
			t.Fatal("retry should start just the unfinished track")
		}
	})
}

func TestProxyFallbackFreesSourceSchedulingSlot(t *testing.T) {
	cfg := config.Defaults()
	cfg.SourceDownloadConcurrency = 1
	m := testModel(t, cfg)
	m.queue = downloadQueue{
		items: []queueItem{
			{tracks: []queueTrack{
				{state: downloading, task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "one"}}},
				{task: download.Task{Track: site.Track{Source: site.Qobuz, ID: "two"}}},
			}},
			{tracks: []queueTrack{{task: download.Task{Track: site.Track{Source: site.Deezer, ID: "three"}}}}},
		},
		runs: map[trackKey]downloadRun{{job: 0}: {id: 1, group: sourceGroup}}, runID: 1,
	}
	m.handleWorker(workerEvent{id: 1, progress: &download.Event{MediaHost: "dl.flacdownloader.com"}})
	if m.queue.runs[trackKey{job: 0}].group != siteGroup || len(m.queue.runs) != 3 ||
		m.queue.runs[trackKey{track: 1}].group != sourceGroup || m.queue.runs[trackKey{job: 1}].group != siteGroup {
		t.Fatalf("fallback did not free the source queue while charging the site group: %+v", m.queue.runs)
	}
	for _, key := range []trackKey{{track: 1}, {job: 1}} {
		m.handleWorker(nextEvent(m.queue.runs[key].events)().(workerEvent))
	}
}

func TestAlbumFileConfirmationStaysOnSelectedTrack(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.width = 200
	m.queue = downloadQueue{
		items: []queueItem{{tracks: []queueTrack{{state: downloading}, {state: downloading}, {state: downloading}}}},
		runs:  map[trackKey]downloadRun{{}: {id: 1}, {track: 1}: {id: 2}, {track: 2}: {id: 3}}, runID: 3,
		open: true,
	}
	reply := make(chan bool, 1)
	m.handleWorker(workerEvent{key: trackKey{track: 2}, id: 3, path: "/music/repeated.flac", reply: reply})
	m.Update(key(tea.KeyEnter))
	other := make(chan bool, 1)
	m.handleWorker(workerEvent{key: trackKey{track: 1}, id: 2, path: "/music/other.flac", reply: other})
	m.handleWorker(workerEvent{id: 1, err: errors.New("传输失败")})
	if !m.queue.confirming || m.queue.confirmTrack != 2 {
		t.Fatal("another worker dismissed the open confirmation")
	}
	m.Update(key(tea.KeyEnter))
	if len(reply) != 1 || <-reply || len(other) != 0 {
		t.Fatal("the confirmation did not preserve the default skip action")
	}
}

func TestGlobalStatusChangesOnlyHeaderAndFooter(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.SetDebug(true)
	m.page = query
	m.source = site.Qobuz
	m.grantExpiry = m.statusNow.Add(10 * time.Second)
	m.queue = downloadQueue{
		items: []queueItem{{tracks: []queueTrack{{state: completed}}}, {tracks: []queueTrack{{state: downloadFailed}}}},
		runs:  map[trackKey]downloadRun{{job: 0}: {id: 1}}, sampledAt: m.statusNow, received: 4096,
	}
	m.Update(tea.PasteMsg{Content: "测试输入"})
	var terminal bytes.Buffer
	renderer := uv.NewTerminalRenderer(&terminal, []string{"TERM=xterm-256color"})
	renderer.SetFullscreen(true)
	renderer.Resize(m.width, m.height)
	screen := uv.NewScreenBuffer(m.width, m.height)
	paint := func() {
		screen.Clear()
		uv.NewStyledString(m.View().Content).Draw(screen, screen.Bounds())
		renderer.Render(screen.RenderBuffer)
		if err := renderer.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	paint()
	if !strings.Contains(terminal.String(), "测试输入") {
		t.Fatal("initial frame did not paint the foreground")
	}
	terminal.Reset()
	before := strings.Split(ansi.Strip(m.View().Content), "\n")
	body := &m.bodyCache[0]
	m.Update(statusTick{m.statusNow.Add(time.Second)})
	after := strings.Split(ansi.Strip(m.View().Content), "\n")
	if !strings.Contains(strings.Join(before[:2], " "), "00:10") || !strings.Contains(strings.Join(after[:2], " "), "00:09") || body != &m.bodyCache[0] {
		t.Fatal("credential countdown did not update in place")
	}
	if !slices.Equal(before[3:len(before)-3], after[3:len(after)-3]) {
		t.Fatal("clock tick changed the foreground content")
	}
	for _, phrase := range []string{"总任务 2", "已完成 1", "已失败 1", "4.0 KiB/s"} {
		if !strings.Contains(after[len(after)-2], phrase) {
			t.Errorf("footer missing %q: %s", phrase, after[len(after)-2])
		}
	}
	if !strings.Contains(after[len(after)-1], "Tab 队列") {
		t.Fatal("global shortcuts missing on the query page")
	}
	paint()
	delta := terminal.String()
	if !strings.Contains(delta, "00:09") || !strings.Contains(delta, "4.0 KiB/s") ||
		strings.Contains(delta, "测试输入") || strings.Contains(delta, "搜索关键词") {
		t.Fatalf("unexpected terminal redraw for a status-only update: %q", delta)
	}
	m.Update(statusTick{m.grantExpiry})
	if m.displayPage() != query || !strings.Contains(m.View().Content, "fd_sp 已过期") {
		t.Fatal("expiration interrupted the foreground or did not update")
	}
}

func TestFailedAndRateLimitedJobsDoNotTakeFocus(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = tracks
	m.requestID = 7
	m.queue.items = []queueItem{{tracks: []queueTrack{{state: downloading}}}}
	m.queue.runID = 1
	m.queue.runs = map[trackKey]downloadRun{{job: 0}: {id: 1}}
	retry := time.Now().Add(time.Minute)
	cmd := m.handleWorker(workerEvent{id: 1, err: &site.HTTPError{Status: http.StatusTooManyRequests, RetryAt: retry}})
	if cmd == nil || m.displayPage() != tracks || m.queue.items[0].state() != rateLimited {
		t.Fatal("a site cooldown interrupted the foreground")
	}
	m.cancelJob(0)
	if m.wakeQueue(queueWake{retry}) != nil || m.queue.items[0].state() != canceled {
		t.Fatal("a stale cooldown timer restarted a canceled job")
	}
	m.queue.items[0].tracks[0].state, m.queue.runID = downloading, 2
	m.queue.runs[trackKey{job: 0}] = downloadRun{id: 2}
	m.Update(workerEvent{id: 1, err: errors.New("stale")})
	if len(m.queue.runs) != 1 {
		t.Fatal("a stale worker result changed the current job")
	}
	m.Update(workerEvent{id: 2, err: errors.New("传输失败")})
	if m.requestID != 7 || m.displayPage() != tracks || m.queue.items[0].state() != downloadFailed {
		t.Fatal("a download failure changed the foreground query")
	}
}

func TestQueueDistinguishesRejectedCredentialsFromBlockedRequests(t *testing.T) {
	for _, tc := range []struct {
		name, response, notice string
		headers                http.Header
		want                   jobState
	}{
		{"site rejection", `{"error":"challenge_failed"}`, "拒绝凭证", nil, needsGrant},
		{"cloudflare", "<html>challenge</html>", "Cloudflare 验证", http.Header{"Cf-Mitigated": {"challenge"}}, downloadFailed},
		{"forbidden", "<html>blocked</html>", "返回 HTTP 403", nil, downloadFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.FDSP = grant(time.Now().Add(time.Minute))
			m := testModel(t, cfg)
			m.client = site.New(&http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/prepare" {
					return nil, errors.New("unexpected request after preparing download")
				}
				return &http.Response{
					StatusCode: http.StatusForbidden, Header: tc.headers, Body: io.NopCloser(strings.NewReader(tc.response)),
				}, nil
			})}, 0)
			m.Update(key(tea.KeyTab))
			m.enqueue([]download.Task{{
				Track:  site.Track{Source: site.Qobuz, ID: "1", Title: "曲目"},
				Format: site.Format{ID: "6", Label: "FLAC CD"},
			}}, "曲目")
			for msg := range m.queue.runs[trackKey{job: m.queue.items[0].id}].events {
				m.Update(msg)
			}
			if got := m.queue.items[0].state(); got != tc.want || m.grantRejected != (tc.want == needsGrant) {
				t.Fatalf("download state = %v, grant rejected = %v", got, m.grantRejected)
			}
			content := ansi.Strip(m.View().Content)
			if !strings.Contains(content, tc.notice) || !strings.Contains(content, "/prepare") {
				t.Fatalf("queue did not display the download failure: %s", content)
			}
			m.Update(key(tea.KeyEnter))
			if m.displayPage() != queuePage {
				t.Fatal("Enter left the queue page")
			}
		})
	}
}

func TestQueueKeepsCredentialAfterPrepare(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	previous := grant(now.Add(time.Hour))
	cfg := config.Defaults()
	cfg.FDSP = previous
	m := testModel(t, cfg)
	if err := config.Save(m.paths.Config, m.cfg); err != nil {
		t.Fatal(err)
	}
	m.client = site.New(&http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/prepare":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"permit","quedan":4}`))}, nil
		case req.URL.Path == "/qobuz-asset":
			return &http.Response{
				StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		default:
			return nil, errors.New("unexpected download request")
		}
	})}, 0)
	m.enqueue([]download.Task{{
		Track:  site.Track{Source: site.Qobuz, ID: "1", Title: "曲目"},
		Format: site.Format{ID: "6", Label: "FLAC CD"},
	}}, "曲目")
	run := m.queue.runs[trackKey{job: m.queue.items[0].id}]
	prepared := false
	for msg := range run.events {
		m.Update(msg)
		if msg.progress != nil && msg.progress.Phase == "解析下载地址" {
			prepared = true
			break
		}
	}
	run.cancel()
	for range run.events {
	}
	if !prepared {
		t.Fatal("download did not complete preparation")
	}
	saved, err := config.Load(m.paths.Config)
	if err != nil || saved.FDSP != previous || m.cfg.FDSP != previous {
		t.Fatalf("expected credential in config and model: %v", err)
	}
	wantExpiry, _ := config.Expiry(previous)
	if !m.grantExpiry.Equal(wantExpiry) {
		t.Fatal("credential countdown has the wrong expiration")
	}
	if m.remain == nil || *m.remain != 4 {
		t.Fatal("preparation did not update the quota")
	}
}

func TestQueueSeparatesDetailsAndShowsAbsoluteCompletedPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	output := "./downloads"
	trackPath, err := filepath.Abs(filepath.Join(output, "Album", "song.flac"))
	if err != nil {
		t.Fatal(err)
	}
	albumDir := filepath.Dir(trackPath)
	album := site.Album{ID: "a1", Title: "Album"}
	m := testModel(t, config.Defaults())
	m.width = 200
	m.queue = downloadQueue{
		open: true,
		items: []queueItem{
			{title: "Single", output: output, tracks: []queueTrack{{state: downloading}}},
			{title: "Album", output: output, tracks: []queueTrack{{state: downloading, task: download.Task{Album: &album}}}},
		},
		runs: map[trackKey]downloadRun{
			{job: 0}: {id: 1},
			{job: 1}: {id: 2},
		},
	}
	m.Update(workerEvent{key: trackKey{job: 0}, id: 1, path: trackPath, reply: make(chan bool, 1)})
	m.Update(key(tea.KeyEnter))
	wantConflict := output + string(os.PathSeparator) + filepath.Join("Album", "song.flac")
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, wantConflict) || strings.Contains(view, trackPath) {
		t.Fatalf("file conflict lost the configured path: %s", view)
	}
	rightPaneJoined := func(view string) string {
		var b strings.Builder
		for _, line := range strings.Split(ansi.Strip(view), "\n") {
			if _, right, ok := strings.Cut(line, " │ "); ok {
				b.WriteString(strings.TrimSpace(right))
			}
		}
		return b.String()
	}
	// Completed single track displays the absolute track file path (wrapped inside preview pane).
	m.Update(workerEvent{key: trackKey{job: 0}, id: 1, result: download.Result{Path: trackPath}})
	singleView := m.View().Content
	if m.queue.items[0].last.Path != trackPath || !strings.Contains(rightPaneJoined(singleView), trackPath) {
		t.Fatalf("completed single track did not display absolute file path %q: %s", trackPath, ansi.Strip(singleView))
	}
	// Completed album displays the absolute album directory path (wrapped inside preview pane).
	m.Update(workerEvent{key: trackKey{job: 1}, id: 2, result: download.Result{Path: trackPath}})
	m.Update(key(tea.KeyDown))
	albumView := m.View().Content
	albumJoined := rightPaneJoined(albumView)
	if m.queue.items[1].last.Path != albumDir || !strings.Contains(albumJoined, albumDir) || strings.Contains(albumJoined, trackPath) {
		t.Fatalf("completed album did not display absolute album directory %q: %s", albumDir, ansi.Strip(albumView))
	}
}

func TestExitWaitsForActiveTransferToStop(t *testing.T) {
	m := testModel(t, config.Defaults())
	var canceledCount int
	m.queue = downloadQueue{
		runs: map[trackKey]downloadRun{
			{job: 0}: {id: 1, cancel: func() { canceledCount++ }},
			{job: 1}: {id: 2, cancel: func() { canceledCount++ }},
		},
		runID: 2,
		items: []queueItem{{tracks: []queueTrack{{state: downloading}}}, {tracks: []queueTrack{{state: downloading}}}, {tracks: []queueTrack{{}}}},
	}
	// First Ctrl+C opens the quit confirmation popup without canceling transfers yet.
	_, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}))
	if !m.quitConfirm || m.quitting || canceledCount != 0 {
		t.Fatalf("first Ctrl+C should open quit confirmation modal: confirm=%v quitting=%v canceled=%d",
			m.quitConfirm, m.quitting, canceledCount)
	}
	// Second Ctrl+C confirms exit and waits for active transfers to unwind cleanly.
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}))
	if cmd != nil || canceledCount != 2 || m.quitConfirm || !m.quitting || m.queue.items[0].state() != canceling || m.queue.items[1].state() != canceling {
		t.Fatal("exit did not wait for the active task to retain its temporary file")
	}
	_, cmd = m.Update(workerEvent{id: 1, err: context.Canceled})
	if cmd != nil {
		t.Fatal("exit finished while another transfer was still stopping")
	}
	_, cmd = m.Update(workerEvent{key: trackKey{job: 1}, id: 2, err: context.Canceled})
	if cmd == nil {
		t.Fatal("exit did not complete after cancellation")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok || m.queue.items[2].state() != queued {
		t.Fatal("exit started another task instead of quitting")
	}
}

func TestQuitConfirmationModalAllExitTriggers(t *testing.T) {
	ctrlC := tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})

	for _, tc := range []struct {
		name    string
		setup   func(*Model)
		trigger tea.KeyPressMsg
	}{
		{
			name:    "Esc on empty home",
			setup:   func(m *Model) { m.page = query },
			trigger: key(tea.KeyEsc),
		},
		{
			name: "q on tracks list",
			setup: func(m *Model) {
				m.page = tracks
				m.tracks = []site.Track{{ID: "1", Title: "Song A"}}
			},
			trigger: key('q'),
		},
		{
			name: "q on quality modal",
			setup: func(m *Model) {
				m.page = tracks
				m.openFormatModal([]site.Track{{ID: "1", Title: "Song A"}}, []site.Format{{ID: "flac", Label: "FLAC"}}, false)
			},
			trigger: key('q'),
		},
		{
			name:    "q on queue overlay",
			setup:   func(m *Model) { m.queue.open = true },
			trigger: key('q'),
		},
		{
			name:    "Ctrl+C while help open",
			setup:   func(m *Model) { m.page = tracks; m.helpOpen = true },
			trigger: ctrlC,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testModel(t, config.Defaults())
			m.Update(tea.WindowSizeMsg{Width: 110, Height: 26})
			m.queue.items = []queueItem{{
				title:  "Album",
				tracks: []queueTrack{{state: downloading}, {state: queued}},
			}}
			tc.setup(m)

			_, cmd := m.Update(tc.trigger)
			if !m.quitConfirm || m.quitting || cmd != nil {
				t.Fatalf("expected quit confirmation modal: confirm=%v quitting=%v cmd=%v", m.quitConfirm, m.quitting, cmd)
			}
			view := ansi.Strip(m.View().Content)
			if !strings.Contains(view, "╭") || !strings.Contains(view, "确认退出") || !strings.Contains(view, "1 首正在下载") || !strings.Contains(view, "1 首等待中") {
				t.Fatalf("unexpected quit confirmation modal view:\n%s", view)
			}

			// Default Enter keeps downloading and closes modal.
			m.Update(key(tea.KeyEnter))
			if m.quitConfirm || m.quitting {
				t.Fatalf("Enter on default option should cancel exit: confirm=%v quitting=%v", m.quitConfirm, m.quitting)
			}

			// Re-trigger and confirm with down + Enter.
			m.Update(tc.trigger)
			m.Update(key(tea.KeyDown))
			_, quitCmd := m.Update(key(tea.KeyEnter))
			if m.quitConfirm || !m.quitting || quitCmd == nil {
				t.Fatalf("confirming exit did not quit: confirm=%v quitting=%v cmd=%v", m.quitConfirm, m.quitting, quitCmd)
			}
		})
	}

	// Finished-only queue exits immediately without confirmation modal.
	m := testModel(t, config.Defaults())
	m.page = tracks
	m.queue.items = []queueItem{{
		title:  "Done",
		tracks: []queueTrack{{state: completed}, {state: downloadFailed}, {state: canceled}},
	}}
	_, cmd := m.Update(key('q'))
	if m.quitConfirm || !m.quitting || cmd == nil {
		t.Fatalf("finished-only queue should exit immediately: confirm=%v quitting=%v cmd=%v", m.quitConfirm, m.quitting, cmd)
	}
}
