package ui

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

func TestCatalogTableAlignsMultilingualRows(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page, m.width = tracks, 80
	m.tracks = []site.Track{
		{Title: "一首歌🎹", Artist: "艺术家甲", BitDepth: 24, SamplingRate: 96},
		{Title: "Short", Artist: "Artist B", BitDepth: 16, SamplingRate: 44.1},
	}

	grid := m.catalogTable()
	lines := grid.lines(0, 2, m.width, tableScroll{})
	want := []string{"音质", "24-bit / 96 kHz", "16-bit / 44.1 kHz"}
	for i, value := range want {
		line := ansi.Strip(lines[i])
		before, _, found := strings.Cut(line, value)
		if !found || ansi.StringWidth(before) != tablePrefix+grid.widths[0]+grid.widths[1]+2*len(tableGap) {
			t.Errorf("quality column misplaced in %q", line)
		}
	}
}

func TestAlbumTableShowsCatalogDetails(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = albums
	m.albums = []site.Album{
		{Title: "城市之声", Version: "Live Edition", Year: "2024", TrackCount: 12, BitDepth: 24, SamplingRate: 44.1},
		{Title: "1989 (Taylor’s Version)", Version: "Taylor's Version", Date: "2023-10-27", Hires: true},
		{Title: "Lives", Version: "Live"},
	}
	got := ansi.Strip(m.View().Content)
	for _, expected := range []string{"城市之声 (Live Edition)", "1989 (Taylor’s Version)", "Lives (Live)", "曲数", "12", "年份", "2024", "2023", "24-bit / 44.1 kHz", "Hi-Res"} {
		if !strings.Contains(got, expected) {
			t.Errorf("missing %q in album view", expected)
		}
	}
	if strings.Contains(got, "Version) (Taylor") {
		t.Fatal("album version duplicated")
	}
}

func TestAlbumDetailKeepsYearVisibleWithLongTitle(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page, m.width = albumTracks, 30
	m.album = site.Album{Title: strings.Repeat("长专辑", 12), Artist: "艺人", Date: "2025-11-30"}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	header := ""
	for _, line := range lines {
		if strings.Contains(line, "长专辑") {
			header = line
			break
		}
	}
	if !strings.HasSuffix(header, "2025") || ansi.StringWidth(header) > m.width {
		t.Fatalf("album detail header = %q", header)
	}
}

func TestTablePansAndScrollsLongCells(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = albums
	m.albums = []site.Album{
		{Title: "标题开始" + strings.Repeat("音乐🎹", 12) + "标题末尾", Artist: "艺术家", Year: "2024", TrackCount: 19, BitDepth: 24, SamplingRate: 192},
		{Title: "短标题", Artist: "另一个艺术家", Year: "2017"},
	}
	_, tick := m.Update(tea.WindowSizeMsg{Width: 24, Height: 12})
	before := ansi.Strip(m.View().Content)
	if tick == nil || !strings.Contains(before, "标题开始") || strings.Contains(before, "年份") {
		t.Fatal("expected a scheduled marquee and off-screen columns")
	}
	for range 100 {
		m.Update(key('L'))
	}
	right := ansi.Strip(m.View().Content)
	if !strings.Contains(right, "年份") || !strings.Contains(right, "2024") || m.tableScroll.pan != m.catalogTable().maxPan(m.width) {
		t.Fatalf("right edge of table was unreachable: %q", right)
	}
	for _, line := range strings.Split(right, "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Fatalf("table line wider than viewport: %q", line)
		}
	}
	for range 100 {
		m.Update(key('H'))
	}
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 12})
	grid := m.catalogTable()
	steps := (grid.overflow(0) + marqueeStep - 1) / marqueeStep
	for range steps + marqueePause {
		m.Update(tableTick{})
	}
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "标题末尾") || !strings.Contains(got, "24-bit / 192 kHz") {
		t.Fatalf("long cell did not scroll without losing the quality column: %q", got)
	}
	m.Update(key(tea.KeyDown))
	if m.tableScroll.frame != 0 {
		t.Fatal("marquee did not reset on changing rows")
	}
	if got := textWindow("中A文B", 1, 4); got != " A文" {
		t.Fatalf("unexpected viewport at a wide-glyph boundary: %q", got)
	}
}

