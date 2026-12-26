package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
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
	cfg.DownloadConcurrency = 1
	m := testModel(t, cfg)
	activeCanceled := false
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Runs:      map[trackKey]downloadRun{{Job: 1}: {ID: 1, Cancel: func() { activeCanceled = true }}},
			RunID:     1,
			NextJobID: 1,
			Jobs:      []queueItem{{ID: 1, Title: "单曲", Tracks: []queueTrack{{State: downloading}}}},
		},
	}
	m.page, m.cursor = albumTracks, 1
	m.album = site.Album{ID: "album", Title: "两首歌"}
	m.openFormatModal([]site.Track{{ID: "1"}, {ID: "2"}}, []site.Format{{ID: "6", Label: "FLAC CD"}}, true)
	m.Update(key(tea.KeyEnter))
	if m.displayPage() != albumTracks || m.formatOpen || m.cursor != 1 || len(m.queue.sched.Jobs) != 2 || len(m.queue.sched.Runs) != 1 {
		t.Fatal("adding an album changed the foreground or interrupted the active job")
	}
	// Newest enqueued album is prepended at index 0; existing active job moves to index 1.
	album := m.queue.sched.Jobs[0]
	if len(album.Tracks) != 2 || album.Tracks[0].Task.Album.ID != "album" || album.Tracks[1].Task.Format.ID != "6" || album.State() != queued {
		t.Fatalf("album confirmation produced the wrong queue entry: %+v", album)
	}

	m.Update(key(tea.KeyTab))
	m.Update(key('x'))
	if m.queue.sched.Jobs[0].State() != canceled || len(m.queue.sched.Runs) != 1 || activeCanceled {
		t.Fatal("canceling a queued entry stopped another job")
	}
	m.Update(key(tea.KeyDown))
	m.Update(key('x'))
	if m.queue.sched.Jobs[1].State() != canceling || !activeCanceled || len(m.queue.sched.Runs) != 1 {
		t.Fatal("active job should remain occupied until cancellation finishes")
	}
	m.Update(key(tea.KeyTab))
	m.Update(workerEvent{Key: trackKey{Job: 1}, RunID: 1, Err: context.Canceled})
	if m.displayPage() != albumTracks || m.queue.sched.Jobs[1].State() != canceled || len(m.queue.sched.Runs) != 0 {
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

func TestQueueStartsJobsUpToConcurrencyLimit(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 2
	m := testModel(t, cfg)
	sources := []site.Source{site.Tidal, site.Deezer, site.Qobuz, site.Qobuz}
	for i, source := range sources {
		track := site.Track{Source: source, ID: site.ID(string(rune('a' + i)))}
		m.queue.sched.Jobs = append(m.queue.sched.Jobs, queueItem{Tracks: []queueTrack{{Task: download.Task{Track: track}}}})
	}
	if m.startQueued() == nil {
		t.Fatal("queue did not start")
	}
	for i, started := range []bool{true, true, false, false} {
		_, ok := m.queue.sched.Runs[trackKey{Job: i}]
		if ok != started {
			t.Fatalf("job %d started = %v, want %v", i, ok, started)
		}
	}

	// These workers finish without a network request due to their empty formats.
	m.handleWorker(nextEvent(m.queue.sched.Runs[trackKey{Job: 0}].Events)().(workerEvent))
	if _, ok := m.queue.sched.Runs[trackKey{Job: 2}]; !ok || m.queue.sched.Jobs[3].State() != queued {
		t.Fatal("releasing a worker did not advance the next queued job")
	}
	m.handleWorker(nextEvent(m.queue.sched.Runs[trackKey{Job: 1}].Events)().(workerEvent))
	if _, ok := m.queue.sched.Runs[trackKey{Job: 3}]; !ok {
		t.Fatal("releasing a second worker did not advance the fourth job")
	}
	for key, run := range m.queue.sched.Runs {
		m.handleWorker(nextEvent(run.Events)().(workerEvent))
		if m.queue.sched.Jobs[key.Job].State() != downloadFailed {
			t.Fatalf("worker %d was still running", key.Job)
		}
	}
}

func TestAlbumStartsTracksUpToConcurrencyAndRetriesFailed(t *testing.T) {
	m := testModel(t, config.Defaults())
	album := site.Album{ID: "album"}
	tasks := []download.Task{
		{Track: site.Track{ID: "1", Source: site.Qobuz}, Album: &album},
		{Track: site.Track{ID: "2", Source: site.Qobuz}, Album: &album},
	}
	cmd := m.enqueue(tasks, "album")
	if cmd == nil || len(m.queue.sched.Runs) != 2 || !m.queue.sched.WakeAt.IsZero() {
		t.Fatalf("both album tracks should start up to download_concurrency=2 without interval timer: runs=%d wakeAt=%v", len(m.queue.sched.Runs), m.queue.sched.WakeAt)
	}
	jobID := m.queue.sched.Jobs[0].ID
	first, second := trackKey{Job: jobID, Track: 0}, trackKey{Job: jobID, Track: 1}
	m.handleWorker(workerEvent{Key: second, RunID: m.queue.sched.Runs[second].ID, Result: download.Result{Path: "second.flac"}})
	if m.queue.sched.Jobs[0].State() != downloading || m.queue.sched.Jobs[0].Finished() != 1 {
		t.Fatal("the second track finishing early completed the album")
	}
	m.handleWorker(workerEvent{Key: first, RunID: m.queue.sched.Runs[first].ID, Err: errors.New("传输失败")})
	if m.queue.sched.Jobs[0].State() != downloadFailed {
		t.Fatal("the album did not report the failed track")
	}
	m.retryJob(0)
	if _, active := m.queue.sched.Runs[first]; !active || len(m.queue.sched.Runs) != 1 || m.queue.sched.Jobs[0].Finished() != 1 {
		t.Fatal("retry should start just the unfinished track")
	}
	for _, run := range m.queue.sched.Runs {
		run.Cancel()
		for range run.Events {
		}
	}
}

func TestAlbumFileConfirmationStaysOnSelectedTrack(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.width = 200
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Jobs:  []queueItem{{Tracks: []queueTrack{{State: downloading}, {State: downloading}, {State: downloading}}}},
			Runs:  map[trackKey]downloadRun{{}: {ID: 1}, {Track: 1}: {ID: 2}, {Track: 2}: {ID: 3}},
			RunID: 3,
		},
		open: true,
	}
	reply := make(chan bool, 1)
	m.handleWorker(workerEvent{Key: trackKey{Track: 2}, RunID: 3, Path: "/music/repeated.flac", Reply: reply})
	m.Update(key(tea.KeyEnter))
	other := make(chan bool, 1)
	m.handleWorker(workerEvent{Key: trackKey{Track: 1}, RunID: 2, Path: "/music/other.flac", Reply: other})
	m.handleWorker(workerEvent{RunID: 1, Err: errors.New("传输失败")})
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
		sched: download.Scheduler{
			Jobs:  []queueItem{{Tracks: []queueTrack{{State: completed}}}, {Tracks: []queueTrack{{State: downloadFailed}}}},
			Runs:  map[trackKey]downloadRun{{Job: 0}: {ID: 1}},
			Speed: download.SpeedMeter{SampledAt: m.statusNow, Received: 4096},
		},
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
	m.queue.sched.Jobs = []queueItem{{Tracks: []queueTrack{{State: downloading}}}}
	m.queue.sched.RunID = 1
	m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 0}: {ID: 1}}
	retry := time.Now().Add(time.Minute)
	cmd := m.handleWorker(workerEvent{RunID: 1, Err: &site.HTTPError{Status: http.StatusTooManyRequests, RetryAt: retry}})
	if cmd == nil || m.displayPage() != tracks || m.queue.sched.Jobs[0].State() != rateLimited {
		t.Fatal("a site cooldown interrupted the foreground")
	}
	m.cancelJob(0)
	if m.wakeQueue(queueWake{retry}) != nil || m.queue.sched.Jobs[0].State() != canceled {
		t.Fatal("a stale cooldown timer restarted a canceled job")
	}
	m.queue.sched.Jobs[0].Tracks[0].State, m.queue.sched.RunID = downloading, 2
	m.queue.sched.Runs[trackKey{Job: 0}] = downloadRun{ID: 2}
	m.Update(workerEvent{RunID: 1, Err: errors.New("stale")})
	if len(m.queue.sched.Runs) != 1 {
		t.Fatal("a stale worker result changed the current job")
	}
	m.Update(workerEvent{RunID: 2, Err: errors.New("传输失败")})
	if m.requestID != 7 || m.displayPage() != tracks || m.queue.sched.Jobs[0].State() != downloadFailed {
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
			for msg := range m.queue.sched.Runs[trackKey{Job: m.queue.sched.Jobs[0].ID}].Events {
				m.Update(msg)
			}
			if got := m.queue.sched.Jobs[0].State(); got != tc.want || m.queue.sched.GrantRejected != (tc.want == needsGrant) {
				t.Fatalf("download state = %v, grant rejected = %v", got, m.queue.sched.GrantRejected)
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
	run := m.queue.sched.Runs[trackKey{Job: m.queue.sched.Jobs[0].ID}]
	prepared := false
	for msg := range run.Events {
		m.Update(msg)
		if msg.Progress != nil && msg.Progress.Phase == "解析下载地址" {
			prepared = true
			break
		}
	}
	run.Cancel()
	for range run.Events {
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
		sched: download.Scheduler{
			Jobs: []queueItem{
				{Title: "Single", OutputDir: output, Tracks: []queueTrack{{State: downloading}}},
				{Title: "Album", OutputDir: output, Tracks: []queueTrack{{State: downloading, Task: download.Task{Album: &album}}}},
			},
			Runs: map[trackKey]downloadRun{
				{Job: 0}: {ID: 1},
				{Job: 1}: {ID: 2},
			},
		},
	}
	m.Update(workerEvent{Key: trackKey{Job: 0}, RunID: 1, Path: trackPath, Reply: make(chan bool, 1)})
	m.Update(key(tea.KeyEnter))
	wantConflict := output + string(os.PathSeparator) + filepath.Join("Album", "song.flac")
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, wantConflict) || strings.Contains(view, trackPath) {
		t.Fatalf("file conflict lost the configured path: %s", view)
	}
	rightPaneJoined := func(view string) string {
		var b strings.Builder
		for line := range strings.SplitSeq(ansi.Strip(view), "\n") {
			if _, right, ok := strings.Cut(line, " │ "); ok {
				b.WriteString(strings.TrimSpace(right))
			}
		}
		return b.String()
	}
	// Completed single track displays the absolute track file path (wrapped inside preview pane).
	m.Update(workerEvent{Key: trackKey{Job: 0}, RunID: 1, Result: download.Result{Path: trackPath}})
	singleView := m.View().Content
	if m.queue.sched.Jobs[0].Last.Path != trackPath || !strings.Contains(rightPaneJoined(singleView), trackPath) {
		t.Fatalf("completed single track did not display absolute file path %q: %s", trackPath, ansi.Strip(singleView))
	}
	// Completed album displays the absolute album directory path (wrapped inside preview pane).
	m.Update(workerEvent{Key: trackKey{Job: 1}, RunID: 2, Result: download.Result{Path: trackPath}})
	m.Update(key(tea.KeyDown))
	albumView := m.View().Content
	albumJoined := rightPaneJoined(albumView)
	if m.queue.sched.Jobs[1].Last.Path != albumDir || !strings.Contains(albumJoined, albumDir) || strings.Contains(albumJoined, trackPath) {
		t.Fatalf("completed album did not display absolute album directory %q: %s", albumDir, ansi.Strip(albumView))
	}
}

