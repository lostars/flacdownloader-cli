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
	marqueePause = 6
	marqueeStep  = 2
)

type tableScroll struct {
	page    page
	row     int
	frame   int
	pending bool
}

type tableTick struct{}

type column struct {
	label  string
	min    int
	max    int
	weight int
	right  bool
}

type table struct {
	header  []string
	rows    [][]string
	tones   [][]cellTone
	widths  []int
	weights []int
	right   []bool
	width   int
}

type tableCache struct {
	valid   bool
	lang    i18n.Lang
	page    page
	width   int
	rev     int
	topMode bool
	filter  string
	rows    int
	grid    table
}

func (m *Model) syncCatalogTableCache() {
	var rowCount int
	switch m.page {
	case tracks:
		rowCount = len(m.tracks)
	case albums:
		rowCount = len(m.albums)
	case albumTracks:
		rowCount = len(m.album.Tracks)
	default:
		return
	}
	w := m.layout().leftWidth
	c := &m.tableCache
	lang := i18n.Current()
	if c.valid && c.lang == lang && c.page == m.page && c.width == w && c.rev == m.catalogRev &&
		c.topMode == m.topMode && c.filter == m.filterQuery && c.rows == rowCount {
		return
	}
	grid := m.buildCatalogTable(w)
	*c = tableCache{
		valid: true, lang: lang, page: m.page, width: w,
		rev: m.catalogRev, topMode: m.topMode, filter: m.filterQuery, rows: rowCount, grid: grid,
	}
}

// catalogTable returns the cached table grid if valid, or builds one without mutating m.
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
	w := m.layout().leftWidth
	c := &m.tableCache
	lang := i18n.Current()
	if c.valid && c.lang == lang && c.page == m.page && c.width == w && c.rev == m.catalogRev &&
		c.topMode == m.topMode && c.filter == m.filterQuery && c.rows == rowCount {
		return c.grid
	}
	return m.buildCatalogTable(w)
}

func (m *Model) buildCatalogTable(width int) table {
	artistCap := max(16, (width*28)/100)
	artist := column{label: i18n.T("Artist", "艺人"), min: 6, max: artistCap, weight: 35}
	quality := column{label: i18n.T("Quality", "音质")}
	trackName := column{label: i18n.T("Title", "曲名"), min: 12, weight: 65}
	indices := m.visibleIndices(m.page)
	switch m.page {
	case tracks:
		showSel := m.visualMode || m.selectedTrackCount() > 0
		columns := make([]column, 0, 5)
		if showSel {
			columns = append(columns, column{label: i18n.T("Sel", "选")})
		}
		columns = append(columns, trackName, artist, quality)
		if m.topMode {
			columns = append(columns, column{label: i18n.T("Source", "来源")})
		}
		count := len(m.tracks)
		if indices != nil {
			count = len(indices)
		}
		rows := make([][]string, 0, count)
		tones := make([][]cellTone, 0, count)
		for pos := range count {
			idx := pos
			if indices != nil {
				idx = indices[pos]
			}
			t := m.tracks[idx]
			qLabel := trackQuality(t)
			marker, markerTone := "·", toneMuted
			titleTone, artistTone, qTone := toneDefault, toneDefault, toneDefault
			if !t.Available() {
				marker, markerTone = "×", toneMuted
				qLabel = i18n.T("Unavailable", "地区不可用")
				titleTone, artistTone, qTone = toneMuted, toneMuted, toneWarn
			} else if m.selected[idx] {
				marker, markerTone = "✓", toneOK
			}
			row := make([]string, 0, len(columns))
			rowTones := make([]cellTone, 0, len(columns))
			if showSel {
				row = append(row, marker)
				rowTones = append(rowTones, markerTone)
			}
			row = append(row, t.Title, t.Artist, qLabel)
			rowTones = append(rowTones, titleTone, artistTone, qTone)
			if m.topMode {
				row = append(row, t.Source.String())
				rowTones = append(rowTones, toneMuted)
			}
			rows = append(rows, row)
			tones = append(tones, rowTones)
		}
		return newTable(width, columns, rows, tones)
	case albums:
		columns := []column{
			{label: i18n.T("Album", "专辑"), min: 12, weight: 65},
			artist,
			quality,
			{label: i18n.T("Tracks", "曲数"), right: true},
			{label: i18n.T("Year", "年份"), right: true},
		}
		count := len(m.albums)
		if indices != nil {
			count = len(indices)
		}
		rows := make([][]string, 0, count)
		tones := make([][]cellTone, 0, count)
		for pos := range count {
			idx := pos
			if indices != nil {
				idx = indices[pos]
			}
			a := m.albums[idx]
			countTracks := max(a.TrackCount, len(a.Tracks))
			rows = append(rows, []string{albumTitle(a), a.Artist, qualityLabel(a.BitDepth, a.SamplingRate, a.Hires, a.Lossless),
				positiveNumber(countTracks), releaseYear(a)})
			tones = append(tones, []cellTone{toneDefault, toneDefault, toneDefault, toneMuted, toneMuted})
		}
		return newTable(width, columns, rows, tones)
	case albumTracks:
		columns := []column{
			{label: i18n.T("Sel", "选")},
			{label: i18n.T("#", "曲序"), right: true},
			trackName,
			artist,
			quality,
		}
		count := len(m.album.Tracks)
		if indices != nil {
			count = len(indices)
		}
		rows := make([][]string, 0, count)
		tones := make([][]cellTone, 0, count)
		for pos := range count {
			idx := pos
			if indices != nil {
				idx = indices[pos]
			}
			t := m.album.Tracks[idx]
			marker, markerTone := "·", toneMuted
			titleTone, artistTone, qTone := toneDefault, toneDefault, toneDefault
			qLabel := trackQuality(t)
			if !t.Available() {
				marker, markerTone = "×", toneMuted
				titleTone, artistTone, qTone = toneMuted, toneMuted, toneWarn
				qLabel = i18n.T("Unavailable", "地区不可用")
			} else if m.selected[idx] {
				marker, markerTone = "✓", toneOK
			}
			rows = append(rows, []string{marker, fmt.Sprintf("%d-%02d", max(1, t.DiscNumber), t.TrackNumber),
				t.Title, t.Artist, qLabel})
			tones = append(tones, []cellTone{markerTone, toneMuted, titleTone, artistTone, qTone})
		}
		return newTable(width, columns, rows, tones)
	default:
		return table{}
	}
}

