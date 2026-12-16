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

const coverDebounceDelay = 60 * time.Millisecond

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
	halfLines        []string
	halfCols         int
	halfRows         int
	pendingHalfURL   string
	pendingHalfCols  int
	pendingHalfRows  int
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
	url       string
	mode      coverMode
	cols      int
	rows      int
	pngData   []byte
	halfLines []string
	err       error
}

type coverUploaded struct {
	url  string
	id   uint8
	cols int
	rows int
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

func (m *Model) coverViewport() (width, height int, ok bool) {
	l := m.layout()
	rightH := max(1, l.height-5)
	if l.split {
		return l.rightWidth, rightH, true
	}
	if m.displayPage() == detailPage {
		return l.innerWidth, rightH, true
	}
	return 0, 0, false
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
		if !m.queue.open && !m.helpOpen && !m.formatOpen && !m.quitConfirm {
			return m.clearKittyCover()
		}
		return nil
	}
	mode := m.coverMode()
	if mode == coverNone {
		m.cancelCoverFetch()
		return m.clearKittyCover()
	}
	if _, _, ok := m.coverViewport(); !ok {
		m.cancelCoverFetch()
		return m.clearKittyCover()
	}
	if m.cover.url == target && m.cover.img != nil {
		m.cover.debounceSeq++
		return tea.Batch(m.syncCoverRender(), m.prefetchNeighborCovers())
	}
	if m.cover.cache != nil {
		if art, ok := m.cover.cache.get(target); ok && art.img != nil && (mode != coverKitty || len(art.pngData) > 0) {
			m.cancelCoverFetch()
			m.cover.debounceSeq++
			m.cover.errURL, m.cover.err = "", ""
			m.cover.url = target
			m.cover.img = art.img
			m.cover.pngData = art.pngData
			m.cover.halfLines = nil
			m.cover.halfCols, m.cover.halfRows = 0, 0
			return tea.Batch(m.syncCoverRender(), m.prefetchNeighborCovers())
		}
	}
	if m.client == nil || m.covers == nil {
		return nil
	}
	if m.cover.loadingURL == target {
		return nil
	}
	m.cancelCoverFetch()
	if debounce && m.displayPage() != albumTracks && !m.hasCachedPreviewCover(target) {
		m.cover.debounceSeq++
		seq := m.cover.debounceSeq
		return tea.Tick(coverDebounceDelay, func(time.Time) tea.Msg {
			return coverDebounce{seq: seq, url: target}
		})
	}
	m.cover.debounceSeq++
	return tea.Batch(m.fetchCover(target), m.prefetchNeighborCovers())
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
			if mode != coverKitty || len(art.pngData) > 0 {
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
	if mode == coverKitty {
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
	if _, _, ok := m.coverViewport(); mode == coverNone || !ok {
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
	if _, _, ok := m.coverViewport(); mode == coverNone || !ok {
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
	if mode == coverNone {
		return m.clearKittyCover()
	}
	viewW, viewH, ok := m.coverViewport()
	if !ok {
		return nil
	}
	b := m.cover.img.Bounds()
	cols, rows := coverBox(viewW, viewH, b.Dx(), b.Dy(), terminalCellAspect())
	if cols == 0 || rows == 0 {
		return nil
	}
	if mode == coverKitty {
		if (m.cover.kittyID != 0 && m.cover.kittyURL == target && m.cover.kittyCols == cols && m.cover.kittyRows == rows) ||
			(m.cover.pendingKittyID != 0 && m.cover.pendingKittyURL == target && m.cover.pendingKittyCols == cols && m.cover.pendingKittyRows == rows) {
			return nil
		}
		if len(m.cover.pngData) == 0 {
			if m.cover.pendingEncodeURL == target {
				return nil
			}
			m.cover.pendingEncodeURL = target
			img := m.cover.img
			u := target
			c, r := cols, rows
			return func() tea.Msg {
				data, err := encodeKittyPNG(img)
				return coverRendered{url: u, mode: coverKitty, cols: c, rows: r, pngData: data, err: err}
			}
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
		return tea.Sequence(
			tea.Raw(seq.String()),
			func() tea.Msg {
				return coverUploaded{url: target, id: id, cols: cols, rows: rows}
			},
		)
	}
	if len(m.cover.halfLines) == rows && m.cover.halfCols == cols && m.cover.halfRows == rows {
		return nil
	}
	if m.cover.pendingHalfURL == target && m.cover.pendingHalfCols == cols && m.cover.pendingHalfRows == rows {
		return nil
	}
	m.cover.pendingHalfURL, m.cover.pendingHalfCols, m.cover.pendingHalfRows = target, cols, rows
	img := m.cover.img
	u := target
	c, r := cols, rows
	return func() tea.Msg {
		lines := renderHalfBlock(img, c, r)
		return coverRendered{url: u, mode: coverHalfBlock, cols: c, rows: r, halfLines: lines}
	}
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
