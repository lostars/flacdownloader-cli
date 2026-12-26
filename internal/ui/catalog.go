package ui

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type sourceStatus struct {
	source site.Source
	status site.Availability
}

type loaded struct {
	id           int
	dest         page
	openFormats  bool
	autoPrefer   bool
	enqueueAlbum bool
	enqueueBatch bool
	fromAlbum    bool
	err          error
	appendPage   bool
	tracks       []site.Track
	batchTasks   []download.Task
	batchFailed  int
	topCharts    *site.TopCharts
	albums       []site.Album
	album        site.Album
	formats      []site.Format
	resolved     *site.Track
	more         bool
	advance      int
	navPrev      *navSnapshot
	applyTarget  bool
	targetSource site.Source
	targetAlbum  bool
	targetQuery  string
}

func (m *Model) captureNavSnapshot() navSnapshot {
	p := m.page
	if p == detailPage {
		p = m.detailBack
	}
	return navSnapshot{
		page:          p,
		source:        m.source,
		albumMode:     m.albumMode,
		topMode:       m.topMode,
		queryText:     m.queryText,
		offset:        m.offset,
		more:          m.more,
		resultPageIdx: m.resultPageIdx,
		trackPages:    slices.Clone(m.trackPages),
		albumPages:    slices.Clone(m.albumPages),
		topCharts:     m.topCharts,
		topTabs:       slices.Clone(m.topTabs),
		topTabIdx:     m.topTabIdx,
		tracks:        slices.Clone(m.tracks),
		albums:        slices.Clone(m.albums),
		album:         m.album,
		albumFormats:  slices.Clone(m.albumFormats),
		selected:      maps.Clone(m.selected),
		cursor:        m.cursor,
		scrollOff:     m.scrollOff,
	}
}

func (m *Model) pushNavSnapshot(snap navSnapshot) {
	if snap.page != tracks && snap.page != albums && snap.page != albumTracks {
		return
	}
	if len(m.navStack) >= maxNavStackDepth {
		copy(m.navStack, m.navStack[1:])
		m.navStack[len(m.navStack)-1] = snap
		return
	}
	m.navStack = append(m.navStack, snap)
}

func (m *Model) popNavSnapshot() bool {
	n := len(m.navStack)
	if n == 0 {
		return false
	}
	snap := m.navStack[n-1]
	m.navStack = m.navStack[:n-1]
	m.page = snap.page
	m.source = snap.source
	m.albumMode = snap.albumMode
	m.topMode = snap.topMode
	m.queryText = snap.queryText
	m.offset = snap.offset
	m.more = snap.more
	m.resultPageIdx = snap.resultPageIdx
	m.trackPages = snap.trackPages
	m.albumPages = snap.albumPages
	m.topCharts = snap.topCharts
	m.topTabs = snap.topTabs
	m.topTabIdx = snap.topTabIdx
	m.tracks = snap.tracks
	m.albums = snap.albums
	m.album = snap.album
	m.albumFormats = snap.albumFormats
	m.selected = snap.selected
	m.cursor = snap.cursor
	m.scrollOff = snap.scrollOff
	m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
	m.catalogRev++
	return true
}

func (m *Model) cancelLoad() {
	if !m.loading {
		return
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.requestID++
	m.loading = false
	m.spinnerFrame = 0
}

func (m *Model) load(operation func(context.Context) loaded) tea.Cmd {
	if m.loading && m.cancel != nil {
		m.cancel()
	}
	m.loading, m.status = true, ""
	m.spinnerFrame = 0
	m.requestID++
	id := m.requestID
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		out := operation(ctx)
		out.id = id
		return out
	}
}

func (m *Model) checkSourceStatus(source site.Source) tea.Cmd {
	if source == "" || source == site.Deezer || m.client == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 8*time.Second)
		defer cancel()
		status, _ := m.client.Status(ctx, source)
		return sourceStatus{source, status}
	}
}

func (m *Model) applySearchTarget(idx int) tea.Cmd {
	if idx < 0 || idx >= len(searchTargets) {
		return nil
	}
	t := searchTargets[idx]
	m.source = t.source
	m.albumMode = t.albumMode
	m.topMode = false
	m.queryPick = false
	m.note, m.status = "", ""
	return m.checkSourceStatus(t.source)
}

