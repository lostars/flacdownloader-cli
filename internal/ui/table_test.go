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
	for i, line := range lines {
		if line != "" && strings.Trim(line, "─") == "" && i+1 < len(lines) {
			header = lines[i+1]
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
		m.Update(key(tea.KeyRight))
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
		m.Update(key(tea.KeyLeft))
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
	m := testModel(t, config.Defaults())
	m.cfg.OutputDir = "./downloads"
	m.page = menu
	m.Update(tea.WindowSizeMsg{Width: 240, Height: 30})
	menuLines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if !strings.HasPrefix(menuLines[0], "Flac Downloader  ") {
		t.Fatalf("top bar is not left-aligned: %q", menuLines[0])
	}
	menuRuleW := ansi.StringWidth(menuLines[1])
	if menuRuleW >= maxContentWidth || menuRuleW != ansi.StringWidth(menuLines[len(menuLines)-3]) {
		t.Fatalf("menu rules did not fit occupied width: top=%d bottom=%d", menuRuleW, ansi.StringWidth(menuLines[len(menuLines)-3]))
	}
	maxMenuContent := 0
	for i, line := range menuLines {
		if i == 1 || i == len(menuLines)-3 {
			continue
		}
		maxMenuContent = max(maxMenuContent, ansi.StringWidth(line))
	}
	if menuRuleW != maxMenuContent {
		t.Fatalf("menu rule width = %d, want occupied content width %d", menuRuleW, maxMenuContent)
	}

	longTitle := "Symphony No. 9 in D Minor Op. 125 (Remastered Edition)"
	m.page = tracks
	m.source = site.Qobuz
	m.tracks = []site.Track{
		{Title: longTitle, Artist: "Berlin Philharmonic", BitDepth: 24, SamplingRate: 96},
		{Title: "Short Track", Artist: "Solo", BitDepth: 16, SamplingRate: 44.1},
	}
	m.catalogRev++
	m.bodyCache = nil

	// Ultrawide terminal expands naturally up to maxContentWidth (110) without stretching past occupied width.
	wide := ansi.Strip(m.View().Content)
	if !strings.Contains(wide, longTitle) {
		t.Fatalf("wide viewport needlessly truncated title:\n%s", wide)
	}
	if !strings.Contains(wide, "1/2") {
		t.Fatalf("list heading missing position counter:\n%s", wide)
	}
	wideLines := strings.Split(wide, "\n")
	if !strings.HasPrefix(wideLines[0], "Flac Downloader  ") {
		t.Fatalf("tracks top bar is not left-aligned: %q", wideLines[0])
	}
	wantWideRule := m.catalogTable().width
	if got := ansi.StringWidth(wideLines[1]); got != wantWideRule || got >= maxContentWidth {
		t.Fatalf("tracks top rule width = %d, want natural table width %d (< %d)", got, wantWideRule, maxContentWidth)
	}
	if got := ansi.StringWidth(wideLines[len(wideLines)-3]); got != wantWideRule {
		t.Fatalf("tracks bottom rule width = %d, want %d", got, wantWideRule)
	}
	for _, line := range wideLines {
		if ansi.StringWidth(line) > maxContentWidth {
			t.Fatalf("line exceeded maxContentWidth (%d): width=%d %q", maxContentWidth, ansi.StringWidth(line), line)
		}
	}

	// Short terminal preserves the page title and table header instead of slicing them off.
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 10})
	short := ansi.Strip(m.View().Content)
	if !strings.Contains(short, "Qobuz 曲目") || !strings.Contains(short, "曲名") {
		t.Fatalf("short viewport dropped title or table header:\n%s", short)
	}
	for _, line := range strings.Split(short, "\n") {
		if ansi.StringWidth(line) > 60 {
			t.Fatalf("short viewport line wider than 60: %q", line)
		}
	}
}

func TestAdaptiveDarkLightAndNoColorThemes(t *testing.T) {
	m := testModel(t, config.Defaults())
	m.page = menu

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

func TestAllDividersMatchWidestContent(t *testing.T) {
	checkAligned := func(t *testing.T, view string, wantCount int) {
		t.Helper()
		lines := strings.Split(ansi.Strip(view), "\n")
		var ruleWidths []int
		maxContent := 0
		selectedW := -1
		for _, line := range lines {
			if line != "" && strings.Trim(line, "─") == "" {
				ruleWidths = append(ruleWidths, ansi.StringWidth(line))
				continue
			}
			w := ansi.StringWidth(line)
			maxContent = max(maxContent, w)
			if strings.HasPrefix(line, "▶ ") {
				selectedW = w
			}
		}
		if len(ruleWidths) != wantCount {
			t.Fatalf("rule count = %d, want %d:\n%s", len(ruleWidths), wantCount, ansi.Strip(view))
		}
		for i, rw := range ruleWidths {
			if rw != maxContent {
				t.Fatalf("rule[%d] width = %d, want widest content width %d:\n%s", i, rw, maxContent, ansi.Strip(view))
			}
		}
		if selectedW != maxContent {
			t.Fatalf("selected list row width = %d, want widest content width %d:\n%s", selectedW, maxContent, ansi.Strip(view))
		}
	}

	// Home menu: selected highlight bar and top/bottom dividers align to widest chrome width.
	m := testModel(t, config.Defaults())
	m.cfg.OutputDir = "./downloads"
	m.page = menu
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	checkAligned(t, m.View().Content, 2)

	// Short search table where footer is wider than the table: table rows, selection bar, and all 3 dividers align.
	m.page = tracks
	m.source = site.Deezer
	m.tracks = []site.Track{{Title: "Hi", Artist: "A"}}
	m.bodyCache = nil
	checkAligned(t, m.View().Content, 3)

	// Queue view where job table is narrower than queue heading / footer: job table, selection bar, and all 4 dividers align.
	m.queue = downloadQueue{
		open:  true,
		items: []queueItem{{title: "Hi", tracks: []queueTrack{{state: completed}}}},
	}
	m.bodyCache = nil
	checkAligned(t, m.View().Content, 4)
}
