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
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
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
		{"iTerm2 TERM_PROGRAM", map[string]string{"TERM_PROGRAM": "iTerm.app"}, coverITerm2},
		{"iTerm2 session id", map[string]string{"ITERM_SESSION_ID": "w0t0p0:123"}, coverITerm2},
		{"WezTerm TERM_PROGRAM", map[string]string{"TERM_PROGRAM": "WezTerm"}, coverITerm2},
		{"iTerm2 inside tmux falls back to unsupported", map[string]string{"TERM_PROGRAM": "iTerm.app", "TMUX": "/tmp/tmux-1000/default,1,0"}, coverUnsupported},
		{"Ghostty inside tmux falls back to unsupported", map[string]string{"TERM_PROGRAM": "ghostty", "TMUX": "/tmp/tmux-1000/default,1,0"}, coverUnsupported},
		{"Termux uses unsupported notice before DA1", map[string]string{"TERM": "xterm-256color", "PREFIX": "/data/data/com.termux/files/usr"}, coverUnsupported},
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
	// Alpha-weighted NRGBA downscale preserves transparency instead of blending transparent RGB as opaque.
	nrgba := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	nrgba.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	nrgba.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 255, B: 0, A: 0})
	nrgba.SetNRGBA(0, 1, color.NRGBA{R: 0, G: 255, B: 0, A: 0})
	nrgba.SetNRGBA(1, 1, color.NRGBA{R: 0, G: 255, B: 0, A: 0})
	scaled := resizeBox(nrgba, 1, 1)
	px := scaled.RGBAAt(0, 0)
	if px.G != 0 || px.R == 0 || px.A != 64 {
		t.Fatalf("NRGBA alpha-weighted resize = %+v, want G=0, R>0, A=64", px)
	}

	img := sampleCoverImage(64, 64)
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

