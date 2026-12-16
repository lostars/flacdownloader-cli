package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/metadata"
	"flacdownloader/internal/site"
)

func sampleCoverImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w-1)),
				G: uint8((y * 255) / max(1, h-1)),
				B: 180,
				A: 255,
			})
		}
	}
	return img
}

func sampleCoverPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, sampleCoverImage(w, h)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDetectCoverMode(t *testing.T) {
	makeLookup := func(env map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok
		}
	}
	cases := []struct {
		name string
		env  map[string]string
		want coverMode
	}{
		{"NO_COLOR disables cover", map[string]string{"NO_COLOR": "1", "TERM_PROGRAM": "ghostty"}, coverNone},
		{"Ghostty TERM_PROGRAM", map[string]string{"TERM_PROGRAM": "ghostty"}, coverKitty},
		{"Ghostty resources dir", map[string]string{"GHOSTTY_RESOURCES_DIR": "/Applications/Ghostty.app"}, coverKitty},
		{"Ghostty TERM", map[string]string{"TERM": "xterm-ghostty"}, coverKitty},
		{"Kitty window id", map[string]string{"KITTY_WINDOW_ID": "1"}, coverKitty},
		{"Ghostty inside tmux falls back to half-block", map[string]string{"TERM_PROGRAM": "ghostty", "TMUX": "/tmp/tmux-1000/default,1,0"}, coverHalfBlock},
		{"Termux uses half-block", map[string]string{"TERM": "xterm-256color", "PREFIX": "/data/data/com.termux/files/usr"}, coverHalfBlock},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectCoverModeEnv(makeLookup(tc.env)); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCoverBoxAndRenderers(t *testing.T) {
	cols, rows := coverBox(45, 25, 600, 600, 2.0)
	if cols != 18 || rows != 9 {
		t.Fatalf("square coverBox = (%d, %d), want (18, 9)", cols, rows)
	}
	if c, r := coverBox(16, 25, 600, 600, 2.0); c != 0 || r != 0 {
		t.Fatalf("narrow pane should disable cover: (%d, %d)", c, r)
	}
	if c, r := coverBox(45, 12, 600, 600, 2.0); c != 0 || r != 0 {
		t.Fatalf("short pane should disable cover: (%d, %d)", c, r)
	}

	img := sampleCoverImage(64, 64)
	half := renderHalfBlock(img, 16, 8)
	if len(half) != 8 {
		t.Fatalf("half-block rows = %d, want 8", len(half))
	}
	for i, line := range half {
		if w := ansi.StringWidth(line); w != 16 {
			t.Fatalf("half-block row %d width = %d, want 16", i, w)
		}
		if !strings.Contains(line, "▀") || !strings.Contains(line, "\x1b[38;2;") || !strings.Contains(line, ";48;2;") {
			t.Fatalf("half-block row %d missing truecolor half-block: %q", i, line)
		}
	}

	pngBytes, err := encodeKittyPNG(img)
	if err != nil || len(pngBytes) == 0 {
		t.Fatalf("encodeKittyPNG failed: %v", err)
	}
	tx := kittyTransmitPNG(42, 16, 8, pngBytes)
	if !strings.Contains(tx, "\x1b_Ga=t,f=100,t=d,i=42,q=2,m=") ||
		!strings.HasSuffix(tx, "\x1b_Ga=p,U=1,i=42,c=16,r=8,q=2\x1b\\") {
		t.Fatalf("unexpected kitty transmit sequence: %q", tx[:min(len(tx), 120)])
	}
	urls := previewCoverURLs("https://static.qobuz.com/images/covers/87/70/0886443927087_org.jpg")
	if len(urls) != 3 || !strings.HasSuffix(urls[0], "_300.jpg") || !strings.HasSuffix(urls[1], "_600.jpg") || !strings.HasSuffix(urls[2], "_org.jpg") {
		t.Fatalf("unexpected Qobuz previewCoverURLs: %v", urls)
	}
	tidalURLs := previewCoverURLs("https://resources.tidal.com/images/33d8b62e/570d/4777/8728/112778c76230/640x640.jpg")
	if len(tidalURLs) != 2 || !strings.HasSuffix(tidalURLs[0], "/320x320.jpg") || !strings.HasSuffix(tidalURLs[1], "/640x640.jpg") {
		t.Fatalf("unexpected TIDAL previewCoverURLs: %v", tidalURLs)
	}
	deezerURLs := previewCoverURLs("https://cdn-images.dzcdn.net/images/cover/52d6ddaa83895df737960adbe8966f13/1000x1000-000000-80-0-0.jpg")
	if len(deezerURLs) != 2 || !strings.Contains(deezerURLs[0], "/250x250-000000-80-0-0.jpg") || !strings.Contains(deezerURLs[1], "/1000x1000-000000-80-0-0.jpg") {
		t.Fatalf("unexpected Deezer previewCoverURLs: %v", deezerURLs)
	}
	del := kittyDelete(42)
	if del != "\x1b_Ga=d,d=I,i=42,q=2\x1b\\" {
		t.Fatalf("unexpected kitty delete sequence: %q", del)
	}
	ph := kittyPlaceholderLines(42, 16, 8)
	if len(ph) != 8 {
		t.Fatalf("placeholder rows = %d, want 8", len(ph))
	}
	for i, line := range ph {
		if w := ansi.StringWidth(line); w != 16 {
			t.Fatalf("placeholder row %d width = %d, want 16", i, w)
		}
		if !strings.HasPrefix(line, "\x1b[38;5;42m") || !strings.ContainsRune(line, kittyPlaceholderRune) {
			t.Fatalf("placeholder row %d malformed: %q", i, line)
		}
	}
}

func TestAlbumCoverPreviewKittyAndHalfBlockLifecycle(t *testing.T) {
	pngData := sampleCoverPNG(t, 64, 64)
	img, err := decodeCoverImage(pngData)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("Ghostty Kitty placeholder upload and delete", func(t *testing.T) {
		t.Setenv("TERM_PROGRAM", "ghostty")
		t.Setenv("TMUX", "")
		t.Setenv("NO_COLOR", "")
		// Unset NO_COLOR cleanly since LookupEnv treats empty string as set.
		m := testModel(t, config.Defaults())
		m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
		m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
		m.page = albumTracks
		m.album = site.Album{
			ID: "a1", Title: "Discovery", Cover: "https://covers.example/1.png",
			Tracks: []site.Track{{ID: "1", Title: "One More Time", Artist: "Daft Punk"}},
		}
		m.selected = map[int]bool{0: true}

		_, cmd := m.Update(coverLoaded{url: m.album.Cover, img: img, pngData: pngData})
		if m.cover.pendingKittyID < 16 || m.cover.kittyID != 0 || cmd == nil {
			t.Fatalf("expected staged Kitty upload before placeholder draw, pending=%d active=%d cmd=%v",
				m.cover.pendingKittyID, m.cover.kittyID, cmd)
		}
		// Before coverUploaded arrives, placeholders must not be drawn yet (prevents Ghostty race).
		if strings.ContainsRune(m.View().Content, kittyPlaceholderRune) {
			t.Fatalf("placeholders drawn before Kitty image transmission finished")
		}
		m.Update(coverUploaded{
			url:  m.album.Cover,
			id:   m.cover.pendingKittyID,
			cols: m.cover.pendingKittyCols,
			rows: m.cover.pendingKittyRows,
		})
		if m.cover.kittyID < 16 || m.cover.pendingKittyID != 0 {
			t.Fatalf("expected active Kitty cover after upload, active=%d pending=%d", m.cover.kittyID, m.cover.pendingKittyID)
		}
		view := m.View().Content
		if !strings.ContainsRune(view, kittyPlaceholderRune) {
			t.Fatalf("album detail view missing Kitty placeholder runes")
		}
		// Going back from albumTracks clears the Kitty image from terminal memory.
		_, backCmd := m.Update(key(tea.KeyEsc))
		if m.cover.kittyID != 0 || m.cover.pendingKittyID != 0 || backCmd == nil {
			t.Fatalf("leaving albumTracks did not clear Kitty cover: kittyID=%d pending=%d cmd=%v",
				m.cover.kittyID, m.cover.pendingKittyID, backCmd)
		}
	})

	t.Run("Termux half-block renders on wide and hides on narrow", func(t *testing.T) {
		t.Setenv("TERM_PROGRAM", "")
		t.Setenv("GHOSTTY_RESOURCES_DIR", "")
		t.Setenv("KITTY_WINDOW_ID", "")
		t.Setenv("TERM", "xterm-256color")
		m := testModel(t, config.Defaults())
		m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
		m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
		m.page = albumTracks
		m.album = site.Album{
			ID: "a1", Title: "Discovery", Cover: "https://covers.example/1.png",
			Tracks: []site.Track{{ID: "1", Title: "One More Time", Artist: "Daft Punk"}},
		}
		m.selected = map[int]bool{0: true}

		_, renderCmd := m.Update(coverLoaded{url: m.album.Cover, img: img})
		runCoverRenderCmds(m, renderCmd)
		wide := m.View().Content
		if !strings.Contains(wide, "▀") {
			t.Fatalf("wide Termux album detail missing half-block cover")
		}
		// Narrow screen collapses split pane and hides cover cleanly.
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		narrow := m.View().Content
		if strings.Contains(narrow, "▀") {
			t.Fatalf("narrow album detail should hide cover")
		}
	})
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestKittyTransmitPrecedesPlaceholdersInProgram(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "ghostty")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")

	pngData := sampleCoverPNG(t, 64, 64)
	img, err := decodeCoverImage(pngData)
	if err != nil {
		t.Fatal(err)
	}

	m := testModel(t, config.Defaults())
	m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
	m.page = albumTracks
	m.album = site.Album{
		ID: "a1", Title: "Discovery", Cover: "https://covers.example/1.png",
		Tracks: []site.Track{{ID: "1", Title: "One More Time", Artist: "Daft Punk"}},
	}
	m.selected = map[int]bool{0: true}

	var out lockedBuffer
	var in bytes.Buffer
	p := tea.NewProgram(m,
		tea.WithOutput(&out),
		tea.WithInput(&in),
		tea.WithWindowSize(150, 30),
		tea.WithColorProfile(colorprofile.TrueColor),
	)
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	time.Sleep(40 * time.Millisecond)
	p.Send(coverLoaded{url: m.album.Cover, img: img, pngData: pngData})
	time.Sleep(80 * time.Millisecond)
	p.Quit()
	if err := <-done; err != nil {
		t.Fatalf("program error: %v", err)
	}
	stream := out.String()
	placeIdx := strings.Index(stream, "\x1b_Ga=p,U=1,")
	phIdx := strings.IndexRune(stream, kittyPlaceholderRune)
	if placeIdx < 0 || phIdx < 0 {
		t.Fatalf("expected both Kitty placement and placeholders in stream (placeIdx=%d phIdx=%d)", placeIdx, phIdx)
	}
	if placeIdx > phIdx {
		t.Fatalf("Kitty placement (%d) emitted after placeholder (%d)", placeIdx, phIdx)
	}
}

func TestSearchListCoverPreviewDebounceAndReuse(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "ghostty")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")

	pngA := sampleCoverPNG(t, 64, 64)
	imgA, err := decodeCoverImage(pngA)
	if err != nil {
		t.Fatal(err)
	}
	pngB := sampleCoverPNG(t, 64, 64)
	imgB, err := decodeCoverImage(pngB)
	if err != nil {
		t.Fatal(err)
	}

	m := testModel(t, config.Defaults())
	m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
	m.loading = true
	m.requestID = 1

	// Loading album search results starts fetching cover for first album immediately.
	m.Update(loaded{
		id:   1,
		dest: albums,
		albums: []site.Album{
			{ID: "a1", Title: "Album One", Artist: "Artist A", Cover: "https://covers.example/a1.png"},
			{ID: "a2", Title: "Album Two", Artist: "Artist B", Cover: "https://covers.example/a2.png"},
		},
		advance: 2,
	})
	if m.cover.loadingURL != "https://covers.example/a1.png" {
		t.Fatalf("expected immediate cover fetch for first album, loadingURL=%q", m.cover.loadingURL)
	}

	// Deliver and stage Album One cover.
	m.Update(coverLoaded{url: "https://covers.example/a1.png", img: imgA, pngData: pngA})
	idA := m.cover.pendingKittyID
	m.Update(coverUploaded{url: "https://covers.example/a1.png", id: idA, cols: m.cover.pendingKittyCols, rows: m.cover.pendingKittyRows})
	if !strings.ContainsRune(m.View().Content, kittyPlaceholderRune) {
		t.Fatalf("album list view missing Kitty cover for Album One")
	}

	// Moving cursor to Album Two hides Album One's cover immediately and schedules debounce (not immediate fetch).
	seqBefore := m.cover.debounceSeq
	_, moveCmd := m.Update(key('j'))
	if moveCmd == nil || m.cover.debounceSeq <= seqBefore {
		t.Fatalf("expected debounced cover trigger on cursor move, seq=%d->%d cmd=%v", seqBefore, m.cover.debounceSeq, moveCmd)
	}
	if m.cover.loadingURL == "https://covers.example/a2.png" {
		t.Fatalf("uncached list cover should be debounced, not fetched immediately")
	}
	if strings.ContainsRune(m.View().Content, kittyPlaceholderRune) {
		t.Fatalf("stale Album One cover should not remain visible on Album Two")
	}

	// Stale debounce tick is ignored; matching debounce tick starts fetch.
	m.Update(coverDebounce{seq: seqBefore, url: "https://covers.example/a2.png"})
	if m.cover.loadingURL == "https://covers.example/a2.png" {
		t.Fatalf("stale debounce seq should be ignored")
	}
	m.Update(coverDebounce{seq: m.cover.debounceSeq, url: "https://covers.example/a2.png"})
	if m.cover.loadingURL != "https://covers.example/a2.png" {
		t.Fatalf("matching debounce tick did not start cover fetch")
	}

	// Deliver Album Two cover -> uploads with a fresh Kitty ID even if dimensions match Album One.
	m.Update(coverLoaded{url: "https://covers.example/a2.png", img: imgB, pngData: pngB})
	if m.cover.pendingKittyID == 0 || m.cover.pendingKittyID == idA || m.cover.pendingKittyURL != "https://covers.example/a2.png" {
		t.Fatalf("expected new Kitty upload for Album Two, pendingID=%d idA=%d url=%q", m.cover.pendingKittyID, idA, m.cover.pendingKittyURL)
	}
	idB := m.cover.pendingKittyID
	m.Update(coverUploaded{url: "https://covers.example/a2.png", id: idB, cols: m.cover.pendingKittyCols, rows: m.cover.pendingKittyRows})
	if !strings.ContainsRune(m.View().Content, kittyPlaceholderRune) {
		t.Fatalf("album list view missing Kitty cover for Album Two")
	}

	// Opening Album Two into albumTracks reuses the already-uploaded Kitty cover with zero re-upload.
	m.loading = true
	m.requestID = 2
	_, openCmd := m.Update(loaded{
		id:   2,
		dest: albumTracks,
		album: site.Album{
			ID: "a2", Title: "Album Two", Artist: "Artist B", Cover: "https://covers.example/a2.png",
			Tracks: []site.Track{{ID: "t1", Title: "Track 1", Artist: "Artist B"}},
		},
	})
	_ = openCmd
	if m.cover.kittyID != idB || m.cover.pendingKittyID != 0 {
		t.Fatalf("expected albumTracks to reuse existing Kitty cover id=%d, got active=%d pending=%d", idB, m.cover.kittyID, m.cover.pendingKittyID)
	}

	// Track search results with a CoverCache hit skip debounce and fetch immediately.
	cov, err := metadata.ReadCover(pngA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.covers.Get(context.Background(), "https://covers.example/t2.png", func(context.Context) (metadata.Cover, error) {
		return cov, nil
	}); err != nil {
		t.Fatal(err)
	}
	m.page = tracks
	m.cursor = 0
	m.tracks = []site.Track{
		{ID: "1", Title: "Track One", Cover: "https://covers.example/t1.png"},
		{ID: "2", Title: "Track Two", Cover: "https://covers.example/t2.png"},
	}
	m.Update(key('j'))
	if m.cover.loadingURL != "https://covers.example/t2.png" {
		t.Fatalf("cached track cover should bypass debounce and load immediately, loadingURL=%q", m.cover.loadingURL)
	}
}

func TestSSHTerminalVersionUpgradesHalfBlockToKitty(t *testing.T) {
	// Simulate SSH session to remote server (e.g., Synology NAS) where Ghostty env vars are stripped.
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	pngData := sampleCoverPNG(t, 64, 64)
	img, err := decodeCoverImage(pngData)
	if err != nil {
		t.Fatal(err)
	}

	m := testModel(t, config.Defaults())
	m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
	m.page = albumTracks
	m.album = site.Album{
		ID: "a1", Title: "Discovery", Cover: "https://covers.example/ssh.png",
		Tracks: []site.Track{{ID: "1", Title: "One More Time", Artist: "Daft Punk"}},
	}
	m.selected = map[int]bool{0: true}

	// Before XTVERSION reply arrives, SSH env falls back to half-block.
	if m.coverMode() != coverHalfBlock {
		t.Fatalf("expected coverHalfBlock before XTVERSION, got %v", m.coverMode())
	}
	_, renderCmd := m.Update(coverLoaded{url: m.album.Cover, img: img})
	runCoverRenderCmds(m, renderCmd)
	if !strings.Contains(m.View().Content, "▀") {
		t.Fatalf("expected half-block cover before XTVERSION reply")
	}

	// Non-Kitty XTVERSION (e.g. WezTerm) stays in half-block mode.
	m.Update(tea.TerminalVersionMsg{Name: "WezTerm 20240203"})
	if m.coverMode() != coverHalfBlock {
		t.Fatalf("WezTerm should not trigger Kitty placeholder mode, got %v", m.coverMode())
	}

	// Ghostty XTVERSION reply over SSH upgrades immediately to Kitty mode, encodes PNG asynchronously, and stages upload.
	_, cmd := m.Update(tea.TerminalVersionMsg{Name: "ghostty 1.4.0"})
	runCoverRenderCmds(m, cmd)
	if m.coverMode() != coverKitty || m.cover.pendingKittyID < 16 {
		t.Fatalf("Ghostty XTVERSION did not upgrade cover to Kitty: mode=%v pendingID=%d",
			m.coverMode(), m.cover.pendingKittyID)
	}
	m.Update(coverUploaded{
		url:  m.album.Cover,
		id:   m.cover.pendingKittyID,
		cols: m.cover.pendingKittyCols,
		rows: m.cover.pendingKittyRows,
	})
	if !strings.ContainsRune(m.View().Content, kittyPlaceholderRune) {
		t.Fatalf("upgraded SSH cover missing Kitty placeholder runes")
	}
}

func TestSSHAnsiColorProfileUpgradesToTrueColorForKitty(t *testing.T) {
	// Simulate Synology SSH where TERM=xterm (16-color colorprofile.ANSI) and
	// TERM_PROGRAM/COLORTERM/GHOSTTY_RESOURCES_DIR are stripped.
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("COLORTERM", "")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")

	pngData := sampleCoverPNG(t, 64, 64)
	img, err := decodeCoverImage(pngData)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name             string
		loadBeforeDetect bool
	}{
		{name: "XTVERSION before coverLoaded", loadBeforeDetect: false},
		{name: "coverLoaded before XTVERSION", loadBeforeDetect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testModel(t, config.Defaults())
			m.theme = newTheme(false)
			m.page = albumTracks
			m.album = site.Album{
				ID: "a1", Title: "November's Chopin", Cover: "https://covers.example/synology.png",
				Tracks: []site.Track{{ID: "1", Title: "Nocturne", Artist: "Jay Chou"}},
			}
			m.selected = map[int]bool{0: true}

			var out lockedBuffer
			var in bytes.Buffer
			p := tea.NewProgram(m,
				tea.WithOutput(&out),
				tea.WithInput(&in),
				tea.WithWindowSize(150, 30),
				tea.WithColorProfile(colorprofile.ANSI),
			)
			done := make(chan error, 1)
			go func() {
				_, err := p.Run()
				done <- err
			}()
			time.Sleep(40 * time.Millisecond)
			if tc.loadBeforeDetect {
				p.Send(coverLoaded{url: m.album.Cover, img: img, pngData: pngData})
				time.Sleep(40 * time.Millisecond)
				p.Send(tea.TerminalVersionMsg{Name: "ghostty 1.4.0"})
			} else {
				p.Send(tea.TerminalVersionMsg{Name: "ghostty 1.4.0"})
				time.Sleep(40 * time.Millisecond)
				p.Send(coverLoaded{url: m.album.Cover, img: img, pngData: pngData})
			}
			time.Sleep(100 * time.Millisecond)
			p.Quit()
			if err := <-done; err != nil {
				t.Fatalf("program error: %v", err)
			}

			stream := out.String()
			placeIdx := strings.Index(stream, "\x1b_Ga=p,U=1,i=16,")
			fgIdx := strings.Index(stream, "38;5;16")
			phIdx := strings.IndexRune(stream, kittyPlaceholderRune)
			if placeIdx < 0 || fgIdx < 0 || phIdx < 0 {
				t.Fatalf("expected Kitty placement, preserved 38;5;16 image ID, and placeholders in stream (placeIdx=%d fgIdx=%d phIdx=%d)",
					placeIdx, fgIdx, phIdx)
			}
			if placeIdx > phIdx {
				t.Fatalf("Kitty placement (%d) emitted after placeholder (%d)", placeIdx, phIdx)
			}
			if fgIdx > phIdx {
				t.Fatalf("expected 38;5;16 foreground SGR (%d) before placeholder rune (%d)", fgIdx, phIdx)
			}
		})
	}
}