func TestTrackQualityUsesAvailableInformation(t *testing.T) {
	prev := i18n.Current()
	t.Cleanup(func() { i18n.Set(prev) })
	yes, no := true, false
	i18n.Set(i18n.ZH)
	for _, test := range []struct {
		track site.Track
		want  string
	}{
		{site.Track{BitDepth: 24, SamplingRate: 192}, "24-bit / 192 kHz"},
		{site.Track{Hires: true, Lossless: &yes}, "Hi-Res"},
		{site.Track{Lossless: &yes}, "无损"},
		{site.Track{Lossless: &no}, "仅 AAC"},
		{site.Track{Source: site.Deezer}, "—"},
	} {
		if got := trackQuality(test.track); got != test.want {
			t.Errorf("ZH trackQuality() = %q, want %q", got, test.want)
		}
	}
	i18n.Set(i18n.EN)
	if got := trackQuality(site.Track{Lossless: &yes}); got != "Lossless" {
		t.Errorf("EN lossless = %q, want Lossless", got)
	}
	if got := trackQuality(site.Track{Lossless: &no}); got != "AAC only" {
		t.Errorf("EN non-lossless = %q, want AAC only", got)
	}
}

func TestResponsiveWideAndShortViewports(t *testing.T) {
	longTitle := "Symphony No. 9 in D Minor Op. 125 (Remastered Edition)"
	m := testModel(t, config.Defaults())
	m.cfg.OutputDir = "./downloads"
	m.page = tracks
	m.source = site.Qobuz
	m.tracks = []site.Track{
		{
			Title: longTitle, Artist: "Berlin Philharmonic", Album: "Beethoven Complete",
			DurationMS: 369000, Date: "2013-05-20", Label: "Deutsche Grammophon", Genre: "Classical",
			ISRC: "USQX91300108", BitDepth: 24, SamplingRate: 96,
		},
		{Title: "Short Track", Artist: "Solo", BitDepth: 16, SamplingRate: 44.1},
	}

	// Standard screen (105x30): full-width single pane with 1-col horizontal margin.
	m.Update(tea.WindowSizeMsg{Width: 105, Height: 30})
	if m.layout().split || m.layout().leftWidth != m.layout().innerWidth || m.layout().innerWidth != 103 {
		t.Fatalf("unexpected standard layout: %+v", m.layout())
	}
	std := ansi.Strip(m.View().Content)
	if !strings.Contains(std, longTitle) {
		t.Fatalf("standard viewport truncated title:\n%s", std)
	}
	for _, line := range strings.Split(std, "\n") {
		if ansi.StringWidth(line) > 105 {
			t.Fatalf("standard line exceeded 105: %q", line)
		}
	}

	// Wide screen (150x30): proportional split pane (left list + right local metadata preview, 0 extra requests).
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 30})
	if !m.layout().split || m.layout().leftWidth+m.layout().rightWidth+paneDividerWidth != m.layout().innerWidth {
		t.Fatalf("unexpected wide layout: %+v", m.layout())
	}
	wide := ansi.Strip(m.View().Content)
	for _, want := range []string{longTitle, "Beethoven Complete", "06:09", "Deutsche Grammophon", "USQX91300108", " │ "} {
		if !strings.Contains(wide, want) {
			t.Fatalf("wide preview pane missing %q:\n%s", want, wide)
		}
	}
	for _, line := range strings.Split(wide, "\n") {
		if ansi.StringWidth(line) > 150 {
			t.Fatalf("wide line exceeded 150: %q", line)
		}
	}

	// Ultrawide screen (200x40): uses full 200 columns with 58/42 split ratio (no 110 cap).
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
	ul := m.layout()
	if !ul.split || ul.width != 200 || ul.leftWidth != (ul.innerWidth*58)/100 {
		t.Fatalf("unexpected ultrawide layout: %+v", ul)
	}
	ultraLines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if statusW := ansi.StringWidth(ultraLines[len(ultraLines)-2]); statusW != ul.padX+ul.innerWidth {
		t.Fatalf("ultrawide statusline width = %d, want %d", statusW, ul.padX+ul.innerWidth)
	}

	// Short wide screen (140x10): gracefully collapses split pane to preserve list rows.
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 10})
	if m.layout().split {
		t.Fatalf("short viewport should not split: %+v", m.layout())
	}
	short := ansi.Strip(m.View().Content)
	if !strings.Contains(short, "Qobuz 曲目") || !strings.Contains(short, "曲名") {
		t.Fatalf("short viewport dropped title or table header:\n%s", short)
	}
	for _, line := range strings.Split(short, "\n") {
		if ansi.StringWidth(line) > 140 {
			t.Fatalf("short line wider than 140: %q", line)
		}
	}
}