func newTable(width int, columns []column, rows [][]string, tones ...[][]cellTone) table {
	viewWidth := max(1, width)
	t := table{
		rows:    rows,
		header:  make([]string, len(columns)),
		widths:  make([]int, len(columns)),
		weights: make([]int, len(columns)),
		right:   make([]bool, len(columns)),
	}
	if len(tones) > 0 {
		t.tones = tones[0]
	}
	natural := make([]int, len(columns))
	overhead := len(tableGap) * max(0, len(columns)-1)
	fixed := overhead
	totalNatural := overhead
	hasWeighted := false
	for i, col := range columns {
		t.header[i] = col.label
		t.weights[i] = col.weight
		t.right[i] = col.right
		w := ansi.StringWidth(col.label)
		for _, row := range rows {
			row[i] = safe(row[i])
			w = max(w, ansi.StringWidth(row[i]))
		}
		if col.weight == 0 && col.max > 0 {
			w = min(w, col.max)
		}
		natural[i] = w
		totalNatural += w
		if col.weight > 0 {
			hasWeighted = true
		} else {
			fixed += w
		}
	}

	if !hasWeighted {
		copy(t.widths, natural)
		t.width = totalNatural
		for t.width > viewWidth {
			colIdx, room := -1, 0
			for i, col := range columns {
				if col.min > 0 && t.widths[i]-col.min > room {
					colIdx, room = i, t.widths[i]-col.min
				}
			}
			if colIdx < 0 {
				break
			}
			t.widths[colIdx]--
			t.width--
		}
		return t
	}

	if totalNatural <= viewWidth {
		copy(t.widths, natural)
		// Expand flexible columns to fill the assigned pane width so right-hand metadata columns anchor cleanly.
		extra := viewWidth - totalNatural
		for extra > 0 {
			totalWeight := 0
			for i, col := range columns {
				if col.weight > 0 && (col.max == 0 || t.widths[i] < col.max) {
					totalWeight += col.weight
				}
			}
			if totalWeight == 0 {
				for _, col := range columns {
					if col.weight > 0 {
						totalWeight += col.weight
					}
				}
			}
			if totalWeight == 0 {
				break
			}
			distributed := 0
			for i, col := range columns {
				if extra <= 0 || col.weight <= 0 {
					continue
				}
				if col.max > 0 && t.widths[i] >= col.max && totalWeight > col.weight {
					continue
				}
				share := (extra * col.weight) / totalWeight
				if share == 0 {
					share = 1
				}
				add := min(share, extra)
				if col.max > 0 && t.widths[i] < col.max {
					add = min(add, col.max-t.widths[i])
				}
				t.widths[i] += add
				extra -= add
				distributed += add
			}
			if distributed == 0 {
				break
			}
		}
		t.width = overhead
		for _, w := range t.widths {
			t.width += w
		}
		return t
	}

	// Water-fill available space across flexible text columns by weight.
	avail := viewWidth - fixed
	used := 0
	for i, col := range columns {
		if col.weight == 0 {
			t.widths[i] = natural[i]
			continue
		}
		floor := min(natural[i], max(col.min, ansi.StringWidth(col.label)))
		t.widths[i] = floor
		used += floor
	}
	rem := avail - used
	for rem > 0 {
		totalWeight := 0
		for i, col := range columns {
			if col.weight > 0 && t.widths[i] < natural[i] {
				totalWeight += col.weight
			}
		}
		if totalWeight == 0 {
			break
		}
		distributed := 0
		for i, col := range columns {
			if rem <= 0 {
				break
			}
			if col.weight <= 0 || t.widths[i] >= natural[i] {
				continue
			}
			share := (rem * col.weight) / totalWeight
			if share == 0 {
				share = 1
			}
			add := min(natural[i]-t.widths[i], min(share, rem))
			t.widths[i] += add
			rem -= add
			distributed += add
		}
		if distributed == 0 {
			break
		}
	}
	t.width = overhead
	for _, w := range t.widths {
		t.width += w
	}
	return t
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
	active := m.displayPage()
	if m.helpOpen || m.quitConfirm || (m.formatOpen && active != queuePage) {
		return nil
	}
	var row int
	var t table
	switch active {
	case tracks, albums, albumTracks:
		row = m.cursor
		t = m.catalogTable()
	case queuePage:
		if m.queue.confirming || m.queue.actionConfirm != queueActionNone || len(m.queue.sched.Jobs) == 0 {
			return nil
		}
		row = m.queue.cursor
		t = m.queue.table(m.layout().leftWidth, m.visibleIndices(queuePage), m.filterQuery)
	default:
		return nil
	}
	if s.page != active {
		s.page, s.frame = active, 0
	}
	if s.row != row {
		s.row, s.frame = row, 0
	}
	if s.pending {
		return nil
	}
	overflow := t.overflow(row)
	if overflow == 0 {
		s.frame = 0
		return nil
	}
	s.frame %= 2*marqueePause + (overflow+marqueeStep-1)/marqueeStep
	s.pending = true
	return tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tableTick{} })
}