func TestAlbumCoverPreviewKittyAndUnsupportedNoticeLifecycle(t *testing.T) {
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

	t.Run("Unsupported terminal shows i18n notice without half-block mosaic", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM_PROGRAM", "")
		t.Setenv("GHOSTTY_RESOURCES_DIR", "")
		t.Setenv("KITTY_WINDOW_ID", "")
		t.Setenv("ITERM_SESSION_ID", "")
		t.Setenv("WEZTERM_EXECUTABLE", "")
		t.Setenv("TERMUX_VERSION", "")
		t.Setenv("PREFIX", "")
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

		// Sync does not fetch covers on unsupported terminals.
		m.syncActiveCover(false)
		if m.cover.loadingURL != "" {
			t.Fatalf("unsupported terminal should not fetch cover, loadingURL=%q", m.cover.loadingURL)
		}
		wantNotice := i18n.T("Cover preview is not supported in this terminal", "当前终端不支持封面图片预览")
		wide := ansi.Strip(m.View().Content)
		if strings.Contains(wide, "▀") {
			t.Fatalf("unsupported terminal should not render half-block mosaic")
		}
		if !strings.Contains(wide, wantNotice) {
			t.Fatalf("wide unsupported album detail missing notice %q:\n%s", wantNotice, wide)
		}
		// Narrow list hides preview pane (and notice), while detailPage shows the notice.
		m.Update(tea.WindowSizeMsg{Width: 56, Height: 26})
		narrow := ansi.Strip(m.View().Content)
		if strings.Contains(narrow, wantNotice) {
			t.Fatalf("narrow album list should not show preview notice")
		}
		m.page = detailPage
		m.detailBack = albumTracks
		detail := ansi.Strip(m.View().Content)
		if !strings.Contains(detail, wantNotice) {
			t.Fatalf("narrow detailPage missing unsupported notice %q:\n%s", wantNotice, detail)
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

func TestSSHTerminalVersionUpgradesUnsupportedToKitty(t *testing.T) {
	// Simulate SSH session to remote server (e.g., Synology NAS) where Ghostty env vars are stripped.
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("ITERM_SESSION_ID", "")
	t.Setenv("WEZTERM_EXECUTABLE", "")
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", "")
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

	// Before XTVERSION reply arrives, SSH env starts in coverUnsupported and shows the notice.
	if m.coverMode() != coverUnsupported {
		t.Fatalf("expected coverUnsupported before XTVERSION, got %v", m.coverMode())
	}
	_, renderCmd := m.Update(coverLoaded{url: m.album.Cover, img: img})
	runCoverRenderCmds(m, renderCmd)
	wantNotice := i18n.T("Cover preview is not supported in this terminal", "当前终端不支持封面图片预览")
	if !strings.Contains(ansi.Strip(m.View().Content), wantNotice) {
		t.Fatalf("expected unsupported notice before XTVERSION reply")
	}

	// Non-graphics XTVERSION (e.g. Alacritty) stays in unsupported mode.
	m.Update(tea.TerminalVersionMsg{Name: "alacritty 0.13.0"})
	if m.coverMode() != coverUnsupported {
		t.Fatalf("Alacritty should stay in unsupported mode, got %v", m.coverMode())
	}

	// WezTerm XTVERSION upgrades to iTerm2 inline protocol (not Kitty Unicode placeholders).
	_, wezCmd := m.Update(tea.TerminalVersionMsg{Name: "WezTerm 20240203"})
	runCoverRenderCmds(m, wezCmd)
	if m.coverMode() != coverITerm2 || m.cover.rawMode != coverITerm2 {
		t.Fatalf("WezTerm should upgrade to iTerm2 mode, got mode=%v rawMode=%v", m.coverMode(), m.cover.rawMode)
	}

	// Ghostty XTVERSION reply over SSH upgrades immediately to Kitty mode, clears raw state, and stages upload.
	_, cmd := m.Update(tea.TerminalVersionMsg{Name: "ghostty 1.4.0"})
	runCoverRenderCmds(m, cmd)
	if m.coverMode() != coverKitty || m.cover.pendingKittyID < 16 || m.cover.rawURL != "" {
		t.Fatalf("Ghostty XTVERSION did not upgrade cover to Kitty cleanly: mode=%v pendingID=%d rawURL=%q",
			m.coverMode(), m.cover.pendingKittyID, m.cover.rawURL)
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
	t.Setenv("ITERM_SESSION_ID", "")
	t.Setenv("WEZTERM_EXECUTABLE", "")
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", "")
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

func collectRawOutput(cmd tea.Cmd) []string {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch msg := msg.(type) {
	case tea.RawMsg:
		return []string{msg.Msg.(string)}
	case tea.BatchMsg:
		var out []string
		for _, sub := range msg {
			out = append(out, collectRawOutput(sub)...)
		}
		return out
	default:
		return nil
	}
}

func TestDetailPageCoverBoxSizing(t *testing.T) {
	// Termux portrait 56x26 -> innerWidth=54, bodyHeight=20, cell aspect 46/21 ~= 2.19.
	aspect := 46.0 / 21.0
	splitCols, splitRows := coverBoxFor(54, 20, 600, 600, aspect, false)
	detailCols, detailRows := coverBoxFor(54, 20, 600, 600, aspect, true)
	if splitCols != 15 || splitRows != 7 {
		t.Fatalf("split coverBox = (%d, %d), want (15, 7)", splitCols, splitRows)
	}
	if detailCols != 24 || detailRows != 11 {
		t.Fatalf("detailPage coverBox = (%d, %d), want (24, 11)", detailCols, detailRows)
	}
	if c, r := coverBoxFor(54, 11, 600, 600, aspect, true); c != 0 || r != 0 {
		t.Fatalf("short detailPage should disable cover, got (%d, %d)", c, r)
	}
}

func TestTermuxDA1UpgradesToITerm2AndModalClearRepaint(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("ITERM_SESSION_ID", "")
	t.Setenv("WEZTERM_EXECUTABLE", "")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TERMUX_VERSION", "0.119.0")
	t.Setenv("PREFIX", "/data/data/com.termux/files/usr")

	origPixels := cellPixelsFunc
	cellPixelsFunc = func() (float64, float64, bool) { return 21, 46, true }
	t.Cleanup(func() { cellPixelsFunc = origPixels })

	pngData := sampleCoverPNG(t, 64, 64)
	img, err := decodeCoverImage(pngData)
	if err != nil {
		t.Fatal(err)
	}

	m := testModel(t, config.Defaults())
	m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
	m.Update(tea.WindowSizeMsg{Width: 56, Height: 26})
	m.page = detailPage
	m.detailBack = tracks
	m.tracks = []site.Track{{ID: "1", Title: "INCREIBLE", Artist: "Rey Quinto", Source: site.Deezer, Cover: "https://covers.example/termux.jpg"}}

	// Stock Termux (e.g. 0.118.3) without DA1 attr 4 shows the localized unsupported notice.
	m.Update(uv.PrimaryDeviceAttributesEvent{64, 1, 2, 6})
	if m.coverMode() != coverUnsupported {
		t.Fatalf("Termux without DA1 attr 4 should be coverUnsupported, got %v", m.coverMode())
	}
	wantNotice := i18n.T("Cover preview is not supported in this terminal", "当前终端不支持封面图片预览")
	if !strings.Contains(ansi.Strip(m.View().Content), wantNotice) {
		t.Fatalf("expected unsupported notice on Termux without DA1 attr 4")
	}
	m.Update(coverLoaded{url: m.tracks[0].Cover, img: img})

	// Graphics-capable Termux replies with DA1 attr 4 -> upgrades to iTerm2 OSC 1337 and replaces notice.
	_, daCmd := m.Update(uv.PrimaryDeviceAttributesEvent{64, 1, 2, 4, 6})
	runCoverRenderCmds(m, daCmd)
	if m.coverMode() != coverITerm2 {
		t.Fatalf("Termux with DA1 attr 4 should upgrade to coverITerm2, got %v", m.coverMode())
	}
	if m.cover.rawMode != coverITerm2 || m.cover.rawRect.cols != 24 || m.cover.rawRect.rows != 11 {
		t.Fatalf("unexpected raw cover state: mode=%v rect=%+v", m.cover.rawMode, m.cover.rawRect)
	}
	if strings.Contains(ansi.Strip(m.View().Content), wantNotice) {
		t.Fatalf("View should replace unsupported notice with blank reservation once iTerm2 cover is ready")
	}

	// Firing coverRawPaintDue emits cursor-positioned OSC 1337 sequence.
	_, paintCmd := m.Update(coverRawPaintDue{seq: m.cover.rawPaintSeq})
	raws := collectRawOutput(paintCmd)
	if len(raws) != 1 || !strings.Contains(raws[0], "\x1b]1337;File=") || !strings.Contains(raws[0], "width=24;height=11;inline=1:") {
		t.Fatalf("expected OSC 1337 paint sequence, got %q", raws)
	}
	if !strings.HasPrefix(raws[0], ansi.SaveCursor+ansi.CursorPosition(m.cover.rawRect.col, m.cover.rawRect.row)) || !strings.HasSuffix(raws[0], ansi.RestoreCursor) {
		t.Fatalf("paint sequence missing cursor save/position/restore: %q", raws[0][:min(len(raws[0]), 64)])
	}
	if !m.cover.rawPainted {
		t.Fatalf("expected rawPainted=true after paint")
	}

	// Opening '?' help modal clears the raw overlay rectangle immediately.
	_, helpCmd := m.Update(key('?'))
	clearRaws := collectRawOutput(helpCmd)
	if len(clearRaws) == 0 || !strings.Contains(clearRaws[0], ansi.CursorPosition(m.cover.rawRect.col, m.cover.rawRect.row)+strings.Repeat(" ", 24)) {
		t.Fatalf("expected clear sequence on help modal open, got %q", clearRaws)
	}
	if m.cover.rawPainted {
		t.Fatalf("expected rawPainted=false while help modal is open")
	}

	// Closing '?' schedules repaint without re-encoding, and coverRawPaintDue repaints cleanly.
	seqBefore := m.cover.rawPaintSeq
	_, closeCmd := m.Update(key(tea.KeyEsc))
	if closeCmd == nil || m.cover.rawPaintSeq <= seqBefore {
		t.Fatalf("closing help modal should reschedule raw cover repaint")
	}
	_, repaintCmd := m.Update(coverRawPaintDue{seq: m.cover.rawPaintSeq})
	if len(collectRawOutput(repaintCmd)) != 1 || !m.cover.rawPainted {
		t.Fatalf("expected raw cover to repaint after modal close")
	}

	// Leaving detailPage clears and resets raw cover state.
	_, leaveCmd := m.Update(key(tea.KeyEsc))
	if m.page != tracks || m.cover.rawPainted || m.cover.rawURL != "" || len(collectRawOutput(leaveCmd)) == 0 {
		t.Fatalf("leaving detailPage did not clear raw cover: page=%v painted=%v url=%q", m.page, m.cover.rawPainted, m.cover.rawURL)
	}
}

func TestSixelDA1UpgradeAndEncoder(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("ITERM_SESSION_ID", "")
	t.Setenv("WEZTERM_EXECUTABLE", "")
	t.Setenv("TERMUX_VERSION", "")
	t.Setenv("PREFIX", "")
	t.Setenv("TMUX", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	origPixels := cellPixelsFunc
	t.Cleanup(func() { cellPixelsFunc = origPixels })

	// Without TIOCGWINSZ pixel dimensions, DA1 attr 4 safely falls back to unsupported notice.
	cellPixelsFunc = func() (float64, float64, bool) { return 0, 0, false }
	m := testModel(t, config.Defaults())
	m.theme = theme{dark: true, accent: "\x1b[38;5;39m", muted: "\x1b[38;5;244m", selectBg: "\x1b[48;5;236m", statusBg: "\x1b[48;5;235m"}
	m.Update(uv.PrimaryDeviceAttributesEvent{62, 4})
	if m.coverMode() != coverUnsupported {
		t.Fatalf("Sixel without cell pixel size should fall back to unsupported, got %v", m.coverMode())
	}

	// With valid cell pixel dimensions, non-Termux terminal uses coverSixel.
	cellPixelsFunc = func() (float64, float64, bool) { return 9, 18, true }
	if m.coverMode() != coverSixel {
		t.Fatalf("expected coverSixel with DA1 attr 4 and cell pixels, got %v", m.coverMode())
	}

	m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
	m.page = albumTracks
	m.album = site.Album{
		ID: "a1", Title: "Discovery", Cover: "https://covers.example/sixel.png",
		Tracks: []site.Track{{ID: "1", Title: "One More Time", Artist: "Daft Punk"}},
	}
	img := sampleCoverImage(64, 64)
	_, loadCmd := m.Update(coverLoaded{url: m.album.Cover, img: img})
	runCoverRenderCmds(m, loadCmd)
	if m.cover.rawMode != coverSixel || !strings.HasPrefix(m.cover.rawPayload, "\x1bP0;1q\"1;1;") || !strings.HasSuffix(m.cover.rawPayload, "\x1b\\") {
		t.Fatalf("unexpected sixel payload: mode=%v len=%d", m.cover.rawMode, len(m.cover.rawPayload))
	}
	_, paintCmd := m.Update(coverRawPaintDue{seq: m.cover.rawPaintSeq})
	raws := collectRawOutput(paintCmd)
	if len(raws) != 1 || !strings.Contains(raws[0], "\x1bP0;1q") {
		t.Fatalf("expected sixel paint sequence, got %q", raws)
	}

	// Verify encoder edge cases: solid color + height not divisible by 6.
	solid := image.NewRGBA(image.Rect(0, 0, 10, 7))
	for y := range 7 {
		for x := range 10 {
			solid.SetRGBA(x, y, color.RGBA{R: 120, G: 200, B: 60, A: 255})
		}
	}
	seq := encodeRGBAAsSixel(solid)
	if !strings.HasPrefix(seq, "\x1bP0;1q\"1;1;10;7#0;2;") || !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("unexpected solid sixel output: %q", seq)
	}
}
