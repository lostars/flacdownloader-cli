package ui

import (
	"context"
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

func TestStartupAlwaysOpensHomeSearchAndDisablesManualCredentialPrompt(t *testing.T) {
	for _, fdsp := range []string{"", grant(time.Now().Add(-time.Minute))} {
		cfg := config.Defaults()
		cfg.FDSP = fdsp
		m := New(t.Context(), nil, cfg, config.Paths{})
		if m.displayPage() != query || !m.isHomeQuery() || m.source != site.Qobuz || m.albumMode {
			t.Fatalf("startup should open unified home search on Qobuz Tracks: page=%d home=%v source=%v album=%v",
				m.displayPage(), m.isHomeQuery(), m.source, m.albumMode)
		}
		m.Update(key('u'))
		if m.displayPage() != query || string(m.input.value) != "u" {
			t.Fatal("u on home search should type into search box, not open a credential prompt")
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
	if m.displayPage() != query || m.queue.items[0].state() != needsGrant || !m.grantRejected {
		t.Fatal("credential failure should pause the job in the queue and keep focus")
	}
}

func TestAlbumSelectAll(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.loading = true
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
	m.loading = true
	m.Update(loaded{dest: albumTracks, album: site.Album{
		Tracks: []site.Track{{ID: "1", Title: "一"}, {ID: "2", Title: "二"}},
	}})
	m.Update(key(tea.KeyDown))
	m.Update(key(tea.KeySpace))
	if !m.selected[0] || m.selected[1] || !strings.Contains(ansi.Strip(m.View().Content), "[ ]") {
		t.Fatal("space did not deselect the current row")
	}
	m.Update(key(tea.KeyEnter))
	if m.page != formats || len(m.candidates) != 1 || m.candidates[0].ID != "1" {
		t.Fatal("unselected track was included in the download selection")
	}
	m.Update(key(tea.KeyEsc))
	m.Update(key(tea.KeyHome))
	m.Update(key(tea.KeySpace))
	if m.cursor != 1 {
		t.Fatalf("space should auto-advance cursor to next row, got %d", m.cursor)
	}
	m.Update(key(tea.KeyEnter))
	if m.page != albumTracks || len(m.candidates) != 0 || m.status == "" {
		t.Fatal("empty selection left the album page")
	}
	m.Update(key(tea.KeyHome))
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
	for _, hint := range []string{"Enter 搜索", "Ctrl+S 切换来源", "Ctrl+T 榜单", "Tab 队列"} {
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
	homeBody := strings.Join(lines, "\n")
	if !strings.Contains(homeBody, "╭") || !strings.Contains(homeBody, "Qobuz 曲目") || strings.Contains(homeBody, "TIDAL 专辑") {
		t.Fatalf("home view should show centered search box with only active target: %q", lines)
	}
}

func TestHomeShortcuts(t *testing.T) {
	m := testModel(t, config.Defaults())
	// Left/Right does not switch source on home; Ctrl+S opens 1-6 target picker.
	m.Update(key(tea.KeyRight))
	if m.source != site.Qobuz || m.albumMode {
		t.Fatalf("Right on home should not switch source, got source=%v album=%v", m.source, m.albumMode)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 's', Mod: tea.ModCtrl}))
	m.Update(key('5'))
	if m.source != site.Tidal || !m.albumMode || m.queryPick {
		t.Fatalf("Ctrl+S + 5 should switch to TIDAL Albums, got source=%v album=%v pick=%v", m.source, m.albumMode, m.queryPick)
	}
	// Typing + Esc clears input first, then Esc on empty home quits cleanly.
	m.Update(tea.KeyPressMsg(tea.Key{Text: "ab"}))
	m.Update(key(tea.KeyLeft))
	if m.input.at != 1 {
		t.Fatalf("Left with text should move cursor: at=%d", m.input.at)
	}
	m.Update(key(tea.KeyEsc))
	if len(m.input.value) != 0 || m.quitting {
		t.Fatalf("Esc with non-empty home input should clear input first: value=%q quitting=%v", string(m.input.value), m.quitting)
	}
	_, cmd := m.Update(key(tea.KeyEsc))
	if cmd == nil {
		t.Fatal("Esc on empty home did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Esc on empty home did not send a quit message")
	}
}

func TestExitShortcutsAndInputLetterQ(t *testing.T) {
	ctrlC := tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})
	for _, p := range []page{tracks, albums, albumTracks, formats, queuePage} {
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
	m.Update(tea.WindowSizeMsg{Width: 19, Height: 8})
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
	if m.displayPage() != query {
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

	// Switch home search source to "TIDAL 专辑" via Ctrl+S + 5.
	m.Update(tea.KeyPressMsg(tea.Key{Code: 's', Mod: tea.ModCtrl}))
	m.Update(key('5'))
	if m.page != query || m.source != site.Tidal || !m.albumMode {
		t.Fatalf("unexpected state after selecting TIDAL album: page=%d source=%s albumMode=%v", m.page, m.source, m.albumMode)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "TIDAL 专辑") {
		t.Fatalf("query view missing TIDAL 专辑 heading: %s", ansi.Strip(m.View().Content))
	}

	// Simulate loaded TIDAL album with pre-fetched formats and verify top display + zero extra requests on Enter.
	lossless := true
	m.loading = true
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
	for _, want := range []string{"Output ./downloads", "Qobuz Tracks", "Ctrl+S", "Charts", "Queue 0", "Tab Queue"} {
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

func TestYaziInteractionsFilterVisualAndHelp(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = albumTracks
	m.album = site.Album{
		ID: "alb1", Title: "Discovery",
		Tracks: []site.Track{
			{ID: "1", Title: "One More Time", Artist: "Daft Punk"},
			{ID: "2", Title: "Aerodynamic", Artist: "Daft Punk"},
			{ID: "3", Title: "Digital Love", Artist: "Daft Punk"},
			{ID: "4", Title: "Harder Better", Artist: "Daft Punk"},
		},
	}
	m.selected = map[int]bool{0: true, 1: true, 2: true, 3: true}

	// u clears all selections and shows a toast that expires on statusTick.
	m.Update(key('u'))
	if len(m.selected) != 0 || m.note == "" {
		t.Fatalf("u did not clear selection or show toast: sel=%v note=%q", m.selected, m.note)
	}
	m.Update(statusTick{now: m.toastUntil.Add(time.Millisecond)})
	if m.note != "" {
		t.Fatalf("toast did not auto-expire: %q", m.note)
	}

	// G jumps to last, gg jumps to first.
	m.Update(key('G'))
	if m.cursor != 3 {
		t.Fatalf("G cursor = %d, want 3", m.cursor)
	}
	m.Update(key('g'))
	m.Update(key('g'))
	if m.cursor != 0 {
		t.Fatalf("gg cursor = %d, want 0", m.cursor)
	}

	// v enters VISUAL mode, j extends range, v commits selection [0..1].
	m.Update(key('v'))
	m.Update(key('j'))
	if !m.visualMode || !m.selected[0] || !m.selected[1] || m.selected[2] {
		t.Fatalf("visual selection failed: mode=%v sel=%v", m.visualMode, m.selected)
	}
	m.Update(key('v'))
	if m.visualMode || !m.selected[0] || !m.selected[1] {
		t.Fatalf("visual commit failed: mode=%v sel=%v", m.visualMode, m.selected)
	}

	// / live local filter filters rows without network requests; Esc clears filter.
	m.Update(key('/'))
	m.Update(tea.KeyPressMsg(tea.Key{Text: "digital"}))
	m.Update(key(tea.KeyEnter))
	if m.filterActive || m.filterQuery != "digital" || m.visibleCount(albumTracks) != 1 || m.realIndex(albumTracks, 0) != 2 {
		t.Fatalf("filter failed: active=%v q=%q count=%d real=%d", m.filterActive, m.filterQuery, m.visibleCount(albumTracks), m.realIndex(albumTracks, 0))
	}
	m.Update(key(tea.KeyEsc))
	if m.filterQuery != "" || m.visibleCount(albumTracks) != 4 {
		t.Fatalf("Esc did not clear filter: q=%q count=%d", m.filterQuery, m.visibleCount(albumTracks))
	}

	// ? opens centered help overlay, Esc closes it.
	m.Update(key('?'))
	if !m.helpOpen || !strings.Contains(ansi.Strip(m.View().Content), "Ctrl+u / Ctrl+d") {
		t.Fatalf("help overlay not displayed: open=%v", m.helpOpen)
	}
	m.Update(key(tea.KeyEsc))
	if m.helpOpen {
		t.Fatal("Esc did not close help overlay")
	}

	// w toggles queue, h and Left arrow both close queue.
	m.Update(key('w'))
	if !m.queue.open {
		t.Fatal("w did not open queue")
	}
	m.Update(key(tea.KeyLeft))
	if m.queue.open {
		t.Fatal("Left arrow did not close queue")
	}

	// Left arrow navigates back from albums to home search.
	m.page = albums
	m.Update(key(tea.KeyLeft))
	if m.page != query {
		t.Fatalf("Left arrow on albums did not go back to query: page=%d", m.page)
	}

	// s jumps straight to query page prefilled with queryText.
	m.page = albumTracks
	m.queryText = "daft punk"
	m.Update(key('s'))
	if m.page != query || string(m.input.value) != "daft punk" {
		t.Fatalf("s did not jump to query with prefill: page=%d input=%q", m.page, string(m.input.value))
	}
}

func TestQueryPageCenteredSelectorHistoryAndIntent(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 34})
	m.page, m.source, m.albumMode = query, site.Qobuz, false

	// Centered query layout renders rounded search box without split divider.
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "╭") || !strings.Contains(view, "╰") || !strings.Contains(view, "Qobuz") {
		t.Fatalf("expected centered bordered query view: %s", view)
	}

	// Live URL intent recognizes cross-source TIDAL album URL in album mode.
	m.albumMode = true
	m.input = textInput{value: []rune("https://tidal.com/album/speak-now/35633893"), at: 42}
	intent, tone := m.queryIntent(string(m.input.value))
	if tone != toneOK || !strings.Contains(intent, "TIDAL") || !strings.Contains(intent, "35633893") {
		t.Fatalf("unexpected album URL intent: %q tone=%v", intent, tone)
	}
	badIntent, badTone := m.queryIntent("https://www.deezer.com/album/12345")
	if badTone != toneWarn || badIntent == "" {
		t.Fatalf("expected warning for unsupported album URL, got %q tone=%v", badIntent, badTone)
	}

	// Ctrl+S opens selectable source/target picker below box without moving the search box row.
	m.input = textInput{}
	boxRowBefore := -1
	for i, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if strings.Contains(line, "╭") {
			boxRowBefore = i
			break
		}
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 's', Mod: tea.ModCtrl}))
	if !m.queryPick || m.queryPickCursor != 3 {
		t.Fatalf("Ctrl+S should open target picker on Qobuz Albums (3): pick=%v cursor=%d", m.queryPick, m.queryPickCursor)
	}
	pickView := ansi.Strip(m.View().Content)
	boxRowAfter := -1
	for i, line := range strings.Split(pickView, "\n") {
		if strings.Contains(line, "╭") {
			boxRowAfter = i
			break
		}
	}
	if boxRowBefore < 0 || boxRowBefore != boxRowAfter {
		t.Fatalf("Ctrl+S shifted search box vertically: before=%d after=%d", boxRowBefore, boxRowAfter)
	}
	if !strings.Contains(pickView, "1") || !strings.Contains(pickView, "5") || !strings.Contains(pickView, "Deezer") {
		t.Fatalf("target picker missing numbered source choices: %s", pickView)
	}
	m.Update(key(tea.KeyEsc))
	if m.queryPick || m.page != query {
		t.Fatalf("Esc in picker should close picker and stay on query: pick=%v page=%d", m.queryPick, m.page)
	}

	// Direct 1-5 pick selects target immediately; arrow+Enter also selects.
	m.Update(tea.KeyPressMsg(tea.Key{Code: 's', Mod: tea.ModCtrl}))
	m.Update(key('5'))
	if m.queryPick || m.source != site.Tidal || !m.albumMode {
		t.Fatalf("pressing 5 did not select TIDAL Albums: pick=%v source=%v albumMode=%v", m.queryPick, m.source, m.albumMode)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 's', Mod: tea.ModCtrl}))
	m.Update(key(tea.KeyUp))
	m.Update(key(tea.KeyUp))
	m.Update(key(tea.KeyEnter))
	if m.queryPick || m.source != site.Deezer || m.albumMode {
		t.Fatalf("arrow+Enter did not select Deezer Tracks: pick=%v source=%v albumMode=%v", m.queryPick, m.source, m.albumMode)
	}

	// Down/Up visually traverses the recent search list below the box and restores draft.
	m.recordSearchHistory("daft punk")
	m.recordSearchHistory("radiohead")
	m.recordSearchHistory("daft punk")
	if len(m.searchHistory) != 2 || m.searchHistory[0] != "daft punk" || m.searchHistory[1] != "radiohead" {
		t.Fatalf("unexpected deduplicated search history: %v", m.searchHistory)
	}
	m.input = textInput{value: []rune("draft"), at: 5}
	m.Update(key(tea.KeyDown))
	if string(m.input.value) != "daft punk" || m.historyPos != 1 {
		t.Fatalf("first Down expected top history item, got %q pos=%d", string(m.input.value), m.historyPos)
	}
	m.Update(key(tea.KeyDown))
	if string(m.input.value) != "radiohead" || m.historyPos != 2 {
		t.Fatalf("second Down expected second history item, got %q pos=%d", string(m.input.value), m.historyPos)
	}
	m.Update(key(tea.KeyUp))
	if string(m.input.value) != "daft punk" || m.historyPos != 1 {
		t.Fatalf("Up from row 2 expected row 1, got %q pos=%d", string(m.input.value), m.historyPos)
	}
	m.Update(key(tea.KeyUp))
	if string(m.input.value) != "draft" || m.historyPos != 0 {
		t.Fatalf("Up from row 1 expected draft restored, got %q pos=%d", string(m.input.value), m.historyPos)
	}
	// When input is already prefilled with history[0], first Down skips straight to history[1].
	m.input = textInput{value: []rune("daft punk"), at: 9}
	m.Update(key(tea.KeyDown))
	if string(m.input.value) != "radiohead" || m.historyPos != 2 {
		t.Fatalf("Down with prefilled history[0] should jump to history[1], got %q pos=%d", string(m.input.value), m.historyPos)
	}
	// Inline loading stays on current page and shows progress in the bottom status bar; Esc cancels in place.
	m.load(query, func(context.Context) loaded { return loaded{} })
	if m.page != query || !m.loading {
		t.Fatalf("load should keep page=query with loading=true, got page=%d loading=%v", m.page, m.loading)
	}
	loadView := ansi.Strip(m.View().Content)
	if !strings.Contains(loadView, "╭") || (!strings.Contains(loadView, "Querying site…") && !strings.Contains(loadView, "正在查询站点…")) {
		t.Fatalf("expected query page to remain visible with loading in status bar: %s", loadView)
	}
	m.Update(key(tea.KeyEsc))
	if m.loading || m.page != query {
		t.Fatalf("Esc while loading should cancel load and remain on query: loading=%v page=%d", m.loading, m.page)
	}
}

