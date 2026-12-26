package ui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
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
	return New(t.Context(), site.NewWithDownloadLimit(nil, 0, c.DownloadConcurrency), c, paths)
}

func key(code rune) tea.KeyPressMsg {
	text := ""
	if code > 31 && code != 0x7f && code < 0xe000 {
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
	m.queue.sched.Jobs = []queueItem{{Title: "曲目", OutputDir: m.cfg.OutputDir, Tracks: []queueTrack{{Task: task, State: downloading}}}}
	m.queue.sched.RunID = 1
	m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 0}: {ID: 1, Grant: m.cfg.FDSP}}
	m.handleWorker(workerEvent{RunID: 1, Err: site.ErrCredential})
	if m.displayPage() != query || m.queue.sched.Jobs[0].State() != needsGrant || !m.queue.sched.GrantRejected {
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
	if m.page != albumTracks || !m.formatOpen || len(m.candidates) != 2 || !m.formatFromAlbum {
		t.Fatal("album selection did not open quality modal")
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
	if !m.selected[0] || m.selected[1] || !strings.Contains(ansi.Strip(m.View().Content), "·") || !strings.Contains(ansi.Strip(m.View().Content), "✓") {
		t.Fatal("space did not deselect the current row")
	}
	m.Update(key(tea.KeyEnter))
	if m.page != albumTracks || !m.formatOpen || len(m.candidates) != 1 || m.candidates[0].ID != "1" {
		t.Fatal("unselected track was included in the download selection")
	}
	m.Update(key(tea.KeyEsc))
	if m.formatOpen || m.page != albumTracks {
		t.Fatal("Esc did not close quality modal")
	}
	m.Update(key(tea.KeyHome))
	m.Update(key(tea.KeySpace))
	if m.cursor != 1 {
		t.Fatalf("space should auto-advance cursor to next row, got %d", m.cursor)
	}
	m.Update(key(tea.KeyEnter))
	if m.page != albumTracks || m.formatOpen || len(m.candidates) != 0 || m.status == "" {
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
	if !strings.Contains(header, "下载目录") || !strings.Contains(header, "fd_sp ") || !strings.Contains(header, "(余98)") || strings.Contains(header, "fd_sp 有效至") {
		t.Fatalf("default header should show compact fd_sp status and output dir, got: %q", lines[:2])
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
	if !strings.Contains(homeBody, "╭") || !strings.Contains(homeBody, "╰") || !strings.Contains(homeBody, "Qobuz 曲目") || strings.Contains(homeBody, "TIDAL 专辑") {
		t.Fatalf("home view should show unified search modal with only active target: %q", lines)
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
	for _, p := range []page{tracks, albums, albumTracks, queuePage} {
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
	// q and Ctrl+C also exit when quality modal is open over any page (including query).
	for _, shortcut := range []tea.KeyPressMsg{key('q'), ctrlC} {
		m := testModel(t, config.Defaults())
		m.page = query
		m.openFormatModal([]site.Track{{ID: "1", Title: "A"}}, []site.Format{{ID: "flac", Label: "FLAC"}}, false)
		_, cmd := m.Update(shortcut)
		if !m.quitting || cmd == nil {
			t.Fatalf("%s did not exit from quality modal", shortcut)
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
	for line := range strings.SplitSeq(m.View().Content, "\n") {
		if ansi.StringWidth(line) > 19 {
			t.Fatalf("line too wide: %q", line)
		}
	}
	m.queue.sched.Jobs = []queueItem{{Tracks: []queueTrack{{State: downloading}}}}
	m.queue.sched.RunID = 1
	m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 0}: {ID: 1, Events: make(chan workerEvent, 1)}}
	answer := make(chan bool, 1)
	m.Update(workerEvent{RunID: 1, Path: "/path/曲.flac", Reply: answer})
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
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"search":true,"download":true}`))}, nil
		case "/api/tidal/formats":
			formatRequests++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"formats":[{"id":"LOSSLESS","label":"FLAC CD"}]}`))}, nil
		default:
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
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
	if m.page != albumTracks || !m.formatOpen || formatRequests != 0 || len(m.formats) != 1 || m.formats[0].ID != "LOSSLESS" || len(m.candidates) != 2 {
		t.Fatalf("TIDAL album Enter did not reuse cached formats: page=%d open=%v requests=%d formats=%+v candidates=%d", m.page, m.formatOpen, formatRequests, m.formats, len(m.candidates))
	}
	formatView := ansi.Strip(m.View().Content)
	if !strings.Contains(formatView, "╭") || !strings.Contains(formatView, "╰") || !strings.Contains(formatView, "FLAC CD") {
		t.Fatalf("quality modal should render unified modal box with options: %s", formatView)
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
	m := New(t.Context(), site.NewWithDownloadLimit(nil, 0, cfg.DownloadConcurrency), cfg, paths)

	home := ansi.Strip(m.View().Content)
	for _, want := range []string{"fd_sp unset", "Output ./downloads", "Qobuz Tracks", "Ctrl+S", "Charts", "Queue 0", "Tab Queue"} {
		if !strings.Contains(home, want) {
			t.Errorf("English home view missing %q:\n%s", want, home)
		}
	}
	// When bypass server is configured, normal header hides fd_sp expiry status.
	m.cfg.CFBypassForScrapingServer = "http://127.0.0.1:8000"
	m.bodyCache = nil
	bypassHome := ansi.Strip(m.View().Content)
	if strings.Contains(bypassHome, "fd_sp") {
		t.Errorf("normal header should hide fd_sp when bypass server is configured:\n%s", bypassHome)
	}
	m.cfg.CFBypassForScrapingServer = ""
	m.bodyCache = nil
	m.SetDebug(true)
	debugHome := ansi.Strip(m.View().Content)
	for _, want := range []string{"fd_sp not configured", "Output ./downloads"} {
		if !strings.Contains(debugHome, want) {
			t.Errorf("debug English home view missing %q:\n%s", want, debugHome)
		}
	}

	m.Update(key(tea.KeyTab))
	queueView := ansi.Strip(m.View().Content)
	for _, want := range []string{"Download Queue · Active 0/2", "No download jobs"} {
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

	// w is removed; Tab toggles queue, h and Left arrow do not close queue, Esc closes queue.
	m.Update(key('w'))
	if m.queue.open {
		t.Fatal("w should no longer open queue")
	}
	m.Update(key(tea.KeyTab))
	if !m.queue.open {
		t.Fatal("Tab did not open queue")
	}
	m.Update(key('h'))
	m.Update(key(tea.KeyLeft))
	if !m.queue.open {
		t.Fatal("h and Left arrow should not close queue")
	}
	m.Update(key(tea.KeyEsc))
	if m.queue.open {
		t.Fatal("Esc did not close queue")
	}

	// h / l / Left / Right no longer navigate back or enter on albums; Esc goes back.
	m.page = albums
	m.albums = []site.Album{{ID: "a1", Title: "Album 1"}}
	m.Update(key('h'))
	m.Update(key(tea.KeyLeft))
	m.Update(key('l'))
	if m.page != albums {
		t.Fatalf("h / Left / l should not leave albums: page=%d", m.page)
	}
	m.Update(key(tea.KeyEsc))
	if m.page != query {
		t.Fatalf("Esc on albums did not go back to query: page=%d", m.page)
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

	// Centered query layout renders unified modal box without split divider.
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "╭") || !strings.Contains(view, "╰") || !strings.Contains(view, "Qobuz") {
		t.Fatalf("expected centered unified query modal: %s", view)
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

	// Ctrl+S opens selectable source/target picker inside modal without moving the top border row.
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
	// Inline loading stays on current page and shows spinner + LOADING / 加载中 in the bottom-left pill; Esc cancels in place.
	m.load(func(context.Context) loaded { return loaded{} })
	if m.page != query || !m.loading {
		t.Fatalf("load should keep page=query with loading=true, got page=%d loading=%v", m.page, m.loading)
	}
	loadView := ansi.Strip(m.View().Content)
	if !strings.Contains(loadView, "╭") || !strings.Contains(loadView, spinnerFrames[0]+" 加载中") || strings.Contains(loadView, "正在查询站点") {
		t.Fatalf("expected query modal to remain visible with spinner loading pill in status bar: %s", loadView)
	}
	prevLang := i18n.Current()
	i18n.Set(i18n.EN)
	enLoadView := ansi.Strip(m.View().Content)
	i18n.Set(prevLang)
	if !strings.Contains(enLoadView, spinnerFrames[0]+" LOADING") || strings.Contains(enLoadView, "Querying site") {
		t.Fatalf("expected spinner LOADING pill in English locale: %s", enLoadView)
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

	// From quality modal, s closes modal and opens query; Esc returns to underlying page.
	m.page, m.cursor = tracks, 1
	m.openFormatModal([]site.Track{{ID: "2", Title: "B"}}, []site.Format{{ID: "flac", Label: "FLAC"}, {ID: "mp3", Label: "MP3"}}, false)
	m.Update(key('s'))
	if m.displayPage() != query || m.formatOpen {
		t.Fatalf("s from quality modal did not open query: page=%d formatOpen=%v", m.displayPage(), m.formatOpen)
	}
	m.Update(key(tea.KeyEsc))
	if m.displayPage() != tracks || m.cursor != 1 {
		t.Fatalf("Esc did not return to tracks(1): page=%d cursor=%d", m.displayPage(), m.cursor)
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
	m.queue.sched.Jobs = []queueItem{{
		Title:  "Song",
		Tracks: []queueTrack{{State: downloading, ConflictPath: "/tmp/song.flac", Reply: reply}},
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

	// p / n no longer flip pages.
	m.Update(key('p'))
	if m.resultPageIdx != 1 {
		t.Fatalf("p should no longer flip pages, got idx=%d", m.resultPageIdx)
	}
	// Left arrow flips back to cached Page 1 immediately without triggering network load.
	_, prevCmd := m.Update(key(tea.KeyLeft))
	if m.loading || m.resultPageIdx != 0 || len(m.albums) != 2 || m.albums[0].ID != "a1" {
		t.Fatalf("Left did not flip back to cached page 1: loading=%v idx=%d first=%q cmd=%v",
			m.loading, m.resultPageIdx, m.albums[0].ID, prevCmd)
	}

	// n no longer flips forward; Right arrow flips forward to cached Page 2 immediately.
	m.Update(key('n'))
	if m.resultPageIdx != 0 {
		t.Fatalf("n should no longer flip pages, got idx=%d", m.resultPageIdx)
	}
	_, nextCmd := m.Update(key(tea.KeyRight))
	if m.loading || m.resultPageIdx != 1 || len(m.albums) != 2 || m.albums[0].ID != "b1" {
		t.Fatalf("Right did not flip forward to cached page 2: loading=%v idx=%d first=%q cmd=%v",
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
	// Right / Left arrows switch top chart region/source; p/n do nothing.
	m.Update(key('n'))
	if len(m.tracks) != 1 || m.tracks[0].Title != "Qobuz Top" {
		t.Fatalf("n should no longer switch top charts: tracks=%+v", m.tracks)
	}
	m.Update(key(tea.KeyRight))
	if len(m.tracks) != 1 || m.tracks[0].Title != "Tidal Top" {
		t.Fatalf("Right arrow did not advance to Tidal chart: tracks=%+v", m.tracks)
	}
	m.Update(key(tea.KeyLeft))
	if len(m.tracks) != 1 || m.tracks[0].Title != "Qobuz Top" {
		t.Fatalf("Left arrow did not step back to Qobuz chart: tracks=%+v", m.tracks)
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

func TestQualityModalOverlayAndQuickSelect(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 1
	m := testModel(t, cfg)
	// Keep download slot occupied so quick-select enqueues cleanly without spawning a background transfer.
	m.queue = downloadQueue{
		sched: download.Scheduler{
			Runs: map[trackKey]downloadRun{
				{Job: 0, Track: 0}: {ID: 1, Cancel: func() {}},
			},
			RunID: 1,
			Jobs:  []queueItem{{Title: "busy", Tracks: []queueTrack{{State: downloading}}}},
		},
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 28})
	m.page = tracks
	m.cursor = 1
	m.tracks = []site.Track{
		{ID: "1", Source: site.Qobuz, Title: "Track One", Artist: "Artist A"},
		{ID: "2", Source: site.Qobuz, Title: "Track Two", Artist: "Artist B"},
	}

	m.loading = true
	m.requestID = 1
	m.Update(loaded{
		id:          1,
		openFormats: true,
		tracks:      []site.Track{m.tracks[1]},
		formats: []site.Format{
			{ID: "27", Label: "FLAC 24-bit / 96 kHz"},
			{ID: "6", Label: "FLAC 16-bit / 44.1 kHz"},
			{ID: "5", Label: "MP3 320 kbps"},
		},
	})
	if !m.formatOpen || m.page != tracks || m.cursor != 1 || m.formatCursor != 0 {
		t.Fatalf("expected format modal over tracks(1): open=%v page=%d cursor=%d fcur=%d",
			m.formatOpen, m.page, m.cursor, m.formatCursor)
	}

	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "╭") || !strings.Contains(view, "╰") || !strings.Contains(view, "选择音质") ||
		!strings.Contains(view, "FLAC 24-bit / 96 kHz") || !strings.Contains(view, "Track One") {
		t.Fatalf("expected unified quality modal overlaid on tracks view:\n%s", view)
	}

	// ? help modal also overlays on top of the current view instead of clearing it.
	m.Update(key('?'))
	helpView := ansi.Strip(m.View().Content)
	if !m.helpOpen || !strings.Contains(helpView, "╭") || !strings.Contains(helpView, "Track One") {
		t.Fatalf("expected help modal overlaid on tracks view:\n%s", helpView)
	}
	m.Update(key(tea.KeyEsc))

	// s jumps straight to standalone search page (not overlaid on the tracks list), and Esc returns.
	m.closeFormatModal()
	m.Update(key('s'))
	searchPage := ansi.Strip(m.View().Content)
	if m.displayPage() != query || !strings.Contains(searchPage, "╭") || strings.Contains(searchPage, "Track One") {
		t.Fatalf("expected s to jump directly to standalone search page:\n%s", searchPage)
	}
	m.Update(key(tea.KeyEsc))
	m.openFormatModal([]site.Track{m.tracks[1]}, []site.Format{
		{ID: "27", Label: "FLAC 24-bit / 96 kHz"},
		{ID: "6", Label: "FLAC 16-bit / 44.1 kHz"},
		{ID: "5", Label: "MP3 320 kbps"},
	}, false)

	// j/k moves modal cursor without touching underlying tracks cursor; l/h/Left/Right do not dismiss or confirm.
	m.Update(key('j'))
	m.Update(key('l'))
	m.Update(key('h'))
	m.Update(key(tea.KeyLeft))
	m.Update(key(tea.KeyRight))
	if !m.formatOpen || m.cursor != 1 || m.formatCursor != 1 || len(m.queue.sched.Jobs) != 1 {
		t.Fatalf("modal navigation or ignored keys misbehaved: open=%v cursor=%d fcur=%d jobs=%d",
			m.formatOpen, m.cursor, m.formatCursor, len(m.queue.sched.Jobs))
	}

	// Numeric quick-select 3 enqueues MP3 320 at top (newest first) and closes modal.
	m.Update(key('3'))
	if m.formatOpen || m.page != tracks || m.cursor != 1 || len(m.queue.sched.Jobs) != 2 || m.queue.sched.Jobs[0].Tracks[0].Task.Format.ID != "5" {
		t.Fatalf("quick-select 3 failed: open=%v page=%d cursor=%d jobs=%+v", m.formatOpen, m.page, m.cursor, m.queue.sched.Jobs)
	}

	// Narrow screen renders modal cleanly without overflowing terminal width.
	m.Update(tea.WindowSizeMsg{Width: 19, Height: 8})
	m.openFormatModal([]site.Track{m.tracks[0]}, []site.Format{{ID: "6", Label: "FLAC CD"}}, false)
	narrow := ansi.Strip(m.View().Content)
	for i, line := range strings.Split(narrow, "\n") {
		if w := ansi.StringWidth(line); w > 19 {
			t.Fatalf("narrow modal line %d wider than 19 (%d): %q", i, w, line)
		}
	}
}

func TestDeezerQualityModalOpensImmediately(t *testing.T) {
	for _, topMode := range []bool{false, true} {
		m := testModel(t, config.Defaults())
		m.page = tracks
		m.topMode = topMode
		m.tracks = []site.Track{{
			ID:     "2602481572",
			Source: site.Deezer,
			URL:    "https://www.deezer.com/track/2602481572",
			Title:  "Silence",
			Artist: "Jay Chou",
		}}
		_, cmd := m.Update(key(tea.KeyEnter))
		if m.loading || !m.formatOpen || len(m.formats) != 3 || m.formats[0].ID != "flac" {
			t.Fatalf("Deezer topMode=%v should open quality modal immediately without loading: loading=%v open=%v formats=%+v cmd=%v",
				topMode, m.loading, m.formatOpen, m.formats, cmd)
		}
	}
}

func TestNarrowDetailPageShortcut(t *testing.T) {
	m := testModel(t, config.Defaults())
	// Wide screen (split pane visible): i is ignored.
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.page = tracks
	m.cursor = 1
	m.tracks = []site.Track{
		{ID: "1", Source: site.Qobuz, Title: "First", Artist: "A", Album: "Alb1", Label: "Label1"},
		{ID: "2", Source: site.Qobuz, Title: "Nocturne", Artist: "Jay Chou", Album: "Chopin", Label: "JVR", ISRC: "TWK970500903", Cover: "https://covers.example/chopin.jpg"},
	}
	m.Update(key('i'))
	if m.page != tracks {
		t.Fatalf("i should do nothing when split pane is visible, got page=%d", m.page)
	}

	// Narrow screen (split pane hidden): i opens dedicated detail page (not popup) with metadata & cover fetch.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.layout().split {
		t.Fatal("expected narrow 80x24 layout to collapse split pane")
	}
	m.Update(key('i'))
	if m.page != detailPage || m.detailBack != tracks || m.cursor != 1 {
		t.Fatalf("i on narrow tracks did not open detailPage: page=%d back=%d cursor=%d", m.page, m.detailBack, m.cursor)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, i18n.T("Track Details", "曲目详情")) || !strings.Contains(view, "Nocturne") || !strings.Contains(view, "TWK970500903") || strings.Contains(view, "╭") {
		t.Fatalf("detailPage should render full-page metadata without popup box:\n%s", view)
	}
	// j/k on detailPage must not corrupt underlying cursor.
	m.Update(key('j'))
	m.Update(key('k'))
	if m.cursor != 1 {
		t.Fatalf("j/k on detailPage altered underlying cursor: %d", m.cursor)
	}
	// Pressing i returns to tracks at the exact same cursor.
	m.Update(key('i'))
	if m.page != tracks || m.cursor != 1 {
		t.Fatalf("second i did not return to tracks(1): page=%d cursor=%d", m.page, m.cursor)
	}
	// Esc from detailPage returns to filtered list without clearing filterQuery.
	m.filterQuery = "nocturne"
	m.cursor = 0
	m.Update(key('i'))
	if m.page != detailPage {
		t.Fatalf("i on filtered tracks did not open detailPage: page=%d", m.page)
	}
	m.Update(key(tea.KeyEsc))
	if m.page != tracks || m.filterQuery != "nocturne" || m.cursor != 0 {
		t.Fatalf("esc from detailPage should preserve filter: page=%d filter=%q cursor=%d", m.page, m.filterQuery, m.cursor)
	}
	m.clearFilter()

	// Also works on albums and auto-exits when resized wide.
	m.page = albums
	m.cursor = 0
	m.albums = []site.Album{{ID: "a1", Source: site.Qobuz, Title: "Discovery", Artist: "Daft Punk", UPC: "724384960629"}}
	m.Update(key('i'))
	albView := ansi.Strip(m.View().Content)
	if m.page != detailPage || !strings.Contains(albView, i18n.T("Album Details", "专辑详情")) || !strings.Contains(albView, "724384960629") {
		t.Fatalf("albums detailPage missing metadata: page=%d\n%s", m.page, albView)
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	if m.page != albums {
		t.Fatalf("resizing to wide should auto-return from detailPage to albums, got page=%d", m.page)
	}

	// Also works on albumTracks.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.page = albumTracks
	m.album = site.Album{
		ID: "a1", Source: site.Qobuz, Title: "Discovery", Artist: "Daft Punk",
		Tracks: []site.Track{{ID: "t1", Source: site.Qobuz, Title: "One More Time", Artist: "Daft Punk", ISRC: "GBDUW0000053"}},
	}
	m.cursor = 0
	m.Update(key('i'))
	atView := ansi.Strip(m.View().Content)
	if m.page != detailPage || !strings.Contains(atView, "One More Time") || !strings.Contains(atView, "GBDUW0000053") {
		t.Fatalf("albumTracks detailPage missing metadata: page=%d\n%s", m.page, atView)
	}
	m.Update(key(tea.KeyEsc))
	if m.page != albumTracks {
		t.Fatalf("esc from albumTracks detailPage did not return: page=%d", m.page)
	}

	// Does not trigger on queuePage.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.queue.open = true
	m.queue.sched.Jobs = []queueItem{{Title: "Job 1", Tracks: []queueTrack{{State: completed}}}}
	m.Update(key('i'))
	if m.displayPage() != queuePage || m.page == detailPage {
		t.Fatalf("i should not open detailPage on queue: display=%d page=%d", m.displayPage(), m.page)
	}
}

func TestStartupCheckBypassAndFDSP(t *testing.T) {
	t.Run("bypass reachable stays silent and skips site requests", func(t *testing.T) {
		var hitPath string
		client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
			hitPath = r.Method + " " + r.URL.String()
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"ok"}`))}, nil
		})}, 0)
		cfg := config.Defaults()
		cfg.CFBypassForScrapingServer = "http://127.0.0.1:8000"
		cfg.CFBypassForScrapingServerToken = "tok"
		m := testModel(t, cfg)
		m.client = client

		msg := m.startupCheck()()
		if hitPath != "GET http://127.0.0.1:8000/health" {
			t.Fatalf("probe = %q, want GET http://127.0.0.1:8000/health", hitPath)
		}
		if msg != nil {
			t.Fatalf("expected nil msg when bypass is reachable, got %#v", msg)
		}
		if m.status != "" || m.note != "" {
			t.Fatalf("expected silent state, got status=%q note=%q", m.status, m.note)
		}
	})

	t.Run("bypass unreachable shows warning status", func(t *testing.T) {
		client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		})}, 0)
		cfg := config.Defaults()
		cfg.CFBypassForScrapingServer = "http://127.0.0.1:8000"
		m := testModel(t, cfg)
		m.client = client

		m.Update(m.startupCheck()())
		if m.note != "" || !strings.Contains(m.status, i18n.T("Bypass check failed", "Bypass 检查失败")) {
			t.Fatalf("expected warning status, got status=%q note=%q", m.status, m.note)
		}
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, i18n.T("Bypass check failed", "Bypass 检查失败")) {
			t.Fatalf("expected warning in view:\n%s", view)
		}
	})

	t.Run("fd_sp checks legality and expiry locally without network requests", func(t *testing.T) {
		netCalled := false
		client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
			netCalled = true
			return nil, fmt.Errorf("unexpected network request %s", r.URL)
		})}, 0)

		cases := []struct {
			name   string
			fdsp   string
			wantOK bool
			en, zh string
		}{
			{name: "empty", fdsp: "", wantOK: false, en: "fd_sp is not configured", zh: "未配置 fd_sp"},
			{name: "invalid format", fdsp: "not-a-valid-token", wantOK: false, en: "fd_sp format is invalid", zh: "fd_sp 格式无效"},
			{name: "expired", fdsp: grant(time.Now().Add(-time.Minute)), wantOK: false, en: "fd_sp has expired", zh: "fd_sp 已过期"},
			{name: "valid", fdsp: grant(time.Now().Add(time.Hour)), wantOK: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := config.Defaults()
				cfg.FDSP = tc.fdsp
				m := testModel(t, cfg)
				m.client = client

				msg := m.startupCheck()()
				if tc.wantOK {
					if msg != nil || m.status != "" || m.note != "" {
						t.Fatalf("valid fd_sp should stay silent, got msg=%#v status=%q note=%q", msg, m.status, m.note)
					}
					return
				}
				wantSub := i18n.T(tc.en, tc.zh)
				m.Update(msg)
				if m.note != "" || !strings.Contains(m.status, wantSub) {
					t.Fatalf("want warning status containing %q, got status=%q note=%q", wantSub, m.status, m.note)
				}
			})
		}
		if netCalled {
			t.Fatal("fd_sp startup check must not make any network request")
		}
	})
}

func TestPreferPolicyHeaderAndQuickDownload(t *testing.T) {
	cfg := config.Defaults()
	cfg.PreferPolicy = "mp3_320"
	cfg.DownloadConcurrency = 1
	m := testModel(t, cfg)
	// Occupy download slot so enqueue does not spawn background file workers into TempDir.
	m.queue.sched.Runs = map[trackKey]downloadRun{
		{Job: 99, Track: 0}: {ID: 1, Events: make(chan workerEvent)},
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 28})

	headerView := ansi.Strip(m.View().Content)
	if !strings.Contains(headerView, i18n.T("Prefer MP3 320", "偏好 MP3 320")) {
		t.Fatalf("expected prefer_policy badge in top-right header:\n%s", headerView)
	}

	m.page = tracks
	m.tracks = []site.Track{{
		ID: "2602481572", Source: site.Deezer, URL: "https://www.deezer.com/track/2602481572",
		Title: "Silence", Artist: "Jay Chou",
	}}
	// d (and Shift+Enter) enqueues directly using prefer_policy without opening quality modal.
	m.Update(key('d'))
	if m.formatOpen {
		t.Fatal("d with prefer_policy should not open quality modal")
	}
	if len(m.queue.sched.Jobs) != 1 || m.queue.sched.Jobs[0].Tracks[0].Task.Format.ID != "mp3_320" {
		t.Fatalf("expected mp3_320 queued directly, got %+v", m.queue.sched.Jobs)
	}
	// Shift+Enter also works (newest job prepended at index 0).
	m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter, Mod: tea.ModShift}))
	if m.formatOpen || len(m.queue.sched.Jobs) != 2 || m.queue.sched.Jobs[0].Tracks[0].Task.Format.ID != "mp3_320" {
		t.Fatalf("expected Shift+Enter to enqueue directly, formatOpen=%v len=%d", m.formatOpen, len(m.queue.sched.Jobs))
	}
	// Regular Enter still opens quality modal.
	m.Update(key(tea.KeyEnter))
	if !m.formatOpen {
		t.Fatal("Enter should still open quality selection modal")
	}
}

func TestConflictApplyAllScopedToCurrentJob(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.queue.open = true
	reply0 := make(chan bool, 1)
	reply1 := make(chan bool, 1)
	replyOtherJob := make(chan bool, 1)
	m.queue.sched.Jobs = []queueItem{
		{
			Title: "Album A",
			Tracks: []queueTrack{
				{State: downloading, ConflictPath: "01.flac", Reply: reply0},
				{State: downloading, ConflictPath: "02.flac", Reply: reply1},
				{State: downloading},
			},
		},
		{
			Title: "Album B",
			Tracks: []queueTrack{
				{State: downloading, ConflictPath: "01.flac", Reply: replyOtherJob},
			},
		},
	}
	m.queue.cursor = 0
	m.Update(key(tea.KeyEnter))
	if !m.queue.confirming {
		t.Fatal("expected confirming mode")
	}
	// Press S (Skip All for current job).
	m.Update(key('S'))
	if m.queue.confirming || m.queue.sched.Jobs[0].ConflictPolicy != conflictSkipAll {
		t.Fatalf("expected conflictSkipAll on job 0, confirming=%v policy=%d", m.queue.confirming, m.queue.sched.Jobs[0].ConflictPolicy)
	}
	if v0, v1 := <-reply0, <-reply1; v0 || v1 {
		t.Fatalf("expected both pending conflicts in job 0 to receive false (skip), got (%v, %v)", v0, v1)
	}
	// A subsequent conflict arriving for track 2 of job 0 is auto-skipped immediately.
	futureReply := make(chan bool, 1)
	events := make(chan workerEvent, 1)
	m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 0, Track: 2}: {ID: 1, Events: events}}
	m.handleWorker(workerEvent{Key: trackKey{Job: 0, Track: 2}, RunID: 1, Path: "03.flac", Reply: futureReply})
	if v := <-futureReply; v {
		t.Fatal("expected subsequent conflict in job 0 to be auto-skipped")
	}
	// Job 1 is NOT affected by job 0's apply-all choice.
	if m.queue.sched.Jobs[1].ConflictPolicy != conflictAsk || m.queue.sched.Jobs[1].Tracks[0].Reply == nil {
		t.Fatal("job 1 should still ask independently")
	}
}

func TestQueueRetryAllShortcut(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 1
	m := testModel(t, cfg)
	m.queue.sched.Runs = map[trackKey]downloadRun{
		{Job: 99, Track: 0}: {ID: 1, Events: make(chan workerEvent)},
	}
	m.queue.open = true
	m.queue.sched.Jobs = []queueItem{
		{Title: "Done", Tracks: []queueTrack{{State: completed}}},
		{Title: "Failed", Tracks: []queueTrack{{State: downloadFailed, Issue: "boom"}}},
		{Title: "Canceled", Tracks: []queueTrack{{State: canceled}}},
	}
	m.Update(key('R'))
	if m.queue.sched.Jobs[0].Tracks[0].State != completed {
		t.Fatalf("completed job should stay completed, got %v", m.queue.sched.Jobs[0].Tracks[0].State)
	}
	for _, idx := range []int{1, 2} {
		st := m.queue.sched.Jobs[idx].Tracks[0].State
		if st != queued {
			t.Fatalf("job %d should be queued for retry, got state=%v", idx, st)
		}
	}
}

func TestSearchHistoryPersistsAcrossSessions(t *testing.T) {
	cfg := config.Defaults()
	m := testModel(t, cfg)
	for i := range 22 {
		cmd := m.recordSearchHistory(fmt.Sprintf("query-%02d", i))
		if cmd != nil {
			m.Update(cmd())
		}
	}
	if len(m.searchHistory) != config.MaxSearchHistory || m.searchHistory[0] != "query-21" {
		t.Fatalf("unexpected history len=%d first=%q", len(m.searchHistory), m.searchHistory[0])
	}
	// A fresh Model using the same paths loads the persisted 20 entries.
	m2 := New(t.Context(), m.client, cfg, m.paths)
	if len(m2.searchHistory) != config.MaxSearchHistory || m2.searchHistory[0] != "query-21" || m2.searchHistory[19] != "query-02" {
		t.Fatalf("reloaded history = %v", m2.searchHistory)
	}
}

func TestAlbumSearchQuickDownloadAndNarrowConflictModal(t *testing.T) {
	t.Run("d on albums search list fetches and enqueues album directly", func(t *testing.T) {
		client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/qobuz/album/alb1" {
				body := `{"album":{"id":"alb1","title":"1989","artist":"Taylor Swift","hires":true,"samplingRate":96},"tracks":[{"id":"t1","title":"Style","artist":"Taylor Swift","trackNumber":3}]}`
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		})}, 0)
		cfg := config.Defaults()
		cfg.PreferPolicy = "flac_high"
		cfg.DownloadConcurrency = 1
		m := testModel(t, cfg)
		m.client = client
		m.queue.sched.Runs = map[trackKey]downloadRun{
			{Job: 99, Track: 0}: {ID: 1, Events: make(chan workerEvent)},
		}
		m.page = albums
		m.source = site.Qobuz
		m.albums = []site.Album{{ID: "alb1", Source: site.Qobuz, Title: "1989", Artist: "Taylor Swift"}}

		cmd := m.key(key('d'))
		if !m.loading || cmd == nil {
			t.Fatalf("d on albums should start loading album, loading=%v cmd=%v", m.loading, cmd)
		}
		m.Update(cmd())
		if m.page != albums {
			t.Fatalf("quick album download should stay on albums list, got page=%d", m.page)
		}
		if len(m.queue.sched.Jobs) != 1 || len(m.queue.sched.Jobs[0].Tracks) != 1 || m.queue.sched.Jobs[0].Tracks[0].Task.Format.ID != "7" {
			t.Fatalf("expected flac_high (format 7) album queued, got %+v", m.queue.sched.Jobs)
		}
	})

	t.Run("narrow terminal conflict modal shows all options and allows arrow selection to Esc", func(t *testing.T) {
		m := testModel(t, config.Defaults())
		m.Update(tea.WindowSizeMsg{Width: 42, Height: 20})
		m.queue.open = true
		reply := make(chan bool, 1)
		m.queue.sched.Jobs = []queueItem{{
			Title:  "Album",
			Tracks: []queueTrack{{State: downloading, ConflictPath: "very-long-filename-01.flac", Reply: reply}},
		}}
		m.Update(key(tea.KeyEnter))
		if !m.queue.confirming || m.queue.choice != 0 {
			t.Fatalf("expected confirming choice 0, got confirming=%v choice=%d", m.queue.confirming, m.queue.choice)
		}
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "Esc") || !strings.Contains(view, "╭") {
			t.Fatalf("narrow conflict modal should show Esc option inside modal box:\n%s", view)
		}
		// Navigate right 4 times to reach Esc (choice 4), then Enter cancels without resolving conflict.
		for range 4 {
			m.Update(key(tea.KeyRight))
		}
		if m.queue.choice != 4 {
			t.Fatalf("expected choice 4 (Esc), got %d", m.queue.choice)
		}
		m.Update(key(tea.KeyEnter))
		if m.queue.confirming || m.queue.sched.Jobs[0].Tracks[0].Reply == nil {
			t.Fatalf("selecting Esc option should cancel modal without answering conflict: confirming=%v reply=%v", m.queue.confirming, m.queue.sched.Jobs[0].Tracks[0].Reply)
		}
	})
}

func TestQueueColumnsReverseOrderMarqueeAndPersistence(t *testing.T) {
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 1
	m := testModel(t, cfg)
	// Occupy slot so enqueue does not spawn real network/file workers.
	m.queue.sched.Runs = map[trackKey]downloadRun{
		{Job: 999, Track: 0}: {ID: 1, Events: make(chan workerEvent)},
	}
	t1 := download.Task{
		Track:  site.Track{ID: "1", Source: site.Qobuz, Title: "First Track", Artist: "Artist A"},
		Format: site.Format{ID: "6", Label: "FLAC CD"},
	}
	t2 := download.Task{
		Track:  site.Track{ID: "2", Source: site.Tidal, Title: "A Very Very Long Second Track Title For Marquee", Artist: "Artist B"},
		Format: site.Format{ID: "HI_RES_LOSSLESS", Label: "FLAC 24-bit / 192 kHz"},
	}
	m.enqueue([]download.Task{t1}, "First Track")
	m.enqueue([]download.Task{t2}, "Second Track")
	// Newest job is at index 0.
	if len(m.queue.sched.Jobs) != 2 || jobDisplayName(m.queue.sched.Jobs[0]) != t2.Track.Title || jobDisplayName(m.queue.sched.Jobs[1]) != t1.Track.Title {
		t.Fatalf("expected newest job first, got [%q, %q]", jobDisplayName(m.queue.sched.Jobs[0]), jobDisplayName(m.queue.sched.Jobs[1]))
	}
	// Mark older job completed and persist state synchronously.
	m.queue.sched.Jobs[1].Tracks[0].State = completed
	m.stateSavePending = false
	if cmd := m.persistState(); cmd != nil {
		m.Update(cmd())
	}

	// Render queue table and check separate aligned columns & marquee activation.
	m.queue.open = true
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"标题", "艺人", "来源", "音质", "状态", "曲目", "TIDAL", "Qobuz"} {
		if !strings.Contains(view, want) {
			t.Fatalf("queue table missing %q:\n%s", want, view)
		}
	}
	if !m.tableScroll.pending || m.tableScroll.page != queuePage {
		t.Fatalf("expected marquee animation scheduled for overflowing queue row, scroll=%+v", m.tableScroll)
	}
	m.Update(tableTick{})
	if m.tableScroll.frame != 1 {
		t.Fatalf("expected marquee frame to advance on tableTick, got %d", m.tableScroll.frame)
	}

	// Reload into a fresh Model: preserves newest-first order, completed stays completed, queued restores as canceled.
	m2 := New(t.Context(), m.client, cfg, m.paths)
	if len(m2.queue.sched.Jobs) != 2 {
		t.Fatalf("expected 2 persisted jobs, got %d", len(m2.queue.sched.Jobs))
	}
	if jobDisplayName(m2.queue.sched.Jobs[0]) != t2.Track.Title || m2.queue.sched.Jobs[0].State() != canceled {
		t.Fatalf("job 0 restored = (%q, %v), want (%q, canceled)", jobDisplayName(m2.queue.sched.Jobs[0]), m2.queue.sched.Jobs[0].State(), t2.Track.Title)
	}
	if jobDisplayName(m2.queue.sched.Jobs[1]) != t1.Track.Title || m2.queue.sched.Jobs[1].State() != completed {
		t.Fatalf("job 1 restored = (%q, %v), want (%q, completed)", jobDisplayName(m2.queue.sched.Jobs[1]), m2.queue.sched.Jobs[1].State(), t1.Track.Title)
	}
}

func TestQueueClearCompletedAndDeleteWithConfirmModals(t *testing.T) {
	cfg := config.Defaults()
	m := testModel(t, cfg)
	m.queue.open = true
	m.queue.sched.NextJobID = 3
	m.queue.sched.Jobs = []queueItem{
		{
			ID: 3, Name: "Done Job", Artist: "A", Source: site.Qobuz, Quality: "FLAC CD",
			OutputDir: m.cfg.OutputDir,
			Tracks: []queueTrack{{
				Task:  download.Task{Track: site.Track{ID: "3", Source: site.Qobuz, Title: "Done Job"}, Format: site.Format{ID: "6", Label: "FLAC CD"}},
				State: completed,
			}},
		},
		{
			ID: 2, Name: "Pending Job", Artist: "B", Source: site.Deezer, Quality: "MP3 320",
			OutputDir: m.cfg.OutputDir,
			Tracks: []queueTrack{{
				Task:  download.Task{Track: site.Track{ID: "2", Source: site.Deezer, Title: "Pending Job"}, Format: site.Format{ID: "mp3_320", Label: "MP3 320"}},
				State: canceled,
			}},
		},
		{
			ID: 1, Name: "Another Done", Artist: "C", Source: site.Tidal, Quality: "FLAC CD",
			OutputDir: m.cfg.OutputDir,
			Tracks: []queueTrack{{
				Task:  download.Task{Track: site.Track{ID: "1", Source: site.Tidal, Title: "Another Done"}, Format: site.Format{ID: "LOSSLESS", Label: "FLAC CD"}},
				State: completed,
			}},
		},
	}

	// Press c -> immediately clears both completed jobs with toast, no confirmation modal.
	m.Update(key('c'))
	if m.queue.actionConfirm != queueActionNone || len(m.queue.sched.Jobs) != 1 || m.queue.sched.Jobs[0].ID != 2 {
		t.Fatalf("c should clear completed jobs immediately without modal, confirm=%v jobs=%+v", m.queue.actionConfirm, m.queue.sched.Jobs)
	}
	if !strings.Contains(m.note, "已清空 2 个已完成任务") {
		t.Fatalf("expected clear toast, got %q", m.note)
	}

	// Pressing d on queuePage does NOT trigger delete (avoids ambiguity with quick-download d).
	m.Update(key('d'))
	if m.queue.actionConfirm != queueActionNone {
		t.Fatalf("d on queuePage should not open delete confirm modal, got %v", m.queue.actionConfirm)
	}

	// Press Backspace on unfinished Pending Job -> opens delete confirmation modal; 2 confirms deletion.
	m.Update(key(tea.KeyBackspace))
	if m.queue.actionConfirm != queueActionDeleteJob || m.queue.actionJobKey != 2 {
		t.Fatalf("expected delete confirm modal for job 2, got action=%v key=%d", m.queue.actionConfirm, m.queue.actionJobKey)
	}
	delView := ansi.Strip(m.View().Content)
	if !strings.Contains(delView, "删除任务") || !strings.Contains(delView, "临时文件") {
		t.Fatalf("expected unfinished delete modal warning about temp files:\n%s", delView)
	}
	m.Update(key('2'))
	if m.queue.actionConfirm != queueActionNone || len(m.queue.sched.Jobs) != 0 {
		t.Fatalf("expected job deleted after confirm, confirm=%v len=%d", m.queue.actionConfirm, len(m.queue.sched.Jobs))
	}
}

func TestVisualPolishHeaderSpinnerProgressAndIcons(t *testing.T) {
	cfg := config.Defaults()
	cfg.PreferPolicy = "flac_high"
	m := testModel(t, cfg)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})

	// 1. Header prefer_policy uses clean foreground text (no pill background, no star).
	rawView := m.View().Content
	plainView := ansi.Strip(rawView)
	if !strings.Contains(plainView, "偏好 FLAC HIGH") || strings.Contains(plainView, "★") {
		t.Fatalf("expected clean prefer policy label without star:\n%s", plainView)
	}
	if !m.theme.noColor && strings.Contains(rawView, m.theme.pillOK) {
		t.Fatalf("header prefer policy should not render solid pillOK background block")
	}

	// 2. Loading spinner renders inside the bottom-left pill (no querying text/timer), advances on spinnerTick, and stops when done.
	m.page = tracks
	m.queryText = "daft punk"
	m.loading = true
	loadView := ansi.Strip(m.View().Content)
	if !strings.Contains(loadView, spinnerFrames[0]+" 加载中") || strings.Contains(loadView, "正在查询站点") {
		t.Fatalf("expected compact spinner loading pill in status bar:\n%s", loadView)
	}
	_, tickCmd := m.Update(spinnerTick{})
	if tickCmd == nil || m.spinnerFrame != 1 {
		t.Fatalf("spinnerTick while loading should advance frame and reschedule: frame=%d cmd=%v", m.spinnerFrame, tickCmd)
	}
	loadView2 := ansi.Strip(m.View().Content)
	if !strings.Contains(loadView2, spinnerFrames[1]+" 加载中") {
		t.Fatalf("expected second spinner frame inside loading pill:\n%s", loadView2)
	}
	m.loading = false
	_, idleCmd := m.Update(spinnerTick{})
	if idleCmd != nil || m.spinnerFrame != 0 {
		t.Fatalf("spinnerTick after loading finished should reset and stop: frame=%d cmd=%v", m.spinnerFrame, idleCmd)
	}

	// 2b. Enqueue flashes green ADDED / 已加入 pill briefly without long toast text, then reverts on statusTick.
	m.showAdded()
	addedRaw := m.View().Content
	addedPlain := ansi.Strip(addedRaw)
	if !strings.Contains(addedPlain, "已加入") || m.note != "" {
		t.Fatalf("expected brief 已加入 pill without bottom toast note:\n%s", addedPlain)
	}
	if !m.theme.noColor && !strings.Contains(addedRaw, m.theme.pillOK) {
		t.Fatalf("expected 已加入 pill to use green pillOK style")
	}
	prevLang := i18n.Current()
	i18n.Set(i18n.EN)
	enAdded := ansi.Strip(m.View().Content)
	i18n.Set(prevLang)
	if !strings.Contains(enAdded, "ADDED") {
		t.Fatalf("expected ADDED pill in English locale:\n%s", enAdded)
	}
	m.Update(statusTick{now: m.addedUntil.Add(time.Second)})
	reverted := ansi.Strip(m.View().Content)
	if strings.Contains(reverted, "已加入") || !strings.Contains(reverted, "浏览") {
		t.Fatalf("expected pill to revert to 浏览 after addedUntil elapsed:\n%s", reverted)
	}

	// 3. Queue status icons & chunky block progress bar (wide split preview + narrow details).
	m.queue.open = true
	m.queue.sched.Jobs = []queueItem{
		{
			ID: 1, Name: "Active Album", Artist: "Artist", Source: site.Qobuz, Quality: "FLAC CD",
			Tracks: []queueTrack{{
				Task:     download.Task{Track: site.Track{ID: "1", Title: "Song A"}, Format: site.Format{ID: "6", Label: "FLAC CD"}},
				State:    downloading,
				Progress: download.Event{Phase: download.PhaseDownload(), Bytes: 5 << 20, Total: 10 << 20},
			}},
		},
		{ID: 2, Name: "Done Song", Tracks: []queueTrack{{State: completed}}},
		{ID: 3, Name: "Failed Song", Tracks: []queueTrack{{State: downloadFailed}}},
		{ID: 4, Name: "Queued Song", Tracks: []queueTrack{{State: queued}}},
		{ID: 5, Name: "Conflict Song", Tracks: []queueTrack{{State: downloading, Reply: make(chan bool, 1)}}},
	}
	wideQueue := ansi.Strip(m.View().Content)
	for _, want := range []string{"› 传输中", "✓ 已完成", "✕ 已失败", "· 等待中", "! 待确认", "█", "░", "50%"} {
		if !strings.Contains(wideQueue, want) {
			t.Fatalf("wide queue view missing %q:\n%s", want, wideQueue)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	narrowQueue := ansi.Strip(m.View().Content)
	if !strings.Contains(narrowQueue, "█") || !strings.Contains(narrowQueue, "░") || !strings.Contains(narrowQueue, "50%") {
		t.Fatalf("narrow queue details missing block progress bar:\n%s", narrowQueue)
	}
}

func runCoverRenderCmds(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	switch msg := msg.(type) {
	case tea.BatchMsg:
		for _, sub := range msg {
			runCoverRenderCmds(m, sub)
		}
	case coverRendered:
		_, next := m.Update(msg)
		runCoverRenderCmds(m, next)
	default:
		// Unwrap tea.Sequence's unexported []tea.Cmd slice if present.
		rv := reflect.ValueOf(msg)
		if rv.IsValid() && rv.Kind() == reflect.Slice && rv.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			for i := range rv.Len() {
				runCoverRenderCmds(m, rv.Index(i).Interface().(tea.Cmd))
			}
		}
	}
}

func TestEmptyFilterShowsNoMatchesAndBlocksAccidentalActions(t *testing.T) {
	cfg := config.Defaults()
	cfg.PreferPolicy = "flac_cd"
	m := testModel(t, cfg)
	m.page = tracks
	m.tracks = []site.Track{
		{ID: "1", Source: site.Deezer, Title: "Hello", Artist: "Adele"},
	}
	m.catalogRev++

	// Filter with no matching term must return a non-nil empty slice.
	m.Update(key('/'))
	m.Update(tea.PasteMsg{Content: "nonexistent"})
	m.Update(key(tea.KeyEnter))
	if m.visibleCount(tracks) != 0 {
		t.Fatalf("visibleCount = %d, want 0", m.visibleCount(tracks))
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "没有匹配的结果") || strings.Contains(view, "Hello") {
		t.Fatalf("empty filter should show no-match message and hide unfiltered items:\n%s", view)
	}
	// Pressing Enter or d must NOT open format modal or enqueue hidden item.
	m.Update(key(tea.KeyEnter))
	m.Update(key('d'))
	if m.formatOpen || len(m.queue.sched.Jobs) != 0 {
		t.Fatalf("actions on empty filter operated on hidden items: formatOpen=%v jobs=%d", m.formatOpen, len(m.queue.sched.Jobs))
	}

	// Same check on queuePage: Backspace/x must NOT delete or cancel hidden jobs.
	m.clearFilter()
	m.queue.open = true
	m.queue.sched.Jobs = []queueItem{{ID: 1, Name: "Visible Job", Tracks: []queueTrack{{State: completed}}}}
	m.queue.rev++
	m.Update(key('/'))
	m.Update(tea.PasteMsg{Content: "zzzz"})
	m.Update(key(tea.KeyEnter))
	qView := ansi.Strip(m.View().Content)
	if !strings.Contains(qView, "没有匹配的任务") || strings.Contains(qView, "Visible Job") {
		t.Fatalf("empty queue filter should hide unfiltered jobs:\n%s", qView)
	}
	m.Update(key(tea.KeyBackspace))
	if m.queue.actionConfirm != queueActionNone {
		t.Fatalf("Backspace on empty filtered queue should not open delete confirm: %v", m.queue.actionConfirm)
	}
}

func TestCodeReviewSecurityAndLifecycleRegressions(t *testing.T) {
	t.Run("H1 startupTasks snapshot avoids race with Update mutating cfg.FDSP", func(t *testing.T) {
		cfg := config.Defaults()
		cfg.FDSP = grant(time.Now().Add(time.Hour))
		m := testModel(t, cfg)
		cmds := m.runStartupTasks()
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, cmd := range cmds {
				if cmd != nil {
					_ = cmd()
				}
			}
		}()
		m.applyGrant(grant(time.Now().Add(2*time.Hour)), time.Now().Add(2*time.Hour))
		<-done
	})

	t.Run("L2 PasteMsg ignored while modal is open and L3 queueHeading handles nil client", func(t *testing.T) {
		m := testModel(t, config.Defaults())
		m.client = nil
		if h := m.queueHeading(40); h == "" {
			t.Fatal("queueHeading with nil client returned empty string")
		}
		m.helpOpen = true
		m.Update(tea.PasteMsg{Content: "should-ignore"})
		if string(m.input.value) != "" {
			t.Fatalf("PasteMsg mutated input while help modal was open: %q", string(m.input.value))
		}
	})

	t.Run("M2 out-of-bounds workerEvent cancels worker and replies false; quitting sequences delete cleanup", func(t *testing.T) {
		m := testModel(t, config.Defaults())
		canceledRun := false
		reply := make(chan bool, 1)
		key := trackKey{Job: 999, Track: 0}
		m.queue.sched.Runs = map[trackKey]downloadRun{key: {ID: 7, Cancel: func() { canceledRun = true }}}
		m.handleWorker(workerEvent{Key: key, RunID: 7, Reply: reply})
		if !canceledRun || len(m.queue.sched.Runs) != 0 {
			t.Fatalf("out-of-bounds workerEvent did not cancel/clean run: canceled=%v runs=%d", canceledRun, len(m.queue.sched.Runs))
		}
		if ans := <-reply; ans {
			t.Fatal("out-of-bounds workerEvent reply should be false")
		}

		// Deleting active job while quitting must sequence cleanup before tea.Quit.
		m.queue.sched.Jobs = []queueItem{{ID: 1, Deleting: true, Tracks: []queueTrack{{State: canceling}}}}
		m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 1, Track: 0}: {ID: 1}}
		m.quitting = true
		quitCmd := m.handleWorker(workerEvent{Key: trackKey{Job: 1, Track: 0}, RunID: 1, Err: context.Canceled})
		if quitCmd == nil {
			t.Fatal("expected sequenced cleanup + quit command")
		}
		if _, isBareQuit := quitCmd().(tea.QuitMsg); isBareQuit {
			t.Fatal("quitting while deleting job dropped cleanup extraCmd")
		}
	})

	t.Run("M13 queuePage reuses bodyCache across idle statusTick", func(t *testing.T) {
		m := testModel(t, config.Defaults())
		m.queue.open = true
		m.queue.sched.Jobs = []queueItem{{ID: 1, Name: "Cached Job", Tracks: []queueTrack{{State: completed}}}}
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 28})
		if len(m.bodyCache) == 0 {
			t.Fatal("expected queuePage bodyCache populated on Update")
		}
		ptr := &m.bodyCache[0]
		m.Update(statusTick{now: m.statusNow.Add(time.Second)})
		_ = m.View()
		if len(m.bodyCache) == 0 || &m.bodyCache[0] != ptr {
			t.Fatal("idle statusTick unexpectedly rebuilt queuePage bodyCache")
		}
	})
}

func TestUnavailableAlbumTracksHintedAndSkippedInQuickDownload(t *testing.T) {
	streamTrue, streamFalse := true, false
	cfg := config.Defaults()
	cfg.PreferPolicy = "flac_cd"
	cfg.DownloadConcurrency = 1
	m := testModel(t, cfg)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	// Occupy download slot so enqueue does not spawn real workers.
	m.queue.sched.Runs = map[trackKey]downloadRun{{Job: 999, Track: 0}: {ID: 1, Events: make(chan workerEvent)}}

	alb := site.Album{
		ID: "0825646284535", Source: site.Qobuz, Title: "x", Artist: "Ed Sheeran",
		Tracks: []site.Track{
			{ID: "1", Source: site.Qobuz, Title: "One", Artist: "Ed Sheeran", TrackNumber: 1, Streamable: &streamTrue},
			{ID: "2", Source: site.Qobuz, Title: "Sing", Artist: "Ed Sheeran", TrackNumber: 2, Streamable: &streamTrue},
			{ID: "3", Source: site.Qobuz, Title: "I See Fire", Artist: "Ed Sheeran", TrackNumber: 3, Streamable: &streamFalse},
		},
	}

	// 1. Entering albumTracks pre-selects only available tracks (2/2), marks unavailable track with × & 地区不可用,
	// shows count in status bar, and shows availability warning in preview card.
	m.loading = true
	m.Update(loaded{dest: albumTracks, album: alb, formats: []site.Format{{ID: "6", Label: "FLAC CD"}}})
	if m.selectedTrackCount() != 2 || m.availableTrackCount() != 2 || m.selected[2] {
		t.Fatalf("expected only available tracks preselected: sel=%v avail=%d", m.selected, m.availableTrackCount())
	}
	m.Update(key(tea.KeyDown))
	m.Update(key(tea.KeyDown)) // move cursor to unavailable track "I See Fire"
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"已选 2/2", "1 首地区不可用", "×", "地区不可用", "当前地区不可用"} {
		if !strings.Contains(view, want) {
			t.Fatalf("album detail view missing %q:\n%s", want, view)
		}
	}

	// 2. Space, a, and v cannot select unavailable tracks.
	m.Update(key(tea.KeySpace))
	if m.selected[2] {
		t.Fatal("Space should not select unavailable track")
	}
	m.Update(key('a')) // deselect all available
	if m.selectedTrackCount() != 0 {
		t.Fatalf("first 'a' should deselect all available tracks, got %d", m.selectedTrackCount())
	}
	m.Update(key('a')) // select all available (excluding unavailable)
	if m.selectedTrackCount() != 2 || m.selected[2] {
		t.Fatalf("second 'a' should select only available tracks, sel=%v", m.selected)
	}

	// 3. Quick download from albums list (enqueueAlbum) automatically skips unavailable tracks,
	// and queue job tracks count reflects the actual 2 downloadable tracks (0/2, not 0/3).
	m.loading = true
	m.Update(loaded{enqueueAlbum: true, album: alb, formats: []site.Format{{ID: "6", Label: "FLAC CD"}}})
	if len(m.queue.sched.Jobs) != 1 || len(m.queue.sched.Jobs[0].Tracks) != 2 {
		t.Fatalf("expected 1 job with 2 actual downloadable tracks, got %+v", m.queue.sched.Jobs)
	}
	m.queue.open = true
	qView := ansi.Strip(m.View().Content)
	if !strings.Contains(qView, "0/2") || strings.Contains(qView, "0/3") {
		t.Fatalf("queue Tracks column should show actual 0/2 count:\n%s", qView)
	}
}

func TestQueryAutoDetectsURLRegardlessOfMode(t *testing.T) {
	client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/api/qobuz/album/qalb42":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"album":{"id":"qalb42","title":"AutoAlbum","artist":"Artist"},"tracks":[{"id":1,"title":"T1","artist":"Artist","trackNumber":1}]}`)),
			}, nil
		case r.URL.Path == "/api/deezer/resolve" || r.URL.Path == "/resolve" || r.URL.Host == "api.deezer.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":555,"title":"AutoTrack","link":"https://www.deezer.com/track/555","artist":{"name":"Artist"},"album":{"title":"Alb"}}`)),
			}, nil
		default:
			t.Fatalf("unexpected request: %s", r.URL)
			return nil, nil
		}
	})}, 0)

	m := testModel(t, config.Defaults())
	m.client = client

	// Default is Qobuz Tracks mode (albumMode=false); pasting a Qobuz album URL should detect and load albumTracks.
	m.source, m.albumMode = site.Qobuz, false
	intent, tone := m.queryIntent("https://open.qobuz.com/album/qalb42")
	if tone != toneOK || !strings.Contains(intent, "qalb42") {
		t.Fatalf("expected album intent in track mode, got %q tone=%v", intent, tone)
	}
	m.queryText = "https://open.qobuz.com/album/qalb42"
	cmd := m.search(false)
	msg := cmd()
	m.Update(msg)
	if m.page != albumTracks || m.album.ID != "qalb42" {
		t.Fatalf("expected albumTracks for qalb42 from track mode, got page=%v album=%+v status=%q", m.page, m.album, m.status)
	}

	// Switch to Qobuz Albums mode (albumMode=true); pasting a Deezer track URL should resolve track directly.
	m.page, m.source, m.albumMode = query, site.Qobuz, true
	trackIntent, trackTone := m.queryIntent("https://www.deezer.com/track/555")
	if trackTone != toneOK || !strings.Contains(trackIntent, "Deezer") {
		t.Fatalf("expected Deezer track intent in album mode, got %q tone=%v", trackIntent, trackTone)
	}
	m.queryText = "https://www.deezer.com/track/555"
	cmd = m.search(false)
	msg = cmd()
	m.Update(msg)
	if !m.formatOpen || len(m.candidates) != 1 || m.candidates[0].ID != "555" {
		t.Fatalf("expected format modal for Deezer track 555 from album mode, formatOpen=%v candidates=%+v status=%q", m.formatOpen, m.candidates, m.status)
	}
}

func TestVimHorizontalPagingAndChartSwitching(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = tracks
	m.topMode = false
	m.trackPages = []resultPage[site.Track]{
		{items: []site.Track{{ID: "1", Title: "Page1"}}, hasMore: true, nextOffset: 1},
		{items: []site.Track{{ID: "2", Title: "Page2"}}, hasMore: false, nextOffset: 2},
	}
	m.resultPageIdx = 0
	m.tracks = m.trackPages[0].items

	// l advances to next cached page, h goes back; [ and ] behave identically.
	m.Update(key('l'))
	if m.resultPageIdx != 1 || m.tracks[0].ID != "2" {
		t.Fatalf("l should go to page 2, got idx=%d tracks=%+v", m.resultPageIdx, m.tracks)
	}
	m.Update(key('h'))
	if m.resultPageIdx != 0 || m.tracks[0].ID != "1" {
		t.Fatalf("h should return to page 1, got idx=%d tracks=%+v", m.resultPageIdx, m.tracks)
	}
	m.Update(key(']'))
	if m.resultPageIdx != 1 {
		t.Fatalf("] should go to page 2, got idx=%d", m.resultPageIdx)
	}
	m.Update(key('['))
	if m.resultPageIdx != 0 {
		t.Fatalf("[ should return to page 1, got idx=%d", m.resultPageIdx)
	}

	// Top Charts tab switching with h / l / [ / ].
	m.topMode = true
	m.topTabs = []site.TopChartTab{
		{Label: "Global", Tracks: []site.Track{{ID: "g1", Title: "Global1"}}},
		{Label: "US", Tracks: []site.Track{{ID: "u1", Title: "US1"}}},
		{Label: "JP", Tracks: []site.Track{{ID: "j1", Title: "JP1"}}},
	}
	m.topTabIdx = 0
	m.tracks = m.topTabs[0].Tracks

	m.Update(key('l'))
	if m.topTabIdx != 1 || m.tracks[0].ID != "u1" {
		t.Fatalf("l should switch to US tab, got idx=%d", m.topTabIdx)
	}
	m.Update(key(']'))
	if m.topTabIdx != 2 || m.tracks[0].ID != "j1" {
		t.Fatalf("] should switch to JP tab, got idx=%d", m.topTabIdx)
	}
	m.Update(key('h'))
	if m.topTabIdx != 1 {
		t.Fatalf("h should switch back to US tab, got idx=%d", m.topTabIdx)
	}
	m.Update(key('['))
	if m.topTabIdx != 0 {
		t.Fatalf("[ should switch back to Global tab, got idx=%d", m.topTabIdx)
	}
}

func TestReadlineInputAndHistoryPrefixAndDelete(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = query

	// Readline editing: Ctrl+W, Alt+B/Alt+F, Ctrl+K, Ctrl+D.
	m.input = textInput{value: []rune("ed sheeran divide"), at: 17}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'w', Mod: tea.ModCtrl}))
	if got := string(m.input.value); got != "ed sheeran " || m.input.at != 11 {
		t.Fatalf("Ctrl+W got %q at=%d", got, m.input.at)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'b', Mod: tea.ModAlt}))
	if m.input.at != 3 {
		t.Fatalf("Alt+B expected cursor at 3, got %d", m.input.at)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'k', Mod: tea.ModCtrl}))
	if got := string(m.input.value); got != "ed " || m.input.at != 3 {
		t.Fatalf("Ctrl+K got %q at=%d", got, m.input.at)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'a', Mod: tea.ModCtrl}))
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'f', Mod: tea.ModAlt}))
	if m.input.at != 2 {
		t.Fatalf("Alt+F expected cursor at 2, got %d", m.input.at)
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'd', Mod: tea.ModCtrl}))
	if got := string(m.input.value); got != "ed" {
		t.Fatalf("Ctrl+D (not browsing history) should delete forward char, got %q", got)
	}

	// Prefix-filtered history browsing.
	m.searchHistory = []string{"daft punk", "radiohead", "daft live"}
	m.input = textInput{value: []rune("da"), at: 2}
	m.Update(key(tea.KeyDown))
	if got := string(m.input.value); got != "daft punk" || m.historyPos != 1 {
		t.Fatalf("prefix Down #1 got %q pos=%d", got, m.historyPos)
	}
	m.Update(key(tea.KeyDown))
	if got := string(m.input.value); got != "daft live" || m.historyPos != 3 {
		t.Fatalf("prefix Down #2 should skip radiohead and jump to daft live, got %q pos=%d", got, m.historyPos)
	}

	// Ctrl+D while browsing deletes highlighted entry and persists state.
	_, saveCmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'd', Mod: tea.ModCtrl}))
	if saveCmd == nil {
		t.Fatal("expected persistState cmd after deleting history item")
	}
	if len(m.searchHistory) != 2 || m.searchHistory[0] != "daft punk" || m.searchHistory[1] != "radiohead" {
		t.Fatalf("unexpected history after Ctrl+D delete: %v", m.searchHistory)
	}
	if got := string(m.input.value); got != "daft punk" || m.historyPos != 1 {
		t.Fatalf("expected selection to stay on remaining matching item, got %q pos=%d", got, m.historyPos)
	}
	// Deleting the last matching item falls back cleanly (either draft or remaining history).
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'd', Mod: tea.ModCtrl}))
	if len(m.searchHistory) != 1 || m.searchHistory[0] != "radiohead" {
		t.Fatalf("unexpected history after second delete: %v", m.searchHistory)
	}
}

func TestInPlaceSourceSwitchReSearchesKeyword(t *testing.T) {
	var requestedPath, requestedQuery string
	var statusHits int
	var failSwitch bool
	client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			statusHits++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"download":true}`))}, nil
		}
		if failSwitch {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(`{"error":"unavailable"}`))}, nil
		}
		requestedPath = r.URL.Path
		requestedQuery = r.URL.Query().Get("q")
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"tracks":[{"id":99,"title":"SwitchHit","artist":"Ed Sheeran"}]}`)),
		}, nil
	})}, 0)

	m := testModel(t, config.Defaults())
	m.client = client
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.page = tracks
	m.source = site.Qobuz
	m.albumMode = false
	m.queryText = "ed sheeran"
	m.tracks = []site.Track{{ID: "1", Title: "OldHit", Artist: "Ed Sheeran", Source: site.Qobuz}}
	m.trackPages = []resultPage[site.Track]{
		{items: m.tracks, hasMore: true, nextOffset: 20},
	}
	m.more = true

	runCmd := func(cmd tea.Cmd) {
		var walk func(tea.Cmd)
		walk = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					walk(sub)
				}
				return
			}
			if ld, ok := msg.(loaded); ok {
				m.Update(ld)
			}
		}
		walk(cmd)
	}

	// Pressing S opens the source picker modal on results page.
	m.Update(key('S'))
	if !m.queryPick || m.queryPickCursor != 0 || !m.hasCoverOverlay() {
		t.Fatalf("S should open source picker modal on results: pick=%v cur=%d overlay=%v", m.queryPick, m.queryPickCursor, m.hasCoverOverlay())
	}
	modalView := ansi.Strip(m.View().Content)
	if !strings.Contains(modalView, "切换来源") || !strings.Contains(modalView, "ed sheeran") {
		t.Fatalf("expected source picker modal with re-search subtitle:\n%s", modalView)
	}

	// 1. Failed source switch must leave existing source, tracks, pagination, and navStack untouched.
	failSwitch = true
	_, cmd := m.Update(key('2'))
	if m.queryPick || !m.loading || m.source != site.Qobuz || len(m.trackPages) != 1 || !m.more {
		t.Fatalf("source switch should defer mutating page state until load succeeds: pick=%v loading=%v src=%v pages=%d more=%v",
			m.queryPick, m.loading, m.source, len(m.trackPages), m.more)
	}
	runCmd(cmd)
	if m.source != site.Qobuz || len(m.trackPages) != 1 || !m.more || len(m.navStack) != 0 {
		t.Fatalf("failed source switch polluted page state: src=%v pages=%d more=%v stack=%d", m.source, len(m.trackPages), m.more, len(m.navStack))
	}

	// 2. Successful switch atomically updates source, pushes previous page to navStack, and skips wasted /status probe.
	failSwitch = false
	m.Update(key('S'))
	_, cmd = m.Update(key('2'))
	if cmd == nil {
		t.Fatal("expected search cmd batch")
	}
	runCmd(cmd)
	if statusHits != 0 {
		t.Fatalf("in-place keyword re-search should not issue discarded /status requests, got %d", statusHits)
	}
	if requestedPath != "/api/tidal/search" || requestedQuery != "ed sheeran" {
		t.Fatalf("expected /api/tidal/search?q=ed sheeran, got %s q=%q", requestedPath, requestedQuery)
	}
	if m.source != site.Tidal || len(m.tracks) != 1 || m.tracks[0].ID != "99" || m.tracks[0].Source != site.Tidal || len(m.navStack) != 1 {
		t.Fatalf("expected refreshed TIDAL tracks with navStack=1, src=%v tracks=%+v stack=%d", m.source, m.tracks, len(m.navStack))
	}
}

func TestYankShortcutCopiesLinkOrSavedPath(t *testing.T) {
	m := testModel(t, config.Defaults())

	// 1. Track list yanks track URL.
	m.page = tracks
	m.tracks = []site.Track{{ID: "1", Title: "Song", Source: site.Qobuz, URL: "https://open.qobuz.com/track/1"}}
	if got, _, ok := m.yankTarget(); !ok || got != "https://open.qobuz.com/track/1" {
		t.Fatalf("track yankTarget = (%q, %v)", got, ok)
	}
	_, cmd := m.Update(key('y'))
	if cmd == nil || !strings.Contains(m.note, "已复制链接") {
		t.Fatalf("y on tracks should emit clipboard cmd and toast, cmd=%v note=%q", cmd != nil, m.note)
	}

	// 2. Album list yanks synthesized album URL.
	m.page = albums
	m.source = site.Tidal
	m.albums = []site.Album{{ID: "35633893", Title: "Speak Now", Source: site.Tidal}}
	if got, _, ok := m.yankTarget(); !ok || got != "https://tidal.com/browse/album/35633893" {
		t.Fatalf("album yankTarget = (%q, %v)", got, ok)
	}

	// 3. Detail page yanks underlying item link.
	m.page = detailPage
	m.detailBack = albums
	m.note = ""
	_, cmd = m.Update(key('y'))
	if cmd == nil || !strings.Contains(m.note, "已复制链接") {
		t.Fatalf("y on detailPage should copy album link, cmd=%v note=%q", cmd != nil, m.note)
	}

	// 4. Queue page yanks saved path, or informs when unsaved.
	m.queue.open = true
	m.queue.sched.AddJob(queueItem{
		Title:  "Pending",
		Tracks: []queueTrack{{State: queued}},
	}, true)
	m.queue.cursor = 0
	m.note = ""
	m.Update(key('y'))
	if !strings.Contains(m.note, "尚无已保存路径") {
		t.Fatalf("y on unsaved job should show unsaved toast, got %q", m.note)
	}

	m.queue.sched.Jobs[0].Last.Path = "/music/Artist - Song.flac"
	if got, _, ok := m.yankTarget(); !ok || got != "/music/Artist - Song.flac" {
		t.Fatalf("queue yankTarget = (%q, %v)", got, ok)
	}
	m.note = ""
	_, cmd = m.Update(key('y'))
	if cmd == nil || !strings.Contains(m.note, "已复制保存路径") {
		t.Fatalf("y on saved job should copy saved path, cmd=%v note=%q", cmd != nil, m.note)
	}
}

func TestCtrlRHotReloadsConfigAndResumesNeedsGrant(t *testing.T) {
	cfg := config.Defaults()
	cfg.FDSP = grant(time.Now().Add(-time.Hour))
	cfg.PreferPolicy = ""
	cfg.DownloadConcurrency = 2
	m := testModel(t, cfg)
	m.page = tracks

	// Put a job in needs_grant state.
	m.queue.sched.GrantRejected = true
	m.queue.sched.AddJob(queueItem{
		Title:  "WaitingCred",
		Tracks: []queueTrack{{State: needsGrant, Issue: "expired"}},
	}, true)

	// 1. Invalid YAML on disk should fail cleanly and preserve existing config.
	if err := os.WriteFile(m.paths.Config, []byte("prefer_policy: invalid_value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'r', Mod: tea.ModCtrl}))
	if cmd == nil {
		t.Fatal("Ctrl+R should return reload command")
	}
	// Run reload command (unwrapping tea.BatchMsg) without running ticks.
	var execReload func(tea.Cmd)
	execReload = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				execReload(sub)
			}
			return
		}
		if reloaded, ok := msg.(configReloaded); ok {
			m.Update(reloaded)
		}
	}
	execReload(cmd)
	if !strings.Contains(m.note, "配置重载失败") || m.cfg.DownloadConcurrency != 2 || !m.queue.sched.GrantRejected {
		t.Fatalf("invalid reload should keep old config and warn, note=%q cfg=%+v rejected=%v", m.note, m.cfg, m.queue.sched.GrantRejected)
	}

	// 2. Valid config with fresh fd_sp, prefer_policy, and higher concurrency reloads and resumes needs_grant jobs.
	freshGrant := grant(time.Now().Add(time.Hour))
	newCfg := cfg
	newCfg.FDSP = freshGrant
	newCfg.PreferPolicy = "max"
	newCfg.DownloadConcurrency = 4
	newCfg.OutputDir = filepath.Join(t.TempDir(), "reloaded-music")
	if err := config.Save(m.paths.Config, newCfg); err != nil {
		t.Fatal(err)
	}
	m.client = site.NewWithDownloadLimit(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}, 0, 2)
	m.queue.sched.Site = m.client
	// Cancel context before applying so Dispatch won't spawn real network downloads during assertion.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	m.ctx = canceledCtx

	_, cmd = m.Update(tea.KeyPressMsg(tea.Key{Code: 'r', Mod: tea.ModCtrl}))
	execReload(cmd)

	if m.cfg.PreferPolicy != "max" || m.cfg.FDSP != freshGrant || m.cfg.DownloadConcurrency != 4 {
		t.Fatalf("config not reloaded: %+v", m.cfg)
	}
	if m.client.DownloadActivity().Limit != 4 {
		t.Fatalf("client download limit = %d, want 4", m.client.DownloadActivity().Limit)
	}
	if m.queue.sched.GrantRejected || m.queue.sched.Jobs[0].Tracks[0].State != queued {
		t.Fatalf("expected needs_grant job resumed to queued, rejected=%v state=%v", m.queue.sched.GrantRejected, m.queue.sched.Jobs[0].Tracks[0].State)
	}
	if !strings.Contains(m.note, "配置已重载") || !strings.Contains(m.note, "续跑 1") {
		t.Fatalf("expected reload + resume toast, got %q", m.note)
	}
}

func TestTrackListMultiSelectBatchEnqueue(t *testing.T) {
	client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/qobuz/track":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":101,"title":"QSong","artist":"QArt","url":"https://open.qobuz.com/track/101","hires":true,"bitDepth":24,"samplingRate":96}`)),
			}, nil
		case "/api/qobuz/formats":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"formats":[{"id":"27","label":"FLAC 24-bit / 96 kHz"},{"id":"6","label":"FLAC CD"}]}`)),
			}, nil
		default:
			t.Fatalf("unexpected request: %s", r.URL)
			return nil, nil
		}
	})}, 0)

	m := testModel(t, config.Defaults())
	m.client = client
	// Cancel context before enqueuing so Dispatch doesn't launch live download HTTP requests.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	m.ctx = canceledCtx

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.page = tracks
	m.topMode = true
	m.tracks = []site.Track{
		{ID: "101", Title: "QSong", Artist: "QArt", Source: site.Qobuz, URL: "https://open.qobuz.com/track/101", Hires: true, BitDepth: 24, SamplingRate: 96},
		{ID: "202", Title: "DSong", Artist: "DArt", Source: site.Deezer, URL: "https://www.deezer.com/track/202"},
		{ID: "303", Title: "DSong2", Artist: "DArt2", Source: site.Deezer, URL: "https://www.deezer.com/track/303"},
	}

	// Space toggles track 0 and advances cursor to 1; second Space toggles track 1 and advances to 2.
	m.Update(key(tea.KeySpace))
	m.Update(key(tea.KeySpace))
	if m.selectedTrackCount() != 2 || !m.selected[0] || !m.selected[1] || m.cursor != 2 {
		t.Fatalf("unexpected multi-select state: count=%d sel=%v cursor=%d", m.selectedTrackCount(), m.selected, m.cursor)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "已选 2/3") || !strings.Contains(view, "✓") {
		t.Fatalf("expected selection indicator in tracks view:\n%s", view)
	}

	// Enter opens unified 5-tier quality modal for heterogeneous multi-selection.
	m.Update(key(tea.KeyEnter))
	if !m.formatOpen || !m.formatBatchPolicy || len(m.formats) != 5 {
		t.Fatalf("expected unified 5-tier batch format modal, open=%v batch=%v len=%d", m.formatOpen, m.formatBatchPolicy, len(m.formats))
	}

	// Pick tier 3 (FLAC CD -> flac_cd) and execute batch resolution command.
	m.ctx = t.Context() // allow resolve HTTP mock to succeed
	_, cmd := m.Update(key('3'))
	m.ctx = canceledCtx // prevent actual downloads from dispatching on finishLoad
	var runBatch func(tea.Cmd)
	runBatch = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				runBatch(sub)
			}
			return
		}
		if ld, ok := msg.(loaded); ok {
			m.Update(ld)
		}
	}
	runBatch(cmd)

	if len(m.queue.sched.Jobs) != 2 {
		t.Fatalf("expected 2 independent single-track jobs, got %d: %+v", len(m.queue.sched.Jobs), m.queue.sched.Jobs)
	}
	// Selection order preserved at top of queue: QSong first, DSong second.
	j0, j1 := m.queue.sched.Jobs[0], m.queue.sched.Jobs[1]
	if j0.Source != site.Qobuz || j0.Tracks[0].Task.Format.ID != "6" {
		t.Fatalf("expected job 0 Qobuz FLAC CD (format 6), got %+v", j0)
	}
	if j1.Source != site.Deezer || j1.Tracks[0].Task.Format.ID != "flac" {
		t.Fatalf("expected job 1 Deezer FLAC, got %+v", j1)
	}
	if m.selectedTrackCount() != 0 {
		t.Fatalf("expected selection cleared after batch enqueue, got %d", m.selectedTrackCount())
	}
	if !strings.Contains(m.note, "已批量加入 2 首曲目") {
		t.Fatalf("expected batch enqueue toast, got %q", m.note)
	}
}

func TestRelatedAlbumAndArtistJumpShortcuts(t *testing.T) {
	var lastPath, lastQuery string
	client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		lastPath = r.URL.Path
		lastQuery = r.URL.Query().Get("q")
		if strings.Contains(r.URL.Path, "albums") {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"albums":[{"id":"a1","title":"Divide","artist":"Ed Sheeran"}]}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"tracks":[{"id":1,"title":"Perfect","artist":"Ed Sheeran"}]}`)),
		}, nil
	})}, 0)

	m := testModel(t, config.Defaults())
	m.client = client
	m.page = tracks
	m.topMode = true
	m.tracks = []site.Track{
		{ID: "1", Title: "Shape of You", Artist: "Ed Sheeran", Album: "Divide", Source: site.Qobuz},
		{ID: "2", Title: "DeezerTrack", Artist: "Daft Punk", Album: "Discovery", Source: site.Deezer},
	}

	runAll := func(cmd tea.Cmd) {
		var walk func(tea.Cmd)
		walk = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					walk(sub)
				}
				return
			}
			if ld, ok := msg.(loaded); ok {
				m.Update(ld)
			}
		}
		walk(cmd)
	}

	// 1. gb on Qobuz track searches Qobuz Albums with "Artist Album".
	m.Update(key('g'))
	_, cmd := m.Update(key('b'))
	runAll(cmd)
	if m.page != albums || m.source != site.Qobuz || !m.albumMode || lastPath != "/api/qobuz/albums/search" || lastQuery != "Ed Sheeran Divide" {
		t.Fatalf("gb on Qobuz track failed: page=%v src=%v alb=%v path=%q q=%q", m.page, m.source, m.albumMode, lastPath, lastQuery)
	}

	// 2. gb on Deezer track shows unsupported toast without issuing album search.
	m.page = tracks
	m.topMode = true
	m.cursor = 1
	m.note = ""
	m.Update(key('g'))
	m.Update(key('b'))
	if !strings.Contains(m.note, "暂不支持专辑搜索") || m.page != tracks {
		t.Fatalf("gb on Deezer track should warn unsupported, page=%v note=%q", m.page, m.note)
	}

	// 3. ga on track searches same artist without triggering select-all 'a'.
	m.cursor = 0
	m.Update(key('g'))
	_, cmd = m.Update(key('a'))
	runAll(cmd)
	if m.selectedTrackCount() != 0 {
		t.Fatalf("ga should not trigger select-all, selected=%d", m.selectedTrackCount())
	}
	if m.page != tracks || m.albumMode || m.source != site.Qobuz || lastPath != "/api/qobuz/search" || lastQuery != "Ed Sheeran" {
		t.Fatalf("ga failed: page=%v alb=%v src=%v path=%q q=%q", m.page, m.albumMode, m.source, lastPath, lastQuery)
	}
	if len(m.searchHistory) != 0 {
		t.Fatalf("gb/ga should not record entries into searchHistory, got %v", m.searchHistory)
	}
}

