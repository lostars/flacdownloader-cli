package ui

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

func testModel(t *testing.T, c config.Config) *Model {
	t.Helper()
	prev := i18n.Current()
	i18n.Set(i18n.ZH)
	t.Cleanup(func() { i18n.Set(prev) })
	root := t.TempDir()
	paths := config.Paths{Config: filepath.Join(root, "config.yaml"), State: filepath.Join(root, "state")}
	c.OutputDir = filepath.Join(root, "out")
	return New(t.Context(), site.NewWithDownloadLimits(nil, 0, c.SiteDownloadConcurrency, c.SourceDownloadConcurrency), c, paths)
}

func key(code rune) tea.KeyPressMsg {
	text := ""
	if code > 31 && code < 0xe000 {
		text = string(code)
	}
	return tea.KeyPressMsg(tea.Key{Code: code, Text: text})
}

func grant(expiry time.Time) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:192.0.2.1:example", expiry.Unix()))) + ".example"
}

func TestStartupAlwaysOpensMenuAndDisablesManualCredentialPrompt(t *testing.T) {
	for _, fdsp := range []string{"", grant(time.Now().Add(-time.Minute))} {
		cfg := config.Defaults()
		cfg.FDSP = fdsp
		m := New(t.Context(), nil, cfg, config.Paths{})
		if m.displayPage() != menu {
			t.Fatal("startup should always open the menu without a manual credential prompt")
		}
		m.Update(key('u'))
		if m.displayPage() != menu {
			t.Fatal("u should no longer open a credential prompt")
		}
	}
}

func TestCredentialFailurePausesJobInQueueWithoutTakingFocus(t *testing.T) {
	cfg := config.Defaults()
	cfg.FDSP = grant(time.Now().Add(-time.Minute))
	m := testModel(t, cfg)
	task := download.Task{Track: site.Track{Source: site.Qobuz, ID: "1", Title: "曲目"}}
	m.queue.items = []queueItem{{title: "曲目", output: m.cfg.OutputDir, tracks: []queueTrack{{task: task, state: downloading}}}}
	m.queue.runID = 1
	m.queue.runs = map[trackKey]downloadRun{{job: 0}: {id: 1, group: 1, grant: m.cfg.FDSP}}
	m.handleWorker(workerEvent{id: 1, err: site.ErrCredential})
	if m.displayPage() != menu || m.queue.items[0].state() != needsGrant || !m.grantRejected {
		t.Fatal("credential failure should pause the job in the queue and keep focus")
	}
}

func TestAlbumSelectAll(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = loading
	m.Update(loaded{dest: albumTracks, album: site.Album{
		ID: "abc", Title: "专辑", Tracks: []site.Track{{ID: "1", Title: "一"}, {ID: "2", Title: "二"}},
	}})
	if !m.selected[0] || !m.selected[1] {
		t.Fatal("newly opened album was not selected in full")
	}
	m.Update(key('a'))
	if m.selected[0] || m.selected[1] {
		t.Fatal("all tracks should be deselected")
	}
	m.Update(key('a'))
	m.Update(key(tea.KeyEnter))
	if m.page != formats || len(m.candidates) != 2 || m.formatBack != albumTracks {
		t.Fatal("album selection was not applied")
	}
}

func TestAlbumSpaceTogglesOnlyCurrentTrack(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = loading
	m.Update(loaded{dest: albumTracks, album: site.Album{
		Tracks: []site.Track{{ID: "1", Title: "一"}, {ID: "2", Title: "二"}},
	}})
	m.Update(key(tea.KeyDown))
	m.Update(key(tea.KeySpace))
	if !m.selected[0] || m.selected[1] || !strings.Contains(ansi.Strip(m.View().Content), "▶ [ ]") {
		t.Fatal("space did not deselect the current row")
	}
	m.Update(key(tea.KeyEnter))
	if m.page != formats || len(m.candidates) != 1 || m.candidates[0].ID != "1" {
		t.Fatal("unselected track was included in the download selection")
	}
	m.Update(key(tea.KeyEsc))
	m.Update(key(tea.KeyHome))
	m.Update(key(tea.KeySpace))
	m.Update(key(tea.KeyEnter))
	if m.page != albumTracks || len(m.candidates) != 0 || m.status == "" {
		t.Fatal("empty selection left the album page")
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeySpace}))
	if !m.selected[0] || m.selected[1] || m.status != "" {
		t.Fatal("space did not restore selection")
	}
}