func TestGlobalSearchShortcutReturnsCleanly(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 32})

	// From Top Charts (tracks with topMode=true and empty source), s opens query and Esc returns to tracks.
	// Note: Left/Right on search opened from a subpage (not home) must NOT switch source.
	m.page, m.topMode, m.source, m.cursor = tracks, true, "", 1
	m.tracks = []site.Track{{ID: "1", Title: "A"}, {ID: "2", Title: "B"}}
	m.Update(key('s'))
	if m.displayPage() != query || m.source != site.Qobuz || m.albumMode || m.isHomeQuery() {
		t.Fatalf("s from Top Charts expected non-home Qobuz Tracks query, got page=%d home=%v source=%v album=%v",
			m.displayPage(), m.isHomeQuery(), m.source, m.albumMode)
	}
	m.Update(key(tea.KeyRight))
	if m.source != site.Qobuz || m.albumMode {
		t.Fatalf("Right arrow should only switch source on home page, got source=%v album=%v", m.source, m.albumMode)
	}
	m.Update(key(tea.KeyEsc))
	if m.displayPage() != tracks || m.cursor != 1 {
		t.Fatalf("Esc did not return to Top Charts at cursor 1: page=%d cursor=%d", m.displayPage(), m.cursor)
	}

	// From formats, s opens query and Esc returns to formats.
	m.page, m.cursor = formats, 1
	m.formats = []site.Format{{ID: "flac", Label: "FLAC"}, {ID: "mp3", Label: "MP3"}}
	m.Update(key('s'))
	if m.displayPage() != query {
		t.Fatalf("s from formats did not open query: page=%d", m.displayPage())
	}
	m.Update(key(tea.KeyEsc))
	if m.displayPage() != formats || m.cursor != 1 {
		t.Fatalf("Esc did not return to formats(1): page=%d cursor=%d", m.displayPage(), m.cursor)
	}

	// From queuePage (not confirming), s closes queue overlay and opens query; Esc returns to queuePage.
	m.page, m.queue.open = albumTracks, true
	m.Update(key('s'))
	if m.displayPage() != query || m.queue.open {
		t.Fatalf("s from queue did not open query: page=%d queueOpen=%v", m.displayPage(), m.queue.open)
	}
	m.Update(key(tea.KeyEsc))
	if m.displayPage() != queuePage || !m.queue.open || m.page != albumTracks {
		t.Fatalf("Esc did not return to queue overlay: display=%d queueOpen=%v page=%d", m.displayPage(), m.queue.open, m.page)
	}

	// Inside queue conflict confirmation, s still skips the file instead of opening global search.
	reply := make(chan bool, 1)
	m.queue.items = []queueItem{{
		title:  "Song",
		tracks: []queueTrack{{state: downloading, conflictPath: "/tmp/song.flac", reply: reply}},
	}}
	m.queue.confirming = true
	m.queue.confirmTrack = 0
	m.Update(key('s'))
	if m.displayPage() != queuePage || m.queue.confirming {
		t.Fatalf("s during conflict confirmation should resolve Skip and stay in queue: display=%d confirming=%v", m.displayPage(), m.queue.confirming)
	}
	if overwrite := <-reply; overwrite {
		t.Fatal("s during conflict confirmation sent overwrite=true, want false (skip)")
	}
}