func TestNavigationStackDepthCapAndCleanup(t *testing.T) {
	var failNext bool
	client := site.New(&http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		if failNext {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(`{"error":"boom"}`))}, nil
		}
		switch {
		case strings.Contains(r.URL.Path, "/albums/search"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"albums":[{"id":"a1","title":"Divide","artist":"Ed Sheeran"}]}`)),
			}, nil
		case strings.Contains(r.URL.Path, "/album/a1"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"album":{"id":"a1","title":"Divide","artist":"Ed Sheeran"},"tracks":[{"id":10,"title":"Eraser","artist":"Ed Sheeran","trackNumber":1}]}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"tracks":[{"id":1,"title":"Perfect","artist":"Ed Sheeran","album":"Divide"}]}`)),
			}, nil
		}
	})}, 0)

	m := testModel(t, config.Defaults())
	m.client = client
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	runAll := func(cmd tea.Cmd) {
		var walk func(tea.Cmd)
		walk = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					walk(sub)
				}
				return
			}
			if ld, ok := msg.(loaded); ok {
				m.Update(ld)
			}
		}
		walk(cmd)
	}

	// Start on Top Charts tab 1, cursor 1.
	m.page = tracks
	m.topMode = true
	m.topTabs = []site.TopChartTab{
		{Label: "Global", Tracks: []site.Track{{ID: "0", Title: "G0", Artist: "A0", Source: site.Qobuz}}},
		{Label: "US", Tracks: []site.Track{
			{ID: "1", Title: "First", Artist: "Other", Source: site.Qobuz},
			{ID: "2", Title: "Shape of You", Artist: "Ed Sheeran", Album: "Divide", Source: site.Qobuz},
		}},
	}
	m.topTabIdx = 1
	m.tracks = m.topTabs[1].Tracks
	m.cursor = 1

	// Failed gb jump must not corrupt current Top Charts page or push to navStack.
	failNext = true
	m.Update(key('g'))
	_, cmd := m.Update(key('b'))
	runAll(cmd)
	if len(m.navStack) != 0 || m.page != tracks || !m.topMode || m.cursor != 1 {
		t.Fatalf("failed gb should leave Top Charts intact: stack=%d page=%v top=%v cursor=%d", len(m.navStack), m.page, m.topMode, m.cursor)
	}
	failNext = false

	// 1. Top Charts (cursor=1) -> gb (albums) -> Enter (albumTracks).
	m.Update(key('g'))
	_, cmd = m.Update(key('b'))
	runAll(cmd)
	if m.page != albums || len(m.navStack) != 1 {
		t.Fatalf("expected albums with navStack=1, got page=%v stack=%d", m.page, len(m.navStack))
	}
	_, cmd = m.Update(key(tea.KeyEnter))
	runAll(cmd)
	if m.page != albumTracks || len(m.navStack) != 2 {
		t.Fatalf("expected albumTracks with navStack=2, got page=%v stack=%d", m.page, len(m.navStack))
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "‹2") {
		t.Fatalf("expected breadcrumb stack depth ‹2:\n%s", ansi.Strip(m.View().Content))
	}

	// Esc pops back to albums, then Esc pops back to Top Charts at exact tab 1 & cursor 1!
	m.Update(key(tea.KeyEsc))
	if m.page != albums || len(m.navStack) != 1 {
		t.Fatalf("first Esc should restore albums, page=%v stack=%d", m.page, len(m.navStack))
	}
	m.Update(key(tea.KeyEsc))
	if m.page != tracks || !m.topMode || m.topTabIdx != 1 || m.cursor != 1 || len(m.navStack) != 0 {
		t.Fatalf("second Esc should restore Top Charts tab=1 cursor=1, page=%v top=%v tab=%d cursor=%d stack=%d",
			m.page, m.topMode, m.topTabIdx, m.cursor, len(m.navStack))
	}
	// Third Esc with empty stack goes home to query.
	m.Update(key(tea.KeyEsc))
	if m.page != query {
		t.Fatalf("Esc on empty navStack should return to query home, got %v", m.page)
	}

	// 2. Bounded stack cap at maxNavStackDepth (10): pushing 12 snapshots keeps newest 10.
	m.page = tracks
	for i := 1; i <= 12; i++ {
		m.pushNavSnapshot(navSnapshot{page: tracks, queryText: fmt.Sprintf("q%d", i)})
	}
	if len(m.navStack) != maxNavStackDepth || m.navStack[0].queryText != "q3" || m.navStack[9].queryText != "q12" {
		t.Fatalf("expected stack capped at %d [q3..q12], got len=%d first=%q last=%q",
			maxNavStackDepth, len(m.navStack), m.navStack[0].queryText, m.navStack[len(m.navStack)-1].queryText)
	}

	// 3. Pressing s clears navStack.
	m.Update(key('s'))
	if m.page != query || len(m.navStack) != 0 {
		t.Fatalf("s should clear navStack and open search, page=%v stack=%d", m.page, len(m.navStack))
	}

	// 4. Pressing gh clears navStack and returns directly to home query.
	m.page = tracks
	m.tracks = []site.Track{{ID: "1", Title: "T", Source: site.Qobuz}}
	m.pushNavSnapshot(navSnapshot{page: albums, queryText: "alb"})
	m.pushNavSnapshot(navSnapshot{page: tracks, queryText: "trk"})
	m.Update(key('g'))
	m.Update(key('h'))
	if m.page != query || !m.isHomeQuery() || len(m.navStack) != 0 {
		t.Fatalf("gh should clear navStack and go home, page=%v home=%v stack=%d", m.page, m.isHomeQuery(), len(m.navStack))
	}

	// 5. From Top Charts, S -> choose source opens query page; Esc returns cleanly to Top Charts (not quit).
	m.page = tracks
	m.topMode = true
	m.topTabIdx = 1
	m.tracks = m.topTabs[1].Tracks
	m.cursor = 1
	m.Update(key('S'))
	m.Update(key('2'))
	if m.page != query || m.source != site.Tidal || m.isHomeQuery() {
		t.Fatalf("S->2 from Top Charts should open non-home query on TIDAL: page=%v src=%v home=%v", m.page, m.source, m.isHomeQuery())
	}
	_, escCmd := m.Update(key(tea.KeyEsc))
	if m.quitting || m.page != tracks || !m.topMode || m.topTabIdx != 1 || m.cursor != 1 {
		t.Fatalf("Esc after Top Charts -> S -> 2 should restore Top Charts without quitting: quitting=%v page=%v top=%v tab=%d cursor=%d cmd=%v",
			m.quitting, m.page, m.topMode, m.topTabIdx, m.cursor, escCmd != nil)
	}
}