func (m *Model) isHomeQuery() bool {
	return m.page == query && !m.queryReturnQueue && m.queryReturnPage == query
}

func (m *Model) openTopCharts() tea.Cmd {
	var navPrev *navSnapshot
	if m.page == tracks || m.page == albums || m.page == albumTracks {
		snap := m.captureNavSnapshot()
		navPrev = &snap
	} else {
		m.navStack = nil
	}
	m.queryPick = false
	m.resetHistoryBrowse()
	m.note, m.status = "", ""
	if navPrev == nil {
		m.albumMode, m.topMode, m.more, m.resultPageIdx = false, true, false, 0
		m.trackPages = nil
	}
	return m.load(func(ctx context.Context) loaded {
		charts, err := m.client.TopCharts(ctx)
		return loaded{dest: tracks, topCharts: &charts, err: err, navPrev: navPrev}
	})
}

func (m *Model) switchTopTab(idx int) tea.Cmd {
	if !m.topMode || len(m.topTabs) == 0 {
		return nil
	}
	n := len(m.topTabs)
	idx = ((idx % n) + n) % n
	m.topTabIdx = idx
	m.tracks = m.topTabs[idx].Tracks
	m.cursor = 0
	m.scrollOff = 0
	m.selected = nil
	m.exitVisual(false)
	m.clearFilter()
	m.status = ""
	m.catalogRev++
	return m.syncActiveCover(false)
}

func (m *Model) albumOptions() []site.Format {
	if len(m.albumFormats) > 0 {
		return m.albumFormats
	}
	if m.album.Source == site.Tidal {
		return nil
	}
	return m.album.Formats()
}

func (m *Model) fetchAlbum(ctx context.Context, source site.Source, id site.ID) (site.Album, []site.Format, error) {
	return m.client.AlbumWithFormats(ctx, source, id)
}

func (m *Model) desiredPageSize() int {
	l := m.layout()
	overhead := 4 // header (1) + footer (2) + table header (1)
	if !l.compact {
		overhead += 2 // top and bottom breathing room
	}
	return min(max(l.height-overhead, 10), 50)
}

func (m *Model) hasNextPage() bool {
	if m.topMode {
		return false
	}
	switch m.page {
	case tracks:
		if len(m.trackPages) == 0 {
			return m.more
		}
		if m.resultPageIdx+1 < len(m.trackPages) {
			return true
		}
		return m.trackPages[len(m.trackPages)-1].hasMore
	case albums:
		if len(m.albumPages) == 0 {
			return m.more
		}
		if m.resultPageIdx+1 < len(m.albumPages) {
			return true
		}
		return m.albumPages[len(m.albumPages)-1].hasMore
	default:
		return false
	}
}

func (m *Model) hasPrevPage() bool {
	return !m.topMode && (m.page == tracks || m.page == albums) && m.resultPageIdx > 0
}

func (m *Model) isPaginated(active page) bool {
	if m.topMode || (active != tracks && active != albums) {
		return false
	}
	if active == tracks {
		return len(m.trackPages) > 1 || m.hasNextPage()
	}
	return len(m.albumPages) > 1 || m.hasNextPage()
}

func (m *Model) switchResultPage(idx int) tea.Cmd {
	m.cancelLoad()
	m.resultPageIdx = idx
	m.cursor = 0
	m.scrollOff = 0
	m.selected = nil
	m.exitVisual(false)
	m.clearFilter()
	m.status = ""
	if m.page == tracks && idx >= 0 && idx < len(m.trackPages) {
		m.tracks = m.trackPages[idx].items
	} else if m.page == albums && idx >= 0 && idx < len(m.albumPages) {
		m.albums = m.albumPages[idx].items
	}
	m.more = m.hasNextPage()
	m.catalogRev++
	return m.syncActiveCover(false)
}

func (m *Model) prevPage() tea.Cmd {
	if !m.hasPrevPage() {
		return nil
	}
	return m.switchResultPage(m.resultPageIdx - 1)
}

func (m *Model) nextPage() tea.Cmd {
	switch m.page {
	case tracks:
		if m.resultPageIdx+1 < len(m.trackPages) {
			return m.switchResultPage(m.resultPageIdx + 1)
		}
	case albums:
		if m.resultPageIdx+1 < len(m.albumPages) {
			return m.switchResultPage(m.resultPageIdx + 1)
		}
	default:
		return nil
	}
	if !m.hasNextPage() {
		return nil
	}
	return m.search(true)
}

