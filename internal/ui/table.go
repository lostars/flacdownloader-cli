package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

const (
	tableGap     = "  "
	tablePrefix  = 2
	marqueePause = 5
	marqueeStep  = 2
)

type tableScroll struct {
	page    page
	row     int
	pan     int
	frame   int
	pending bool
}

type tableTick struct{}

type column struct {
	label string
	min   int
	max   int
}

type table struct {
	header []string
	rows   [][]string
	widths []int
	width  int
}

type tableCache struct {
	valid   bool
	lang    i18n.Lang
	page    page
	width   int
	rev     int
	topMode bool
	rows    int
	grid    table
}

func (m *Model) catalogTable() table {
	var rowCount int
	switch m.page {
	case tracks:
		rowCount = len(m.tracks)
	case albums:
		rowCount = len(m.albums)
	case albumTracks:
		rowCount = len(m.album.Tracks)
	default:
		return table{}
	}
	c := &m.tableCache
	lang := i18n.Current()
	if c.valid && c.lang == lang && c.page == m.page && c.width == m.width && c.rev == m.catalogRev &&
		c.topMode == m.topMode && c.rows == rowCount {
		return c.grid
	}
	grid := m.buildCatalogTable()
	*c = tableCache{
		valid: true, lang: lang, page: m.page, width: m.width,
		rev: m.catalogRev, topMode: m.topMode, rows: rowCount, grid: grid,
	}
	return grid
}

func (m *Model) buildCatalogTable() table {
	artist := column{label: i18n.T("Artist", "艺人"), min: 6, max: 22}
	quality := column{label: i18n.T("Quality", "音质")}
	trackName := column{label: i18n.T("Title", "曲名"), min: 12, max: 46}
	switch m.page {
	case tracks:
		columns := []column{trackName, artist, quality}
		if m.topMode {
			columns = append(columns, column{label: i18n.T("Source", "来源")})
		}
		rows := make([][]string, 0, len(m.tracks))
		for _, t := range m.tracks {
			row := []string{t.Title, t.Artist, trackQuality(t)}
			if m.topMode {
				row = append(row, t.Source.String())
			}
			rows = append(rows, row)
		}
		return newTable(m.width, columns, rows)
	case albums:
		columns := []column{
			{label: i18n.T("Album", "专辑"), min: 12, max: 46},
			artist,
			quality,
			{label: i18n.T("Tracks", "曲数")},
			{label: i18n.T("Year", "年份")},
		}
		rows := make([][]string, 0, len(m.albums))
		for _, a := range m.albums {
			count := max(a.TrackCount, len(a.Tracks))
			rows = append(rows, []string{albumTitle(a), a.Artist, qualityLabel(a.BitDepth, a.SamplingRate, a.Hires, a.Lossless),
				positiveNumber(count), releaseYear(a)})
		}
		return newTable(m.width, columns, rows)
	case albumTracks:
		columns := []column{
			{label: i18n.T("Sel", "选")},
			{label: i18n.T("#", "曲序")},
			trackName,
			artist,
			quality,
		}
		rows := make([][]string, 0, len(m.album.Tracks))
		for i, t := range m.album.Tracks {
			marker := "[ ]"
			if m.selected[i] {
				marker = "[✓]"
			}
			rows = append(rows, []string{marker, fmt.Sprintf("%d-%02d", max(1, t.DiscNumber), t.TrackNumber),
				t.Title, t.Artist, trackQuality(t)})
		}
		return newTable(m.width, columns, rows)
	default:
		return table{}
	}
}

func newTable(width int, columns []column, rows [][]string) table {
	t := table{rows: rows, header: make([]string, len(columns)), widths: make([]int, len(columns))}
	t.width = tablePrefix + len(tableGap)*max(0, len(columns)-1)
	for i, col := range columns {
		t.header[i] = col.label
		natural := ansi.StringWidth(col.label)
		for _, row := range rows {
			row[i] = safe(row[i])
			natural = max(natural, ansi.StringWidth(row[i]))
		}
		if col.max > 0 {
			natural = min(natural, col.max)
		}
		t.widths[i] = natural
		t.width += natural
	}
	for t.width > width {
		// Preserve short, fixed columns and shrink whichever text column has the most room.
		column, room := -1, 0
		for i, col := range columns {
			if col.min > 0 && t.widths[i]-col.min > room {
				column, room = i, t.widths[i]-col.min
			}
		}
		if column < 0 {
			break
		}
		t.widths[column]--
		t.width--
	}
	return t
}

