package ui

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/site"
)

func testModel(t *testing.T, c config.Config) *Model {
	t.Helper()
	root := t.TempDir()
	paths := config.Paths{Config: filepath.Join(root, "config.yaml"), State: filepath.Join(root, "state")}
	c.OutputDir = filepath.Join(root, "out")
	m := New(t.Context(), site.NewWithDownloadLimits(nil, 0, c.SiteDownloadConcurrency, c.SourceDownloadConcurrency), c, paths)
	if c.FDSP == "" {
		m.closeCredential()
	}
	return m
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

func TestStartupCredentialPromptWithConfiguredServer(t *testing.T) {
	for _, fdsp := range []string{"", grant(time.Now().Add(-time.Minute))} {
		cfg := config.Defaults()
		cfg.FDSP = fdsp
		if m := New(t.Context(), nil, cfg, config.Paths{}); m.displayPage() != credential {
			t.Fatal("missing or expired credential should open the startup prompt by default")
		}

		cfg.CFBypassForScrapingServer = "https://example.test"
		m := New(t.Context(), nil, cfg, config.Paths{})
		if m.displayPage() != menu {
			t.Fatal("configured server should leave the startup prompt closed")
		}
		m.Update(key('u'))
		if m.displayPage() != credential {
			t.Fatal("u should still open the credential prompt")
		}
	}
}

func TestCredentialPromptMasksUpdatesAndResumes(t *testing.T) {
	cfg := config.Defaults()
	cfg.FDSP = grant(time.Now().Add(-time.Minute))
	m := testModel(t, cfg)
	if m.displayPage() != credential {
		t.Fatal("expired grant did not open prompt")
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, credentialAlbumURL) || !strings.Contains(view, "开发者工具") || !strings.Contains(view, "本地存储") {
		t.Fatal("missing browser instructions on the credential prompt")
	}
	m.Update(key(tea.KeyEsc))
	if m.displayPage() != menu {
		t.Fatal("Esc did not return to the menu")
	}
	task := download.Task{Track: site.Track{Source: site.Qobuz, ID: "1", Title: "曲目"}}
	m.queue.items = []queueItem{{title: "曲目", output: m.cfg.OutputDir, tracks: []queueTrack{{task: task, state: downloading}}}}
	m.queue.runID = 1
	m.queue.runs = map[trackKey]downloadRun{{job: 0}: {id: 1, group: 1, grant: m.cfg.FDSP}}
	m.handleWorker(workerEvent{id: 1, err: site.ErrCredential})
	if m.displayPage() != menu || m.queue.items[0].state() != needsGrant {
		t.Fatal("credential failure should pause the job in the queue and keep focus")
	}
	m.Update(key('u'))
	valid := grant(time.Now().Add(time.Minute))
	m.Update(tea.PasteMsg{Content: valid})
	if strings.Contains(m.View().Content, valid) || !strings.Contains(m.View().Content, "••") {
		t.Fatal("credential was not masked")
	}
	_, next := m.Update(key(tea.KeyEnter))
	if next == nil || m.displayPage() != menu || len(m.queue.runs) != 1 || m.queue.items[0].finished() != 0 {
		t.Fatal("saved credential did not resume same track")
	}
	run := m.queue.runs[trackKey{job: 0}]
	run.cancel()
	_ = nextEvent(run.events)()
	saved, err := config.Load(m.paths.Config)
	if err != nil || saved.FDSP != valid {
		t.Fatalf("failed to persist grant: %v", err)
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
	if !strings.Contains(lines[1], "fd_sp 有效至") || !strings.Contains(lines[1], "下载目录") ||
		!strings.Contains(lines[1], "剩余解析额度 98") {
		t.Fatalf("settings split across lines: %q", lines)
	}
	for _, hint := range []string{"Enter 确认", "u 更新凭证", "d 下载目录", "q/Ctrl+C 退出"} {
		if !strings.Contains(lines[len(lines)-1], hint) {
			t.Fatalf("shortcut %q missing from footer: %q", hint, lines)
		}
	}
	if !strings.HasPrefix(lines[2], "▶ ") {
		t.Fatalf("the home selection has no prominent arrow: %q", lines[2])
	}
}

func TestHomeShortcuts(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = menu
	m.Update(key(tea.KeyEnd))
	if m.itemCount() != 5 || m.cursor != 4 {
		t.Fatal("home menu includes entries other than catalog navigation")
	}
	m.Update(key('u'))
	if m.displayPage() != credential {
		t.Fatal("u did not open the credential prompt")
	}
	m.Update(key(tea.KeyEsc))
	m.Update(key('d'))
	if m.page != directory || string(m.input.value) != m.cfg.OutputDir {
		t.Fatal("d did not open the directory prompt")
	}
	m.Update(tea.KeyPressMsg(tea.Key{Code: 'u', Mod: tea.ModCtrl}))
	m.Update(tea.PasteMsg{Content: "./downloads"})
	m.Update(key(tea.KeyEnter))
	if saved, err := config.Load(m.paths.Config); err != nil || saved.OutputDir != "./downloads" {
		t.Fatalf("directory settings changed the configured prefix: %q, %v", saved.OutputDir, err)
	}
	_, cmd := m.Update(key('q'))
	if cmd == nil {
		t.Fatal("q did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not send a quit message")
	}
}

func TestExitShortcutsOnEveryPage(t *testing.T) {
	for _, p := range []page{query, tracks, albums, albumTracks, formats, directory, loading, credential, queuePage} {
		for _, shortcut := range []tea.KeyPressMsg{key('q'), tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})} {
			m := testModel(t, config.Defaults())
			m.page, m.queue.open, m.credentialOpen = p, p == queuePage, p == credential
			_, cmd := m.Update(shortcut)
			if !m.quitting || cmd == nil {
				t.Fatalf("%s did not exit on page %d", shortcut, p)
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatalf("%s did not send a quit message on page %d", shortcut, p)
			}
		}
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