func (m *Model) search(appendPage bool) tea.Cmd {
	return m.searchWithNav(appendPage, nil)
}

func (m *Model) searchWithNav(appendPage bool, navPrev *navSnapshot) tea.Cmd {
	q, offset, source, albumsOnly := m.queryText, m.offset, m.source, m.albumMode
	limit := m.desiredPageSize()
	return m.load(func(ctx context.Context) loaded {
		if strings.Contains(q, "://") {
			target := site.ClassifyURL(q)
			switch target.Kind {
			case site.URLAlbum:
				album, opts, err := m.fetchAlbum(ctx, target.Source, target.AlbumID)
				return loaded{dest: albumTracks, album: album, formats: opts, err: err, navPrev: navPrev}
			case site.URLUnsupportedAlbum:
				return loaded{err: i18n.Error(
					"Deezer album URLs are not supported yet (use Qobuz/TIDAL albums or single track URLs)",
					"暂不支持 Deezer 专辑链接（请使用 Qobuz/TIDAL 专辑链接或单曲链接）",
				)}
			case site.URLTrack:
				t, err := m.client.Resolve(ctx, target.Source, q)
				return loaded{err: err, resolved: &t}
			default:
				return loaded{err: i18n.Error(
					"please enter a Qobuz, TIDAL, or Deezer track or album URL",
					"请输入 Qobuz、TIDAL 或 Deezer 的单曲或专辑链接",
				)}
			}
		}
		if albumsOnly {
			var result site.Albums
			var err error
			if source == site.Tidal {
				result, err = m.client.SearchTidalAlbumsWithLimit(ctx, q, offset, limit)
			} else {
				result, err = m.client.SearchAlbums(ctx, q, offset)
			}
			return loaded{dest: albums, albums: result.Albums, err: err, more: result.HasMore, advance: len(result.Albums), appendPage: appendPage, navPrev: navPrev}
		}
		result, err := m.client.SearchWithLimit(ctx, source, q, offset, limit)
		return loaded{dest: tracks, tracks: result.Tracks, err: err, more: result.HasMore, advance: len(result.Tracks), appendPage: appendPage, navPrev: navPrev}
	})
}

func (m *Model) searchTargetWithNav(source site.Source, albumMode bool, q string, navPrev *navSnapshot) tea.Cmd {
	limit := m.desiredPageSize()
	return m.load(func(ctx context.Context) loaded {
		if albumMode {
			var result site.Albums
			var err error
			if source == site.Tidal {
				result, err = m.client.SearchTidalAlbumsWithLimit(ctx, q, 0, limit)
			} else {
				result, err = m.client.SearchAlbums(ctx, q, 0)
			}
			return loaded{
				dest:         albums,
				albums:       result.Albums,
				err:          err,
				more:         result.HasMore,
				advance:      len(result.Albums),
				navPrev:      navPrev,
				applyTarget:  true,
				targetSource: source,
				targetAlbum:  true,
				targetQuery:  q,
			}
		}
		result, err := m.client.SearchWithLimit(ctx, source, q, 0, limit)
		return loaded{
			dest:         tracks,
			tracks:       result.Tracks,
			err:          err,
			more:         result.HasMore,
			advance:      len(result.Tracks),
			navPrev:      navPrev,
			applyTarget:  true,
			targetSource: source,
			targetAlbum:  false,
			targetQuery:  q,
		}
	})
}

func (m *Model) selectTrack(t site.Track, resolve, autoPrefer bool) tea.Cmd {
	if !t.Available() {
		m.status = i18n.T("This track is unavailable in the current region", "此曲在当前地区不可用")
		return nil
	}
	// Deezer uses fixed formats and its download endpoints only need url/title/artist,
	// so both search results and Top Charts can open/apply formats immediately.
	if t.Source == site.Deezer {
		if opts, ok := m.client.CachedFormats(t); ok {
			if autoPrefer {
				return m.enqueueWithPreferPolicy([]site.Track{t}, opts, false)
			}
			m.openFormatModal([]site.Track{t}, opts, false)
			return nil
		}
	}
	if !resolve && m.client != nil {
		if opts, ok := m.client.CachedFormats(t); ok {
			if autoPrefer {
				return m.enqueueWithPreferPolicy([]site.Track{t}, opts, false)
			}
			m.openFormatModal([]site.Track{t}, opts, false)
			return nil
		}
	}
	return m.load(func(ctx context.Context) loaded {
		if resolve {
			enriched, err := m.client.Resolve(ctx, t.Source, t.URL)
			if err != nil {
				return loaded{err: err}
			}
			t = enriched
		}
		options, err := m.client.Formats(ctx, t)
		return loaded{
			openFormats: true,
			autoPrefer:  autoPrefer,
			fromAlbum:   false,
			formats:     options,
			tracks:      []site.Track{t},
			err:         err,
		}
	})
}

