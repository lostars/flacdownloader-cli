package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
)

func TestQueueRevealShortcut(t *testing.T) {
	// Ensure deterministic desktop/non-SSH environment (including headless Linux CI).
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("SSH_CLIENT", "")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "")

	m := testModel(t, config.Defaults())
	m.queue.open = true
	m.queue.sched.AddJob(queueItem{
		Title:  "Song",
		Tracks: []queueTrack{{State: completed}},
	}, true)
	m.queue.cursor = 0

	// 1. Unsaved path -> friendly toast.
	m.Update(key('o'))
	if !strings.Contains(m.note, "尚无已保存路径") {
		t.Fatalf("o without saved path got note=%q", m.note)
	}

	// 2. Non-existent path -> file missing toast.
	m.queue.sched.Jobs[0].Last.Path = filepath.Join(t.TempDir(), "missing.flac")
	m.note = ""
	m.Update(key('o'))
	if !strings.Contains(m.note, "已不存在") {
		t.Fatalf("o with missing file got note=%q", m.note)
	}

	// 3. Existing file -> invokes revealFileFn and reports result via revealResult.
	saved := filepath.Join(t.TempDir(), "song.flac")
	if err := os.WriteFile(saved, []byte("flac"), 0600); err != nil {
		t.Fatal(err)
	}
	m.queue.sched.Jobs[0].Last.Path = saved

	var gotPath string
	var gotDir bool
	prevFn := revealFileFn
	revealFileFn = func(_ context.Context, path string, isDir bool) error {
		gotPath, gotDir = path, isDir
		return nil
	}
	t.Cleanup(func() { revealFileFn = prevFn })

	_, cmd := m.Update(key('o'))
	if cmd == nil {
		t.Fatal("expected reveal cmd")
	}
	var runReveal func(tea.Cmd)
	runReveal = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				runReveal(sub)
			}
			return
		}
		if res, ok := msg.(revealResult); ok {
			m.Update(res)
		}
	}
	runReveal(cmd)
	if gotPath != saved || gotDir {
		t.Fatalf("revealFileFn got (%q, %v), want (%q, false)", gotPath, gotDir, saved)
	}
	if !strings.Contains(m.note, "已在文件管理器中定位") {
		t.Fatalf("expected opened toast, got %q", m.note)
	}

	// 4. Reveal failure degrades gracefully and suggests y.
	revealFileFn = func(_ context.Context, _ string, _ bool) error {
		return errors.New("no launcher")
	}
	_, cmd = m.Update(key('o'))
	runReveal(cmd)
	if !strings.Contains(m.note, "打开目录失败") || !strings.Contains(m.note, "y") {
		t.Fatalf("expected fallback toast on error, got %q", m.note)
	}

	// 5. Remote SSH session degrades cleanly without calling revealFileFn.
	t.Setenv("SSH_CONNECTION", "1.2.3.4 12345 5.6.7.8 22")
	called := false
	revealFileFn = func(_ context.Context, _ string, _ bool) error {
		called = true
		return nil
	}
	m.note = ""
	m.Update(key('o'))
	if called || !strings.Contains(m.note, "SSH") {
		t.Fatalf("SSH session should degrade cleanly: called=%v note=%q", called, m.note)
	}
}

func TestWindowsExplorerCmdLine(t *testing.T) {
	fileCmd := windowsExplorerCmdLine(`C:\Users\me\Music\Artist A, Artist B - Song Name.flac`, false)
	wantFile := `explorer.exe /select,"C:\Users\me\Music\Artist A, Artist B - Song Name.flac"`
	if fileCmd != wantFile {
		t.Fatalf("file cmdline = %q, want %q", fileCmd, wantFile)
	}
	dirCmd := windowsExplorerCmdLine(`C:\Users\me\Music\Artist A, Artist B - Album`, true)
	wantDir := `explorer.exe "C:\Users\me\Music\Artist A, Artist B - Album"`
	if dirCmd != wantDir {
		t.Fatalf("dir cmdline = %q, want %q", dirCmd, wantDir)
	}
}