func TestAdaptiveDarkLightAndNoColorThemes(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = tracks
	m.tracks = []site.Track{{ID: "1", Title: "One", Artist: "A"}}

	m.Update(tea.BackgroundColorMsg{Color: color.White})
	if m.theme.dark {
		t.Fatal("white background did not switch to light theme")
	}
	lightView := m.View().Content
	if !strings.Contains(lightView, "\x1b[48;5;254m") || !strings.Contains(lightView, "\x1b[38;5;25m") {
		t.Fatalf("light theme palette not applied: %q", lightView)
	}

	m.Update(tea.BackgroundColorMsg{Color: color.Black})
	if !m.theme.dark {
		t.Fatal("black background did not switch to dark theme")
	}
	darkView := m.View().Content
	if !strings.Contains(darkView, "\x1b[48;5;236m") || !strings.Contains(darkView, "\x1b[38;5;39m") {
		t.Fatalf("dark theme palette not applied: %q", darkView)
	}

	t.Setenv("NO_COLOR", "1")
	m.Update(tea.BackgroundColorMsg{Color: color.Black})
	noColorView := m.View().Content
	if strings.Contains(noColorView, "38;5;") || strings.Contains(noColorView, "48;5;") {
		t.Fatalf("NO_COLOR view emitted color codes: %q", noColorView)
	}
}

func TestUniformListStyleAcrossPages(t *testing.T) {
	checkUnified := func(t *testing.T, name, view string, width int, expectSplit bool) {
		t.Helper()
		lines := strings.Split(ansi.Strip(view), "\n")
		foundSelect := strings.Contains(view, "\x1b[48;5;236m") || strings.Contains(view, "\x1b[48;5;254m") || strings.Contains(view, ansiReverse)
		foundSplit := false
		for _, line := range lines {
			if ansi.StringWidth(line) > width {
				t.Fatalf("%s line wider than %d: %q", name, width, line)
			}
			if strings.Contains(line, " │ ") {
				foundSplit = true
			}
		}
		if !foundSelect {
			t.Fatalf("%s missing selection highlight:\n%s", name, ansi.Strip(view))
		}
		if foundSplit != expectSplit {
			t.Fatalf("%s split=%v, want %v:\n%s", name, foundSplit, expectSplit, ansi.Strip(view))
		}
		wantStatusW := computeLayout(width, 24).padX + computeLayout(width, 24).innerWidth
		if statusW := ansi.StringWidth(lines[len(lines)-2]); statusW != wantStatusW {
			t.Fatalf("%s statusline width = %d, want %d", name, statusW, wantStatusW)
		}
	}

	m := testModel(t, config.Defaults())
	m.cfg.OutputDir = "./downloads"
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})

	m.page = tracks
	m.source = site.Deezer
	m.tracks = []site.Track{{Title: "Hi", Artist: "A"}}
	m.bodyCache = nil
	checkUnified(t, "tracks", m.View().Content, 140, true)

	m.page = albums
	m.source = site.Qobuz
	m.albums = []site.Album{
		{Title: "Discovery", Artist: "Daft Punk", Label: "Virgin", Genre: "Electronic", Year: "2001", TrackCount: 14},
		{Title: "Homework", Artist: "Daft Punk", Label: "Virgin", Genre: "Electronic", Year: "1997", TrackCount: 16},
	}
	m.bodyCache = nil
	albumsView := m.View().Content
	checkUnified(t, "albums", albumsView, 140, true)
	// Header, selected row, and unselected row must all align flush with the outer left border (same column as Flac Downloader).
	brandCol, headerCol, selCol, unselCol := -1, -1, -1, -1
	for _, line := range strings.Split(ansi.Strip(albumsView), "\n") {
		leftPane := strings.Split(line, " │ ")[0]
		if idx := strings.Index(line, "Flac Downloader"); idx >= 0 && brandCol < 0 {
			brandCol = idx
		}
		if idx := strings.Index(leftPane, "专辑"); idx >= 0 && !strings.Contains(line, "Flac Downloader") && headerCol < 0 {
			headerCol = idx
		}
		if idx := strings.Index(leftPane, "Album"); idx >= 0 && !strings.Contains(line, "Flac Downloader") && headerCol < 0 {
			headerCol = idx
		}
		if idx := strings.Index(leftPane, "Discovery"); idx >= 0 && selCol < 0 {
			selCol = idx
		}
		if idx := strings.Index(leftPane, "Homework"); idx >= 0 && unselCol < 0 {
			unselCol = idx
		}
	}
	if brandCol < 0 || headerCol != brandCol || selCol != brandCol || unselCol != brandCol {
		t.Fatalf("left alignment mismatch: brand=%d header=%d selected=%d unselected=%d\n%s",
			brandCol, headerCol, selCol, unselCol, ansi.Strip(albumsView))
	}

	m.page = formats
	m.candidates = m.tracks
	m.formats = []site.Format{{ID: "flac", Label: "FLAC"}}
	m.bodyCache = nil
	checkUnified(t, "formats", m.View().Content, 140, true)

	m.queue = downloadQueue{
		open:  true,
		items: []queueItem{{title: "Hi", tracks: []queueTrack{{state: completed}}}},
	}
	m.bodyCache = nil
	checkUnified(t, "queue", m.View().Content, 140, true)
}