func batchPolicyFormats() []site.Format {
	return []site.Format{
		{ID: "max", Label: i18n.T("MAX · Best available per track", "MAX · 每首自动匹配最高可用音质")},
		{ID: "flac_high", Label: i18n.T("FLAC HIGH · 24-bit Hi-Res (auto-fallback)", "FLAC HIGH · Hi-Res 无损（不可用自动降级）")},
		{ID: "flac_cd", Label: i18n.T("FLAC CD · 16-bit/44.1kHz (auto-fallback)", "FLAC CD · CD 无损（不可用自动降级）")},
		{ID: "mp3_320", Label: i18n.T("MP3 320 · 320 kbps (auto-fallback)", "MP3 320 · 320 kbps（不可用自动降级）")},
		{ID: "mp3_128", Label: i18n.T("MP3 128 · 128 kbps (auto-fallback)", "MP3 128 · 128 kbps（不可用自动降级）")},
	}
}

func (m *Model) batchResolveAndEnqueue(candidates []site.Track, policy string, resolve bool) tea.Cmd {
	batch := append([]site.Track(nil), candidates...)
	return m.load(func(ctx context.Context) loaded {
		tasks := make([]download.Task, 0, len(batch))
		failed := 0
		var firstErr error
		for _, t := range batch {
			if ctx.Err() != nil {
				return loaded{err: ctx.Err()}
			}
			if !t.Available() {
				failed++
				continue
			}
			cur := t
			if resolve && cur.Source != site.Deezer {
				enriched, err := m.client.Resolve(ctx, cur.Source, cur.URL)
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					failed++
					continue
				}
				cur = enriched
			}
			opts, err := m.client.Formats(ctx, cur)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				failed++
				continue
			}
			format, ok := site.SelectFormat(opts, policy)
			if !ok {
				failed++
				continue
			}
			tasks = append(tasks, download.Task{Track: cur, Format: format})
		}
		if len(tasks) == 0 {
			if firstErr != nil {
				return loaded{err: firstErr}
			}
			return loaded{err: i18n.Error("no downloadable format available for selected tracks", "所选曲目没有可下载的音质格式")}
		}
		return loaded{enqueueBatch: true, batchTasks: tasks, batchFailed: failed}
	})
}