func TestSingleMarkedTrackClearsSelectionAfterEnqueue(t *testing.T) {
	cfg := config.Defaults()
	cfg.PreferPolicy = "max"
	m := testModel(t, cfg)
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	m.ctx = canceledCtx

	m.page = tracks
	m.tracks = []site.Track{
		{ID: "1", Title: "First", Artist: "A", Source: site.Deezer, URL: "https://www.deezer.com/track/1"},
		{ID: "2", Title: "Second", Artist: "B", Source: site.Deezer, URL: "https://www.deezer.com/track/2"},
	}

	// Mark only 1 track with Space (cursor advances to row 1), then quick-download with d.
	m.Update(key(tea.KeySpace))
	if m.selectedTrackCount() != 1 || m.cursor != 1 {
		t.Fatalf("expected 1 marked track and cursor at 1, sel=%d cursor=%d", m.selectedTrackCount(), m.cursor)
	}
	m.Update(key('d'))
	if len(m.queue.sched.Jobs) != 1 || m.queue.sched.Jobs[0].Tracks[0].Task.Track.ID != "1" {
		t.Fatalf("expected First enqueued, got %+v", m.queue.sched.Jobs)
	}
	if m.selectedTrackCount() != 0 {
		t.Fatalf("expected single-track mark cleared after enqueue, got %d", m.selectedTrackCount())
	}

	// Subsequent d on cursor row 1 now downloads Second, not First again.
	m.Update(key('d'))
	if len(m.queue.sched.Jobs) != 2 || m.queue.sched.Jobs[0].Tracks[0].Task.Track.ID != "2" {
		t.Fatalf("expected Second enqueued on next d, got %+v", m.queue.sched.Jobs)
	}
}