func TestPreviewArtCacheInstantHitAndStaleFetchCancel(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "ghostty")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")

	pngA := sampleCoverPNG(t, 64, 64)
	imgA, err := decodeCoverImage(pngA)
	if err != nil {
		t.Fatal(err)
	}

	m := testModel(t, config.Defaults())
	m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
	m.page = tracks
	m.tracks = []site.Track{
		{ID: "1", Title: "One", Cover: "https://covers.example/1.jpg"},
		{ID: "2", Title: "Two", Cover: "https://covers.example/2.jpg"},
		{ID: "3", Title: "Three", Cover: "https://covers.example/3.jpg"},
		{ID: "4", Title: "Four", Cover: "https://covers.example/4.jpg"},
	}

	// Neighbor prefetch targets cursor+1, cursor+2, cursor-1.
	m.cursor = 1
	neighbors := m.neighborCoverURLs()
	if len(neighbors) != 3 || neighbors[0] != "https://covers.example/3.jpg" ||
		neighbors[1] != "https://covers.example/4.jpg" || neighbors[2] != "https://covers.example/1.jpg" {
		t.Fatalf("unexpected neighborCoverURLs: %v", neighbors)
	}

	// Moving away from an in-flight fetch cancels its context immediately.
	m.cursor = 0
	m.fetchCover("https://covers.example/1.jpg")
	canceled := false
	origCancel := m.cover.fetchCancel
	m.cover.fetchCancel = func() {
		canceled = true
		origCancel()
	}
	m.Update(key('j'))
	if !canceled || m.cover.loadingURL != "" {
		t.Fatalf("moving cursor should cancel stale cover fetch: canceled=%v loadingURL=%q", canceled, m.cover.loadingURL)
	}

	// Pre-populated previewArtCache renders synchronously with zero loadingURL/debounce delay.
	m.cover.cache.put("https://covers.example/1.jpg", previewArt{img: imgA, pngData: pngA})
	m.Update(key('k'))
	if m.cover.loadingURL != "" || m.cover.url != "https://covers.example/1.jpg" || m.cover.pendingKittyID < 16 {
		t.Fatalf("expected instant previewArtCache hit: loadingURL=%q url=%q pendingID=%d",
			m.cover.loadingURL, m.cover.url, m.cover.pendingKittyID)
	}
}