func TestHomeSettingsAndShortcutsEachUseOneLine(t *testing.T) {
	cfg := config.Defaults()
	cfg.FDSP = grant(time.Now().Add(time.Minute))
	m := testModel(t, cfg)
	remaining := 98
	m.remain = &remaining
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	header := strings.Join(lines[:2], " ")
	if !strings.Contains(header, "下载目录") || strings.Contains(header, "fd_sp") || strings.Contains(header, "剩余解析额度") {
		t.Fatalf("default header should show only output dir, got: %q", lines[:2])
	}
	m.SetDebug(true)
	debugLines := strings.Split(ansi.Strip(m.View().Content), "\n")
	debugHeader := strings.Join(debugLines[:2], " ")
	if !strings.Contains(debugHeader, "fd_sp 有效至") || !strings.Contains(debugHeader, "下载目录") ||
		!strings.Contains(debugHeader, "剩余解析额度 98") {
		t.Fatalf("debug settings missing from header: %q", debugLines)
	}
	for _, hint := range []string{"Enter 确认", "Tab 队列", "q 退出"} {
		if !strings.Contains(lines[len(lines)-1], hint) {
			t.Fatalf("shortcut %q missing from footer: %q", hint, lines)
		}
	}
	if strings.Contains(lines[len(lines)-1], "│") {
		t.Fatalf("unexpected vertical separator in shortcut bar: %q", lines[len(lines)-1])
	}
	for _, removed := range []string{"更新凭证", "下载目录"} {
		if strings.Contains(lines[len(lines)-1], removed) {
			t.Fatalf("removed shortcut %q still present in footer: %q", removed, lines[len(lines)-1])
		}
	}
	foundArrow := false
	for _, line := range lines {
		if strings.HasPrefix(line, "▶ ") {
			foundArrow = true
			break
		}
	}
	if !foundArrow {
		t.Fatalf("the home selection has no prominent arrow: %q", lines)
	}
}

func TestHomeShortcuts(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = menu
	m.Update(key(tea.KeyEnd))
	if m.itemCount() != 6 || m.cursor != 5 {
		t.Fatal("home menu includes unexpected entries")
	}
	m.Update(key('u'))
	m.Update(key('d'))
	if m.displayPage() != menu {
		t.Fatal("u and d should not leave menu")
	}
	_, cmd := m.Update(key('q'))
	if cmd == nil {
		t.Fatal("q did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not send a quit message")
	}
}

func TestExitShortcutsAndInputLetterQ(t *testing.T) {
	ctrlC := tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})
	for _, p := range []page{tracks, albums, albumTracks, formats, loading, queuePage} {
		for _, shortcut := range []tea.KeyPressMsg{key('q'), ctrlC} {
			m := testModel(t, config.Defaults())
			m.page, m.queue.open = p, p == queuePage
			_, cmd := m.Update(shortcut)
			if !m.quitting || cmd == nil {
				t.Fatalf("%s did not exit on page %d", shortcut, p)
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatalf("%s did not send a quit message on page %d", shortcut, p)
			}
		}
	}
	for _, p := range []page{query} {
		m := testModel(t, config.Defaults())
		m.page = p
		m.Update(key('q'))
		if m.quitting || string(m.input.value) != "q" {
			t.Fatalf("typing q on input page %d should insert q, quitting=%v value=%q", p, m.quitting, string(m.input.value))
		}
		_, cmd := m.Update(ctrlC)
		if !m.quitting || cmd == nil {
			t.Fatalf("ctrl+c did not exit on input page %d", p)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("ctrl+c did not send quit on input page %d", p)
		}
	}
	// Second Ctrl+C while waiting for workers to unwind forces immediate quit.
	m := testModel(t, config.Defaults())
	m.quitting = true
	_, cmd := m.Update(ctrlC)
	if cmd == nil {
		t.Fatal("second ctrl+c did not force quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("second ctrl+c did not send tea.QuitMsg")
	}
}

func TestNarrowViewAndConflictDefault(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = menu
	m.Update(tea.WindowSizeMsg{Width: 19, Height: 8})
	m.Update(key(tea.KeyEnd))
	for _, line := range strings.Split(m.View().Content, "\n") {
		if ansi.StringWidth(line) > 19 {
			t.Fatalf("line too wide: %q", line)
		}
	}
	m.queue.items = []queueItem{{tracks: []queueTrack{{state: downloading}}}}
	m.queue.runID = 1
	m.queue.runs = map[trackKey]downloadRun{{job: 0}: {id: 1, events: make(chan workerEvent, 1)}}
	answer := make(chan bool, 1)
	m.Update(workerEvent{id: 1, path: "/path/曲.flac", reply: answer})
	if m.displayPage() != menu {
		t.Fatal("a file conflict took focus away from the foreground")
	}
	m.Update(key(tea.KeyTab))
	m.Update(key(tea.KeyEnter))
	if !m.queue.confirming || m.queue.choice != 0 {
		t.Fatal("skip was not the default")
	}
	m.Update(key(tea.KeyEnter))
	if <-answer {
		t.Fatal("overwriting without explicit choice")
	}
}