func TestExitWaitsForActiveTransferToStop(t *testing.T) {
	m := testModel(t, config.Defaults())
	var canceledCount int
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Runs: map[trackKey]downloadRun{
				{Job: 0}: {ID: 1, Cancel: func() { canceledCount++ }},
				{Job: 1}: {ID: 2, Cancel: func() { canceledCount++ }},
			},
			RunID: 2,
			Jobs:  []queueItem{{Tracks: []queueTrack{{State: downloading}}}, {Tracks: []queueTrack{{State: downloading}}}, {Tracks: []queueTrack{{}}}},
		},
	}
	// First Ctrl+C opens the quit confirmation popup without canceling transfers yet.
	_, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}))
	if !m.quitConfirm || m.quitting || canceledCount != 0 {
		t.Fatalf("first Ctrl+C should open quit confirmation modal: confirm=%v quitting=%v canceled=%d",
			m.quitConfirm, m.quitting, canceledCount)
	}
	// Second Ctrl+C confirms exit and waits for active transfers to unwind cleanly.
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl}))
	if cmd != nil || canceledCount != 2 || m.quitConfirm || !m.quitting || m.queue.sched.Jobs[0].State() != canceling || m.queue.sched.Jobs[1].State() != canceling {
		t.Fatal("exit did not wait for the active task to retain its temporary file")
	}
	_, cmd = m.Update(workerEvent{RunID: 1, Err: context.Canceled})
	if cmd != nil {
		t.Fatal("exit finished while another transfer was still stopping")
	}
	_, cmd = m.Update(workerEvent{Key: trackKey{Job: 1}, RunID: 2, Err: context.Canceled})
	if cmd == nil {
		t.Fatal("exit did not complete after cancellation")
	}
	if !execQuitCmd(cmd) || m.queue.sched.Jobs[2].State() != queued {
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
			m.queue.sched.Jobs = []queueItem{{
				Title:  "Album",
				Tracks: []queueTrack{{State: downloading}, {State: queued}},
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
	m.queue.sched.Jobs = []queueItem{{
		Title:  "Done",
		Tracks: []queueTrack{{State: completed}, {State: downloadFailed}, {State: canceled}},
	}}
	_, cmd := m.Update(key('q'))
	if m.quitConfirm || !m.quitting || cmd == nil {
		t.Fatalf("finished-only queue should exit immediately: confirm=%v quitting=%v cmd=%v", m.quitConfirm, m.quitting, cmd)
	}
}

func TestQuitDrainsAndPersistsFinalTrackState(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.queue.sched.Jobs = []queueItem{{
		ID:        1,
		Title:     "Song",
		OutputDir: m.cfg.OutputDir,
		Tracks:    []queueTrack{{State: downloading, Task: download.Task{Track: site.Track{ID: "1", Title: "Song", Source: site.Qobuz}}}},
	}}
	m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 1, Track: 0}: {ID: 1, Cancel: func() {}}}
	m.quitting = true
	m.stateSavePending = true // Even with an earlier save pending, quit drain must still persist final state.

	_, cmd := m.Update(workerEvent{
		Key:    trackKey{Job: 1, Track: 0},
		RunID:  1,
		Result: download.Result{Path: "/tmp/Song.flac"},
	})
	if cmd == nil {
		t.Fatal("expected quit sequence command")
	}
	if !execQuitCmd(cmd) {
		t.Fatal("quit drain command did not emit tea.QuitMsg")
	}
	st, err := config.LoadState(m.paths.StateFile())
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	jobs, _ := decodeQueueState(st.QueueJobs)
	if len(jobs) != 1 || jobs[0].State() != completed {
		t.Fatalf("expected final completed track persisted on quit drain, got %+v", jobs)
	}
}

