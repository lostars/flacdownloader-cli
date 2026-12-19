package ui

import (
	"context"
	"image"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/download"
	"flacdownloader/internal/metadata"
	"flacdownloader/internal/site"
)

const (
	coverDebounceDelay = 60 * time.Millisecond
	rawCoverPaintDelay = 25 * time.Millisecond
)

type rawCoverRect struct {
	row, col, cols, rows int
}

type coverViewportInfo struct {
	originRow int
	originCol int
	width     int
	height    int
	dedicated bool
}

type coverPreview struct {
	url              string
	loadingURL       string
	fetchCancel      context.CancelFunc
	debounceSeq      int
	errURL           string
	err              string
	img              image.Image
	pngData          []byte
	cache            *previewArtCache
	kittyDetected    bool
	iterm2Detected   bool
	sixelDetected    bool
	trueColorApplied bool
	nextID           uint8
	kittyID          uint8
	kittyURL         string
	kittyCols        int
	kittyRows        int
	pendingKittyID   uint8
	pendingKittyURL  string
	pendingKittyCols int
	pendingKittyRows int
	rawURL           string
	rawMode          coverMode
	rawRect          rawCoverRect
	rawPayload       string
	rawPainted       bool
	rawPaintSeq      int
	pendingRawURL    string
	pendingRawMode   coverMode
	pendingRawCols   int
	pendingRawRows   int
	pendingEncodeURL string
}

type coverDebounce struct {
	seq int
	url string
}

type coverLoaded struct {
	url     string
	img     image.Image
	pngData []byte
	err     error
}

type coverRendered struct {
	url        string
	mode       coverMode
	cols       int
	rows       int
	pngData    []byte
	rawPayload string
	err        error
}

type coverUploaded struct {
	url  string
	id   uint8
	cols int
	rows int
}

type coverRawPaintDue struct {
	seq int
}

func needsEncodedPNG(mode coverMode) bool {
	return mode == coverKitty || mode == coverITerm2
}

func (m *Model) activeCoverURL() string {
	target := m.displayPage()
	if target == detailPage {
		target = m.detailBack
	}
	switch target {
	case albumTracks:
		return strings.TrimSpace(m.album.Cover)
	case albums:
		if real := m.realIndex(albums, m.cursor); real >= 0 && real < len(m.albums) {
			return strings.TrimSpace(m.albums[real].Cover)
		}
	case tracks:
		if real := m.realIndex(tracks, m.cursor); real >= 0 && real < len(m.tracks) {
			return strings.TrimSpace(m.tracks[real].Cover)
		}
	}
	return ""
}

func (m *Model) hasCoverOverlay() bool {
	return m.helpOpen || m.formatOpen || m.quitConfirm || m.queue.open
}

func (m *Model) coverViewport() (coverViewportInfo, bool) {
	active := m.displayPage()
	l := m.layout()
	header := m.headerLines(active, l)
	topGap := 0
	if !l.compact {
		topGap = 1
	}
	bodyH := m.bodyHeightFor(active, l)
	originRow := len(header) + topGap + 1
	if l.split {
		return coverViewportInfo{
			originRow: originRow,
			originCol: l.padX + l.leftWidth + paneDividerWidth + 1,
			width:     l.rightWidth,
			height:    bodyH,
			dedicated: false,
		}, true
	}
	if active == detailPage {
		return coverViewportInfo{
			originRow: originRow,
			originCol: l.padX + 1,
			width:     l.innerWidth,
			height:    bodyH,
			dedicated: true,
		}, true
	}
	return coverViewportInfo{}, false
}

func (m *Model) hasCachedPreviewCover(coverURL string) bool {
	if m.cover.cache != nil && m.cover.cache.has(coverURL) {
		return true
	}
	if m.covers == nil {
		return false
	}
	for _, candidate := range previewCoverURLs(coverURL) {
		if _, ok := m.covers.Peek(candidate); ok {
			return true
		}
	}
	return false
}