func TestTidalAlbumEntryDisplaysAndReusesCachedFormats(t *testing.T) {
	formatRequests := 0
	m := testModel(t, config.Defaults())
	m.client = site.New(&http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/tidal/status":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"search":true,"download":true}`))}, nil
		case "/api/tidal/formats":
			formatRequests++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"formats":[{"id":"LOSSLESS","label":"FLAC CD"}]}`))}, nil
		default:
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
	})}, 0)

	// Entry 4 is "TIDAL 专辑".
	m.page, m.cursor = menu, 4
	m.Update(key(tea.KeyEnter))
	if m.page != query || m.source != site.Tidal || !m.albumMode {
		t.Fatalf("unexpected state after selecting TIDAL album: page=%d source=%s albumMode=%v", m.page, m.source, m.albumMode)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "TIDAL 专辑") {
		t.Fatalf("query view missing TIDAL 专辑 heading: %s", ansi.Strip(m.View().Content))
	}

	// Simulate loaded TIDAL album with pre-fetched formats and verify top display + zero extra requests on Enter.
	lossless := true
	m.page = loading
	m.Update(loaded{
		id:      m.requestID,
		dest:    albumTracks,
		formats: []site.Format{{ID: "LOSSLESS", Label: "FLAC CD"}},
		album: site.Album{
			ID: "534099001", Source: site.Tidal, Title: "The Platinum Collection", Artist: "Queen",
			Tracks: []site.Track{
				{ID: "1", Source: site.Tidal, Title: "Bohemian Rhapsody", Lossless: &lossless},
				{ID: "2", Source: site.Tidal, Title: "Another One Bites The Dust", Lossless: &lossless},
			},
		},
	})
	albumView := ansi.Strip(m.View().Content)
	if !strings.Contains(albumView, "可选音质：FLAC CD") {
		t.Fatalf("album detail view missing top optional qualities: %s", albumView)
	}

	// Pressing Enter reuses cached albumFormats without issuing a new /api/tidal/formats request.
	m.Update(key(tea.KeyEnter))
	if m.page != formats || formatRequests != 0 || len(m.formats) != 1 || m.formats[0].ID != "LOSSLESS" || len(m.candidates) != 2 {
		t.Fatalf("TIDAL album Enter did not reuse cached formats: page=%d requests=%d formats=%+v candidates=%d", m.page, formatRequests, m.formats, len(m.candidates))
	}
	formatView := ansi.Strip(m.View().Content)
	if strings.Contains(formatView, "可选音质：") || !strings.Contains(formatView, "FLAC CD") {
		t.Fatalf("formats view should list options without redundant summary: %s", formatView)
	}
}

func TestEnglishLocaleUI(t *testing.T) {
	prev := i18n.Current()
	i18n.Set(i18n.EN)
	t.Cleanup(func() { i18n.Set(prev) })

	root := t.TempDir()
	cfg := config.Defaults()
	cfg.OutputDir = "./downloads"
	paths := config.Paths{Config: filepath.Join(root, "config.yaml"), State: filepath.Join(root, "state")}
	m := New(t.Context(), site.NewWithDownloadLimits(nil, 0, cfg.SiteDownloadConcurrency, cfg.SourceDownloadConcurrency), cfg, paths)

	home := ansi.Strip(m.View().Content)
	if strings.Contains(home, "fd_sp") {
		t.Errorf("default English home view should hide fd_sp status:\n%s", home)
	}
	for _, want := range []string{"Output ./downloads", "Qobuz Tracks", "TIDAL Albums", "Top Charts", "Queue  Jobs 0", "Tab Queue"} {
		if !strings.Contains(home, want) {
			t.Errorf("English home view missing %q:\n%s", want, home)
		}
	}
	m.SetDebug(true)
	debugHome := ansi.Strip(m.View().Content)
	for _, want := range []string{"fd_sp not configured", "Output ./downloads"} {
		if !strings.Contains(debugHome, want) {
			t.Errorf("debug English home view missing %q:\n%s", want, debugHome)
		}
	}

	m.Update(key(tea.KeyTab))
	queueView := ansi.Strip(m.View().Content)
	for _, want := range []string{"Download Queue · Site 0/2 · Source 0/2", "No download jobs"} {
		if !strings.Contains(queueView, want) {
			t.Errorf("English queue view missing %q:\n%s", want, queueView)
		}
	}
}
