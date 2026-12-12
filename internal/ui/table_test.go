package ui

import (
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
	header := strings.Split(ansi.Strip(m.View().Content), "\n")[2]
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