func (m *Model) cancelCoverFetch() {
	if m.cover.fetchCancel != nil {
		m.cover.fetchCancel()
		m.cover.fetchCancel = nil
	}
	m.cover.loadingURL = ""
}

func (m *Model) syncActiveCover(debounce bool) tea.Cmd {
	target := m.activeCoverURL()
	if target == "" {
		m.cover.debounceSeq++
		m.cancelCoverFetch()
		clearRaw := m.resetRawCover()
		if !m.hasCoverOverlay() {
			return tea.Batch(clearRaw, m.clearKittyCover())
		}
		return clearRaw
	}
	mode := m.coverMode()
	if !mode.supportsImage() {
		m.cancelCoverFetch()
		return tea.Batch(m.resetRawCover(), m.clearKittyCover())
	}
	if _, ok := m.coverViewport(); !ok {
		m.cancelCoverFetch()
		return tea.Batch(m.resetRawCover(), m.clearKittyCover())
	}
	if m.hasCoverOverlay() && mode.isRawOverlay() {
		return m.clearRawCover()
	}
	if m.cover.url == target && m.cover.img != nil {
		m.cover.debounceSeq++
		return tea.Batch(m.syncCoverRender(), m.prefetchNeighborCovers())
	}
	var clearCmd tea.Cmd
	if m.cover.rawURL != "" && m.cover.rawURL != target {
		clearCmd = m.resetRawCover()
	}
	if m.cover.cache != nil {
		if art, ok := m.cover.cache.get(target); ok && art.img != nil && (!needsEncodedPNG(mode) || len(art.pngData) > 0) {
			m.cancelCoverFetch()
			m.cover.debounceSeq++
			m.cover.errURL, m.cover.err = "", ""
			m.cover.url = target
			m.cover.img = art.img
			m.cover.pngData = art.pngData
			return tea.Batch(clearCmd, m.syncCoverRender(), m.prefetchNeighborCovers())
		}
	}
	if m.client == nil || m.covers == nil {
		return clearCmd
	}
	if m.cover.loadingURL == target {
		return clearCmd
	}
	m.cancelCoverFetch()
	if debounce && m.displayPage() != albumTracks && !m.hasCachedPreviewCover(target) {
		m.cover.debounceSeq++
		seq := m.cover.debounceSeq
		return tea.Batch(clearCmd, tea.Tick(coverDebounceDelay, func(time.Time) tea.Msg {
			return coverDebounce{seq: seq, url: target}
		}))
	}
	m.cover.debounceSeq++
	return tea.Batch(clearCmd, m.fetchCover(target), m.prefetchNeighborCovers())
}

func loadPreviewArt(
	ctx context.Context,
	client *site.Client,
	rawCache *download.CoverCache,
	artCache *previewArtCache,
	coverURL string,
	mode coverMode,
) (previewArt, error) {
	if artCache != nil {
		if art, ok := artCache.get(coverURL); ok && art.img != nil {
			if !needsEncodedPNG(mode) || len(art.pngData) > 0 {
				return art, nil
			}
			pngData, err := encodeKittyPNG(art.img)
			if err != nil {
				return previewArt{}, err
			}
			art.pngData = pngData
			artCache.put(coverURL, art)
			return art, nil
		}
	}
	candidates := previewCoverURLs(coverURL)
	var cover metadata.Cover
	var lastErr error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return previewArt{}, err
		}
		fetched, err := rawCache.Get(ctx, candidate, func(fetchCtx context.Context) (metadata.Cover, error) {
			data, err := client.PreviewCover(fetchCtx, candidate)
			if err != nil {
				return metadata.Cover{}, err
			}
			return metadata.ReadCover(data)
		})
		if err == nil {
			cover = fetched
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		return previewArt{}, lastErr
	}
	img, err := decodeCoverImage(cover.Data)
	if err != nil {
		return previewArt{}, err
	}
	var pngData []byte
	if needsEncodedPNG(mode) {
		pngData, err = encodeKittyPNG(img)
		if err != nil {
			return previewArt{}, err
		}
	}
	art := previewArt{img: img, pngData: pngData}
	if artCache != nil {
		artCache.put(coverURL, art)
	}
	return art, nil
}