func TestDiscretePaginationCachesPagesAndSizesToViewport(t *testing.T) {
	m := testModel(t, config.Defaults())

	// desiredPageSize scales with terminal height and clamps to [10, 50].
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 46})
	if got := m.desiredPageSize(); got != 40 {
		t.Fatalf("desiredPageSize(46) = %d, want 40", got)
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 70})
	if got := m.desiredPageSize(); got != 50 {
		t.Fatalf("desiredPageSize(70) = %d, want 50 (capped)", got)
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	if got := m.desiredPageSize(); got != 18 {
		t.Fatalf("desiredPageSize(24) = %d, want 18", got)
	}

	// Page 1 arrives.
	m.loading = true
	m.requestID = 1
	m.Update(loaded{
		id:      1,
		dest:    albums,
		albums:  []site.Album{{ID: "a1", Title: "Page1-A"}, {ID: "a2", Title: "Page1-B"}},
		more:    true,
		advance: 2,
	})
	if len(m.albums) != 2 || m.resultPageIdx != 0 || !m.hasNextPage() || m.hasPrevPage() {
		t.Fatalf("unexpected page 1 state: len=%d idx=%d next=%v prev=%v", len(m.albums), m.resultPageIdx, m.hasNextPage(), m.hasPrevPage())
	}
	v1 := ansi.Strip(m.View().Content)
	if !strings.Contains(v1, "Page1-A") || (!strings.Contains(v1, "P1 · 1/2+") && !strings.Contains(v1, "第1页 · 1/2+")) {
		t.Fatalf("page 1 view missing page indicator: %s", v1)
	}

	// Page 2 replaces current view instead of appending onto Page 1.
	m.loading = true
	m.requestID = 2
	m.Update(loaded{
		id:         2,
		dest:       albums,
		appendPage: true,
		albums:     []site.Album{{ID: "b1", Title: "Page2-A"}, {ID: "b2", Title: "Page2-B"}},
		more:       false,
		advance:    2,
	})
	if len(m.albums) != 2 || m.albums[0].ID != "b1" || m.resultPageIdx != 1 || m.hasNextPage() || !m.hasPrevPage() {
		t.Fatalf("page 2 should replace page 1 discretely: len=%d first=%q idx=%d next=%v prev=%v",
			len(m.albums), m.albums[0].ID, m.resultPageIdx, m.hasNextPage(), m.hasPrevPage())
	}

	// p / [ flips back to cached Page 1 immediately without triggering network load.
	_, prevCmd := m.Update(key('p'))
	if m.loading || m.resultPageIdx != 0 || len(m.albums) != 2 || m.albums[0].ID != "a1" {
		t.Fatalf("p did not flip back to cached page 1: loading=%v idx=%d first=%q cmd=%v",
			m.loading, m.resultPageIdx, m.albums[0].ID, prevCmd)
	}

	// ] / n flips forward to cached Page 2 immediately without triggering network load.
	_, nextCmd := m.Update(key(']'))
	if m.loading || m.resultPageIdx != 1 || len(m.albums) != 2 || m.albums[0].ID != "b1" {
		t.Fatalf("] did not flip forward to cached page 2: loading=%v idx=%d first=%q cmd=%v",
			m.loading, m.resultPageIdx, m.albums[0].ID, nextCmd)
	}
}