func (t table) lines(cursor, rows, width int, scroll tableScroll) []string {
	return t.render(cursor, rows, width, 0, scroll, defaultTheme())
}

func (t table) render(cursor, rows, width, scrollOff int, scroll tableScroll, th theme) []string {
	bodyWidth := max(1, width)
	visWidth := min(max(0, t.width), bodyWidth)

	formatCell := func(i int, value string, shift int) string {
		cellWidth := t.widths[i]
		offset := min(shift, max(0, ansi.StringWidth(value)-cellWidth))
		cell := ansi.Truncate(value, cellWidth, "…")
		if offset > 0 {
			cell = textWindow(value, offset, cellWidth)
		}
		pad := max(0, cellWidth-ansi.StringWidth(cell))
		if i < len(t.right) && t.right[i] {
			return strings.Repeat(" ", pad) + cell
		}
		return cell + strings.Repeat(" ", pad)
	}

	plainLine := func(values []string, shift int, padFull bool) string {
		var b strings.Builder
		for i, value := range values {
			if i > 0 {
				b.WriteString(tableGap)
			}
			b.WriteString(formatCell(i, value, shift))
		}
		out := ansi.Truncate(b.String(), bodyWidth, "")
		if padFull {
			if gap := visWidth - ansi.StringWidth(out); gap > 0 {
				out += strings.Repeat(" ", gap)
			}
			return out
		}
		return strings.TrimRight(out, " ")
	}

	styledLine := func(values []string, rowTones []cellTone) string {
		if len(rowTones) != len(values) {
			return plainLine(values, 0, false)
		}
		var b strings.Builder
		for i, value := range values {
			if i > 0 {
				b.WriteString(tableGap)
			}
			cell := formatCell(i, value, 0)
			if i == len(values)-1 {
				cell = strings.TrimRight(cell, " ")
			}
			b.WriteString(th.paint(th.toneStyle(rowTones[i]), cell))
		}
		return ansi.Truncate(b.String(), bodyWidth, "")
	}

	lines := []string{th.mutedText(plainLine(t.header, 0, false))}
	start := scrollWindow(cursor, len(t.rows), rows, scrollOff)
	for i := start; i < min(len(t.rows), start+rows); i++ {
		if i == cursor {
			shift := max(0, scroll.frame-marqueePause) * marqueeStep
			lines = append(lines, th.selectedRow(plainLine(t.rows[i], shift, true)))
		} else {
			var rowTones []cellTone
			if i < len(t.tones) {
				rowTones = t.tones[i]
			}
			lines = append(lines, styledLine(t.rows[i], rowTones))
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

func withVersion(base, version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return base
	}
	words := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}), " ") + " "
	}
	if strings.Contains(words(base), words(version)) {
		return base
	}
	return base + " (" + version + ")"
}

func albumTitle(album site.Album) string {
	return withVersion(album.Title, album.Version)
}

func trackTitle(track site.Track) string {
	return withVersion(track.Title, track.Version)
}