func (m *Model) fetchCover(coverURL string) tea.Cmd {
	if coverURL == "" || m.client == nil || m.covers == nil {
		return nil
	}
	mode := m.coverMode()
	if _, ok := m.coverViewport(); !mode.supportsImage() || !ok {
		return nil
	}
	if m.cover.url == coverURL && m.cover.img != nil {
		return m.syncCoverRender()
	}
	if m.cover.loadingURL == coverURL {
		return nil
	}
	m.cancelCoverFetch()
	ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
	m.cover.loadingURL = coverURL
	m.cover.fetchCancel = cancel
	if m.cover.errURL == coverURL {
		m.cover.errURL, m.cover.err = "", ""
	}
	client, rawCache, artCache := m.client, m.covers, m.cover.cache
	return func() tea.Msg {
		defer cancel()
		art, err := loadPreviewArt(ctx, client, rawCache, artCache, coverURL, mode)
		if err != nil {
			return coverLoaded{url: coverURL, err: err}
		}
		return coverLoaded{url: coverURL, img: art.img, pngData: art.pngData}
	}
}

func (m *Model) neighborCoverURLs() []string {
	active := m.displayPage()
	if active != tracks && active != albums {
		return nil
	}
	indices := m.visibleIndices(active)
	count := m.rawCount(active)
	if indices != nil {
		count = len(indices)
	}
	if count <= 1 {
		return nil
	}
	current := m.activeCoverURL()
	seen := map[string]bool{"": true, current: true}
	var urls []string
	for _, delta := range []int{1, 2, -1} {
		pos := m.cursor + delta
		if pos < 0 || pos >= count {
			continue
		}
		real := pos
		if indices != nil {
			real = indices[pos]
		}
		var u string
		if active == tracks && real < len(m.tracks) {
			u = strings.TrimSpace(m.tracks[real].Cover)
		} else if active == albums && real < len(m.albums) {
			u = strings.TrimSpace(m.albums[real].Cover)
		}
		if !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	return urls
}

func (m *Model) prefetchNeighborCovers() tea.Cmd {
	if m.quitting || m.client == nil || m.covers == nil || m.cover.cache == nil {
		return nil
	}
	mode := m.coverMode()
	if _, ok := m.coverViewport(); !mode.supportsImage() || !ok {
		return nil
	}
	urls := m.neighborCoverURLs()
	if len(urls) == 0 {
		return nil
	}
	client, rawCache, artCache, parent := m.client, m.covers, m.cover.cache, m.ctx
	var cmds []tea.Cmd
	for _, target := range urls {
		if !artCache.claimPrefetch(target) {
			continue
		}
		u := target
		cmds = append(cmds, func() tea.Msg {
			defer artCache.releasePrefetch(u)
			select {
			case artCache.prefetchSem <- struct{}{}:
				defer func() { <-artCache.prefetchSem }()
			case <-parent.Done():
				return nil
			}
			ctx, cancel := context.WithTimeout(parent, 10*time.Second)
			defer cancel()
			_, _ = loadPreviewArt(ctx, client, rawCache, artCache, u, mode)
			return nil
		})
	}
	return tea.Batch(cmds...)
}

func (m *Model) syncCoverRender() tea.Cmd {
	target := m.activeCoverURL()
	if target == "" || m.cover.img == nil || m.cover.url != target {
		return nil
	}
	mode := m.coverMode()
	if !mode.supportsImage() {
		return tea.Batch(m.resetRawCover(), m.clearKittyCover())
	}
	vp, ok := m.coverViewport()
	if !ok {
		return tea.Batch(m.resetRawCover(), m.clearKittyCover())
	}
	b := m.cover.img.Bounds()
	cols, rows := coverBoxFor(vp.width, vp.height, b.Dx(), b.Dy(), terminalCellAspect(), vp.dedicated)
	if cols == 0 || rows == 0 {
		return tea.Batch(m.resetRawCover(), m.clearKittyCover())
	}

	var cleanupCmd tea.Cmd
	if mode != coverKitty && (m.cover.kittyID != 0 || m.cover.pendingKittyID != 0) {
		cleanupCmd = m.clearKittyCover()
	}
	if !mode.isRawOverlay() && (m.cover.rawPainted || m.cover.rawURL != "") {
		cleanupCmd = tea.Batch(cleanupCmd, m.resetRawCover())
	}

	if mode == coverKitty {
		if (m.cover.kittyID != 0 && m.cover.kittyURL == target && m.cover.kittyCols == cols && m.cover.kittyRows == rows) ||
			(m.cover.pendingKittyID != 0 && m.cover.pendingKittyURL == target && m.cover.pendingKittyCols == cols && m.cover.pendingKittyRows == rows) {
			return cleanupCmd
		}
		if len(m.cover.pngData) == 0 {
			if m.cover.pendingEncodeURL == target {
				return cleanupCmd
			}
			m.cover.pendingEncodeURL = target
			img := m.cover.img
			u := target
			c, r := cols, rows
			return tea.Batch(cleanupCmd, func() tea.Msg {
				data, err := encodeKittyPNG(img)
				return coverRendered{url: u, mode: coverKitty, cols: c, rows: r, pngData: data, err: err}
			})
		}
		id := m.cover.nextID
		if id < 16 {
			id = 16
		}
		next := id + 1
		if next < 16 {
			next = 16
		}
		m.cover.nextID = next
		var seq strings.Builder
		if m.cover.kittyID != 0 {
			seq.WriteString(kittyDelete(m.cover.kittyID))
		}
		if m.cover.pendingKittyID != 0 && m.cover.pendingKittyID != m.cover.kittyID {
			seq.WriteString(kittyDelete(m.cover.pendingKittyID))
		}
		seq.WriteString(kittyTransmitPNG(id, cols, rows, m.cover.pngData))
		m.cover.kittyID, m.cover.kittyURL, m.cover.kittyCols, m.cover.kittyRows = 0, "", 0, 0
		m.cover.pendingKittyID, m.cover.pendingKittyURL, m.cover.pendingKittyCols, m.cover.pendingKittyRows = id, target, cols, rows
		return tea.Batch(cleanupCmd, tea.Sequence(
			tea.Raw(seq.String()),
			func() tea.Msg {
				return coverUploaded{url: target, id: id, cols: cols, rows: rows}
			},
		))
	}

	if mode.isRawOverlay() {
		if m.hasCoverOverlay() {
			return tea.Batch(cleanupCmd, m.clearRawCover())
		}
		rect := rawCoverRect{row: vp.originRow, col: vp.originCol, cols: cols, rows: rows}
		if mode == coverITerm2 {
			if len(m.cover.pngData) == 0 {
				if m.cover.pendingEncodeURL == target {
					return cleanupCmd
				}
				m.cover.pendingEncodeURL = target
				img := m.cover.img
				u := target
				c, r := cols, rows
				return tea.Batch(cleanupCmd, func() tea.Msg {
					data, err := encodeKittyPNG(img)
					return coverRendered{url: u, mode: coverITerm2, cols: c, rows: r, pngData: data, err: err}
				})
			}
			if m.cover.rawURL == target && m.cover.rawMode == coverITerm2 && m.cover.rawRect.cols == cols && m.cover.rawRect.rows == rows && m.cover.rawPayload != "" {
				if m.cover.rawPainted && m.cover.rawRect == rect {
					return cleanupCmd
				}
				clearOld := m.clearRawCover()
				m.cover.rawRect = rect
				return tea.Batch(cleanupCmd, clearOld, m.scheduleRawCoverPaint())
			}
			payload := iterm2EncodeSeq(cols, rows, m.cover.pngData)
			if payload == "" {
				return cleanupCmd
			}
			clearOld := m.clearRawCover()
			m.cover.rawURL = target
			m.cover.rawMode = coverITerm2
			m.cover.rawRect = rect
			m.cover.rawPayload = payload
			return tea.Batch(cleanupCmd, clearOld, m.scheduleRawCoverPaint())
		}

		// coverSixel
		cellW, cellH, okPx := cellPixelsFunc()
		if okPx {
			if m.cover.rawURL == target && m.cover.rawMode == coverSixel && m.cover.rawRect.cols == cols && m.cover.rawRect.rows == rows && m.cover.rawPayload != "" {
				if m.cover.rawPainted && m.cover.rawRect == rect {
					return cleanupCmd
				}
				clearOld := m.clearRawCover()
				m.cover.rawRect = rect
				return tea.Batch(cleanupCmd, clearOld, m.scheduleRawCoverPaint())
			}
			if m.cover.pendingRawURL == target && m.cover.pendingRawMode == coverSixel && m.cover.pendingRawCols == cols && m.cover.pendingRawRows == rows {
				return cleanupCmd
			}
			clearOld := m.clearRawCover()
			m.cover.pendingRawURL, m.cover.pendingRawMode = target, coverSixel
			m.cover.pendingRawCols, m.cover.pendingRawRows = cols, rows
			img := m.cover.img
			u := target
			c, r := cols, rows
			return tea.Batch(cleanupCmd, clearOld, func() tea.Msg {
				payload := encodeSixelSeq(img, c, r, cellW, cellH)
				return coverRendered{url: u, mode: coverSixel, cols: c, rows: r, rawPayload: payload}
			})
		}
	}

	return cleanupCmd
}

func (m *Model) scheduleRawCoverPaint() tea.Cmd {
	m.cover.rawPaintSeq++
	seq := m.cover.rawPaintSeq
	return tea.Tick(rawCoverPaintDelay, func(time.Time) tea.Msg {
		return coverRawPaintDue{seq: seq}
	})
}

func (m *Model) clearRawCover() tea.Cmd {
	m.cover.rawPaintSeq++
	if !m.cover.rawPainted {
		return nil
	}
	rect := m.cover.rawRect
	m.cover.rawPainted = false
	seq := rawOverlayClearSeq(rect.row, rect.col, rect.cols, rect.rows)
	if seq == "" {
		return nil
	}
	return tea.Raw(seq)
}

func (m *Model) resetRawCover() tea.Cmd {
	cmd := m.clearRawCover()
	m.cover.rawURL = ""
	m.cover.rawMode = coverNone
	m.cover.rawRect = rawCoverRect{}
	m.cover.rawPayload = ""
	m.cover.pendingRawURL = ""
	m.cover.pendingRawMode = coverNone
	m.cover.pendingRawCols = 0
	m.cover.pendingRawRows = 0
	return cmd
}

func (m *Model) clearKittyCover() tea.Cmd {
	if m.cover.kittyID == 0 && m.cover.pendingKittyID == 0 {
		return nil
	}
	var seq strings.Builder
	if m.cover.kittyID != 0 {
		seq.WriteString(kittyDelete(m.cover.kittyID))
	}
	if m.cover.pendingKittyID != 0 && m.cover.pendingKittyID != m.cover.kittyID {
		seq.WriteString(kittyDelete(m.cover.pendingKittyID))
	}
	m.cover.kittyID, m.cover.kittyURL, m.cover.kittyCols, m.cover.kittyRows = 0, "", 0, 0
	m.cover.pendingKittyID, m.cover.pendingKittyURL, m.cover.pendingKittyCols, m.cover.pendingKittyRows = 0, "", 0, 0
	return tea.Raw(seq.String())
}