func TestTopChartsRegionAndSourceSwitching(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 32})

	// Ctrl+T from home triggers loading Top Charts.
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 't', Mod: tea.ModCtrl}))
	if !m.loading || cmd == nil {
		t.Fatalf("Ctrl+T did not start loading top charts: loading=%v cmd=%v", m.loading, cmd)
	}

	charts := site.TopCharts{
		Regions:  []site.TopRegion{{ISO: "us", Name: "United States"}, {ISO: "fr", Name: "France"}},
		MyRegion: "United States",
		ByRegion: map[string][]site.Track{
			"global":        {{ID: "g1", Source: site.Qobuz, Title: "Global Track", Artist: "G"}},
			"United States": {{ID: "u1", Source: site.Deezer, Title: "US Track", Artist: "U"}},
			"France":        {{ID: "f1", Source: site.Qobuz, Title: "FR Track", Artist: "F"}},
		},
		BySource: map[site.Source][]site.Track{
			site.Qobuz: {{ID: "q1", Source: site.Qobuz, Title: "Qobuz Top", Artist: "Q"}},
			site.Tidal: {{ID: "t1", Source: site.Tidal, Title: "Tidal Top", Artist: "T"}},
		},
	}
	m.Update(loaded{id: m.requestID, dest: tracks, topCharts: &charts})
	if m.page != tracks || !m.topMode || len(m.tracks) != 1 || m.tracks[0].Title != "US Track" {
		t.Fatalf("expected default US chart track, got page=%d topMode=%v tracks=%+v", m.page, m.topMode, m.tracks)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "美国") && !strings.Contains(view, "United States") {
		t.Fatalf("top charts view missing region strip: %s", view)
	}
	if !strings.Contains(view, "Qobuz") || !strings.Contains(view, "TIDAL") {
		t.Fatalf("top charts view missing source tabs: %s", view)
	}

	// Direct number key 4 switches straight to Qobuz source chart with zero network load.
	m.Update(key('4'))
	if m.loading || len(m.tracks) != 1 || m.tracks[0].Title != "Qobuz Top" {
		t.Fatalf("key 4 did not switch to Qobuz chart: loading=%v tracks=%+v", m.loading, m.tracks)
	}
	// n / ] advances to TIDAL source chart.
	m.Update(key('n'))
	if len(m.tracks) != 1 || m.tracks[0].Title != "Tidal Top" {
		t.Fatalf("n did not advance to Tidal chart: tracks=%+v", m.tracks)
	}
	// Narrow width wraps region items cleanly across multiple lines without ellipsis truncation.
	barLines := m.topChartBar(26)
	joinedBar := ansi.Strip(strings.Join(barLines, "\n"))
	if strings.Contains(joinedBar, "…") {
		t.Fatalf("topChartBar should wrap instead of truncating with ellipsis: %q", joinedBar)
	}
	if (!strings.Contains(joinedBar, "法国") && !strings.Contains(joinedBar, "France")) || !strings.Contains(joinedBar, "TIDAL") {
		t.Fatalf("wrapped topChartBar lost region/source tabs: %q", joinedBar)
	}
	for _, bl := range barLines {
		if ansi.StringWidth(bl) > 26 {
			t.Fatalf("wrapped topChartBar line wider than 26: %q", ansi.Strip(bl))
		}
	}

	// Esc returns to unified home search page.
	m.Update(key(tea.KeyEsc))
	if m.page != query || m.topMode || !m.isHomeQuery() {
		t.Fatalf("Esc from Top Charts did not return to home search: page=%d topMode=%v home=%v", m.page, m.topMode, m.isHomeQuery())
	}
}