func (m *Model) finishLoad(msg loaded) tea.Cmd {
	if msg.id != m.requestID || !m.loading {
		return nil
	}
	m.loading = false
	m.spinnerFrame = 0
	m.cancel = nil
	if msg.err != nil {
		m.status = msg.err.Error()
		return nil
	}
	if msg.resolved != nil {
		return m.selectTrack(*msg.resolved, false, false)
	}
	if msg.enqueueAlbum {
		if len(msg.album.Tracks) == 0 {
			m.status = i18n.T("Album has no downloadable tracks", "该专辑没有可下载的曲目")
			return nil
		}
		available := msg.album.AvailableTracks()
		if len(available) == 0 {
			m.status = i18n.T("All tracks in this album are unavailable in the current region", "该专辑所有曲目在当前地区均不可用")
			return nil
		}
		format, ok := site.SelectFormat(msg.formats, m.cfg.PreferPolicy)
		if !ok {
			m.status = i18n.T("No downloadable format available", "没有可下载的音质格式")
			return nil
		}
		alb := msg.album
		tasks := make([]download.Task, 0, len(available))
		for _, track := range available {
			tasks = append(tasks, download.Task{Track: track, Format: format, Album: &alb})
		}
		cmd := m.enqueue(tasks, albumTitle(alb))
		if skipped := len(msg.album.Tracks) - len(available); skipped > 0 {
			m.showToast(i18n.Tf("Skipped %d unavailable track(s)", "已自动跳过 %d 首地区不可用曲目", skipped))
		}
		return cmd
	}
	if msg.enqueueBatch {
		return m.enqueueBatchTracks(msg.batchTasks, msg.batchFailed)
	}
	if msg.openFormats {
		if msg.autoPrefer && strings.TrimSpace(m.cfg.PreferPolicy) != "" {
			return m.enqueueWithPreferPolicy(msg.tracks, msg.formats, msg.fromAlbum)
		}
		m.openFormatModal(msg.tracks, msg.formats, msg.fromAlbum)
		return nil
	}
	m.closeFormatModal()
	if msg.navPrev != nil {
		m.pushNavSnapshot(*msg.navPrev)
	}
	if msg.applyTarget {
		m.source = msg.targetSource
		m.albumMode = msg.targetAlbum
		m.topMode = false
		m.queryText = msg.targetQuery
		m.offset, m.more, m.resultPageIdx = 0, false, 0
		m.trackPages, m.albumPages = nil, nil
	}
	m.page = msg.dest
	m.cursor = 0
	m.scrollOff = 0
	m.clearFilter()
	m.exitVisual(false)
	switch msg.dest {
	case tracks:
		m.selected = nil
		if msg.topCharts != nil {
			m.albumMode = false
			m.topMode = true
			m.topCharts = *msg.topCharts
			m.topTabs = m.topCharts.Tabs()
			m.topTabIdx = m.topCharts.DefaultTabIndex()
			if m.topTabIdx >= 0 && m.topTabIdx < len(m.topTabs) {
				m.tracks = m.topTabs[m.topTabIdx].Tracks
			} else {
				m.tracks = nil
			}
			m.trackPages = nil
			m.resultPageIdx = 0
			m.offset = 0
			m.more = false
			m.catalogRev++
			return m.syncActiveCover(false)
		}
		if msg.appendPage {
			if len(msg.tracks) == 0 {
				if n := len(m.trackPages); n > 0 {
					m.trackPages[n-1].hasMore = false
				}
				m.more = false
				return m.showToast(i18n.T("No more results", "没有更多结果了"))
			}
			m.offset += msg.advance
			hasMore := msg.more && msg.advance != 0
			m.trackPages = append(m.trackPages, resultPage[site.Track]{
				items:      msg.tracks,
				hasMore:    hasMore,
				nextOffset: m.offset,
			})
			m.resultPageIdx = len(m.trackPages) - 1
			m.tracks = msg.tracks
		} else {
			m.offset = msg.advance
			hasMore := msg.more && msg.advance != 0
			m.trackPages = []resultPage[site.Track]{{
				items:      msg.tracks,
				hasMore:    hasMore,
				nextOffset: m.offset,
			}}
			m.resultPageIdx = 0
			m.tracks = msg.tracks
		}
		m.more = m.hasNextPage()
		m.catalogRev++
		return m.syncActiveCover(false)
	case albums:
		if msg.appendPage {
			if len(msg.albums) == 0 {
				if n := len(m.albumPages); n > 0 {
					m.albumPages[n-1].hasMore = false
				}
				m.more = false
				return m.showToast(i18n.T("No more results", "没有更多结果了"))
			}
			m.offset += msg.advance
			hasMore := msg.more && msg.advance != 0
			m.albumPages = append(m.albumPages, resultPage[site.Album]{
				items:      msg.albums,
				hasMore:    hasMore,
				nextOffset: m.offset,
			})
			m.resultPageIdx = len(m.albumPages) - 1
			m.albums = msg.albums
		} else {
			m.offset = msg.advance
			hasMore := msg.more && msg.advance != 0
			m.albumPages = []resultPage[site.Album]{{
				items:      msg.albums,
				hasMore:    hasMore,
				nextOffset: m.offset,
			}}
			m.resultPageIdx = 0
			m.albums = msg.albums
		}
		m.more = m.hasNextPage()
		m.catalogRev++
		return m.syncActiveCover(false)
	case albumTracks:
		m.album = msg.album
		m.albumFormats = msg.formats
		m.selected = make(map[int]bool, len(m.album.Tracks))
		for i, t := range m.album.Tracks {
			if t.Available() {
				m.selected[i] = true
			}
		}
		m.catalogRev++
		return m.syncActiveCover(false)
	}
	return nil
}