func (t table) maxPan(width int) int {
	return max(0, t.width-width)
}

func (t table) overflow(row int) int {
	if row < 0 || row >= len(t.rows) {
		return 0
	}
	var longest int
	for i, cell := range t.rows[row] {
		longest = max(longest, ansi.StringWidth(cell)-t.widths[i])
	}
	return longest
}

func (m *Model) animateTable() tea.Cmd {
	s := &m.tableScroll
	if m.displayPage() != m.page {
		return nil
	}
	if s.page != m.page {
		s.page, s.pan, s.frame = m.page, 0, 0
	}
	if s.row != m.cursor {
		s.row, s.frame = m.cursor, 0
	}
	if s.pending {
		return nil
	}
	t := m.catalogTable()
	s.pan = min(s.pan, t.maxPan(m.width))
	overflow := t.overflow(m.cursor)
	if overflow == 0 {
		s.frame = 0
		return nil
	}
	s.frame %= 2*marqueePause + (overflow+marqueeStep-1)/marqueeStep
	s.pending = true
	return tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tableTick{} })
}

func (t table) lines(cursor, rows, width int, scroll tableScroll) []string {
	pan := min(scroll.pan, t.maxPan(width))
	bodyWidth := max(0, width-tablePrefix)
	line := func(values []string, shift int) string {
		var b strings.Builder
		for i, value := range values {
			if i > 0 {
				b.WriteString(tableGap)
			}
			cellWidth := t.widths[i]
			offset := min(shift, max(0, ansi.StringWidth(value)-cellWidth))
			cell := ansi.Truncate(value, cellWidth, "…")
			if offset > 0 {
				cell = textWindow(value, offset, cellWidth)
			}
			b.WriteString(cell)
			b.WriteString(strings.Repeat(" ", cellWidth-ansi.StringWidth(cell)))
		}
		if pan == 0 {
			return strings.TrimRight(ansi.Truncate(b.String(), bodyWidth, ""), " ")
		}
		return strings.TrimRight(textWindow(b.String(), pan, bodyWidth), " ")
	}

	lines := []string{dim + tableGap + line(t.header, 0) + reset}
	start := max(0, min(cursor-rows+1, len(t.rows)-rows))
	for i := start; i < min(len(t.rows), start+rows); i++ {
		if i == cursor {
			shift := max(0, scroll.frame-marqueePause) * marqueeStep
			lines = append(lines, activeRowMarker+line(t.rows[i], shift))
		} else {
			lines = append(lines, tableGap+line(t.rows[i], 0))
		}
	}
	return lines
}

// textWindow keeps later cells aligned when the edge cuts through a wide grapheme.
func textWindow(text string, start, width int) string {
	var out strings.Builder
	end := start + width
	for pos := 0; text != "" && pos < end; {
		part, cells := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(part):]
		next := pos + cells
		if next > start {
			if pos >= start && next <= end {
				out.WriteString(part)
			} else {
				out.WriteString(strings.Repeat(" ", min(next, end)-max(pos, start)))
			}
		}
		pos = next
	}
	return out.String()
}

func trackQuality(track site.Track) string {
	return qualityLabel(track.BitDepth, track.SamplingRate, track.Hires, track.Lossless)
}

func qualityLabel(depth int, rate float64, hires bool, lossless *bool) string {
	switch {
	case depth > 0 && rate > 0:
		return fmt.Sprintf("%d-bit / %g kHz", depth, rate)
	case depth > 0:
		return fmt.Sprintf("%d-bit", depth)
	case rate > 0:
		return fmt.Sprintf("%g kHz", rate)
	case hires:
		return "Hi-Res"
	case lossless != nil && *lossless:
		return i18n.T("Lossless", "无损")
	case lossless != nil:
		return i18n.T("AAC only", "仅 AAC")
	default:
		return "—"
	}
}

func positiveNumber(n int) string {
	if n > 0 {
		return strconv.Itoa(n)
	}
	return "—"
}

func releaseYear(album site.Album) string {
	for _, value := range []string{string(album.Year), album.Date} {
		if len(value) >= 4 {
			year, err := strconv.Atoi(value[:4])
			if err == nil && year >= 1000 {
				return value[:4]
			}
		}
	}
	return "—"
}

func albumTitle(album site.Album) string {
	version := strings.TrimSpace(album.Version)
	if version == "" {
		return album.Title
	}
	words := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}), " ") + " "
	}
	if strings.Contains(words(album.Title), words(version)) {
		return album.Title
	}
	return album.Title + " (" + version + ")"
}