func TestBackgroundConflictShowsToastWhenQueueClosed(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = tracks
	m.queue.open = false
	jobID := m.queue.sched.AddJob(queueItem{
		Title:  "Track",
		Tracks: []queueTrack{{State: downloading}},
	}, true)
	key := trackKey{Job: jobID, Track: 0}
	events := make(chan workerEvent, 1)
	m.queue.sched.Runs = map[trackKey]downloadRun{key: {ID: 7, Events: events}}

	reply := make(chan bool, 1)
	m.Update(workerEvent{
		Key:   key,
		RunID: 7,
		Path:  "/tmp/song.flac",
		Reply: reply,
	})
	if !strings.Contains(m.note, "同名文件") || m.toastUntil.IsZero() {
		t.Fatalf("expected conflict toast when queue is closed, got note=%q toastUntil=%v", m.note, m.toastUntil)
	}

	// When queue is already open, EventConflict should not overwrite note with the background toast.
	m.note = ""
	m.toastUntil = time.Time{}
	m.queue.open = true
	m.Update(workerEvent{
		Key:   key,
		RunID: 7,
		Path:  "/tmp/song2.flac",
		Reply: make(chan bool, 1),
	})
	if m.note != "" {
		t.Fatalf("expected no background conflict toast while queue is open, got %q", m.note)
	}
}

func execQuitCmd(c tea.Cmd) bool {
	if c == nil {
		return false
	}
	msg := c()
	switch v := msg.(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		gotQuit := false
		for _, sub := range v {
			if execQuitCmd(sub) {
				gotQuit = true
			}
		}
		return gotQuit
	default:
		rv := reflect.ValueOf(msg)
		if rv.IsValid() && rv.Kind() == reflect.Slice && rv.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			gotQuit := false
			for i := range rv.Len() {
				if execQuitCmd(rv.Index(i).Interface().(tea.Cmd)) {
					gotQuit = true
				}
			}
			return gotQuit
		}
	}
	return false
}
