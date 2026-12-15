package ui

import (
	"context"
	"image"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/metadata"
	"flacdownloader/internal/site"
)

type page uint8

const (
	query page = iota
	tracks
	albums
	albumTracks
	detailPage
	queuePage
)

type textInput struct {
	value []rune
	at    int
}

type Model struct {
	ctx    context.Context
	client *site.Client
	cfg    config.Config
	paths  config.Paths
	debug  bool

	page            page
	detailBack      page
	formatOpen      bool
	formatFromAlbum bool
	formatCursor    int
	formatScrollOff int
	source                     site.Source
	albumMode                  bool
	topMode                    bool
	cursor, width, height      int
	scrollOff                  int
	theme                      theme
	input                      textInput
	queryPick                  bool
	queryPickCursor            int
	queryReturnPage            page
	queryReturnCursor          int
	queryReturnQueue           bool
	searchHistory              []string
	historyPos                 int
	historyDraft               []rune
	status, note               string
	toastUntil                 time.Time
	maintenance                bool
	helpOpen                   bool
	quitConfirm                bool
	quitChoice                 int
	pendingG                   bool
	filterActive               bool
	filterInput                textInput
	filterQuery                string
	visualMode                 bool
	visualAnchor               int
	visualValue                bool
	visualBase                 map[int]bool
	tableScroll                tableScroll
	catalogRev                 int
	tableCache                 tableCache
	bodyCache                  []string

	grantExpiry   time.Time
	grantRejected bool
	remain        *int
	statusNow     time.Time
	statusPending bool
	savePending   bool
	saveDirty     bool

	requestID     int
	loading       bool
	cancel        context.CancelFunc
	queryText     string
	offset        int
	more          bool
	resultPageIdx int
	trackPages    []resultPage[site.Track]
	albumPages    []resultPage[site.Album]
	topCharts     site.TopCharts
	topTabs       []site.TopChartTab
	topTabIdx     int
	tracks        []site.Track
	albums        []site.Album
	album        site.Album
	albumFormats []site.Format
	selected     map[int]bool
	candidates   []site.Track
	formats      []site.Format

	covers   *download.CoverCache
	cover    coverPreview
	queue    downloadQueue
	quitting bool
}

type resultPage[T any] struct {
	items      []T
	hasMore    bool
	nextOffset int
}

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

type coverUploaded struct {
	url  string
	id   uint8
	cols int
	rows int
}

func New(ctx context.Context, client *site.Client, cfg config.Config, paths config.Paths) *Model {
	now := time.Now()
	expiry, _ := config.Expiry(cfg.FDSP)
	return &Model{
		ctx: ctx, client: client, cfg: cfg, paths: paths,
		page: query, source: site.Qobuz, queryReturnPage: query,
		width: 80, height: 24, theme: defaultTheme(), statusNow: now, grantExpiry: expiry,
		covers: download.NewCoverCache(0, 0),
		cover:  coverPreview{cache: newPreviewArtCache(64)},
	}
}

func (m *Model) SetDebug(enabled bool) {
	m.debug = enabled
	m.bodyCache = nil
}

type maintenanceStatus bool

type startupCheckWarning string

type sourceStatus struct {
	source site.Source
	status site.Availability
}

type configSaved struct {
	err error
}

func (m *Model) showToast(text string) tea.Cmd {
	m.note = text
	now := time.Now()
	if m.statusNow.After(now) {
		now = m.statusNow
	}
	m.toastUntil = now.Add(2500 * time.Millisecond)
	return nil
}

func (m *Model) startupCheck() tea.Cmd {
	cfg := m.cfg
	client := m.client
	ctxBase := m.ctx
	return func() tea.Msg {
		if server := strings.TrimSpace(cfg.CFBypassForScrapingServer); server != "" {
			if client == nil {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctxBase, 8*time.Second)
			defer cancel()
			if err := client.CheckBypass(ctx, server, cfg.CFBypassForScrapingServerToken); err != nil {
				if ctxBase.Err() != nil {
					return nil
				}
				return startupCheckWarning(i18n.Tf("Bypass check failed: %s", "Bypass 检查失败：%s", err.Error()))
			}
			return nil
		}

		grant := strings.TrimSpace(cfg.FDSP)
		if grant == "" {
			return startupCheckWarning(i18n.T("fd_sp is not configured; set fd_sp or bypass server before downloading", "未配置 fd_sp，下载前请配置 fd_sp 或 bypass 服务"))
		}
		exp, err := config.Expiry(grant)
		if err != nil {
			return startupCheckWarning(i18n.T("fd_sp format is invalid; check your config", "fd_sp 格式无效，请检查配置"))
		}
		if !exp.After(time.Now()) {
			return startupCheckWarning(i18n.T("fd_sp has expired; please renew it", "fd_sp 已过期，请更新配置"))
		}
		return nil
	}
}

func (m *Model) Init() tea.Cmd {
	maintenance := func() tea.Msg {
		if m.client == nil {
			return maintenanceStatus(false)
		}
		ctx, cancel := context.WithTimeout(m.ctx, 8*time.Second)
		defer cancel()
		enabled, err := m.client.Maintenance(ctx)
		return maintenanceStatus(enabled && err == nil)
	}
	return tea.Batch(maintenance, m.startupCheck(), tea.RequestBackgroundColor, tea.RequestTerminalVersion, m.statusClock())
}

type loaded struct {
	id          int
	dest        page
	openFormats bool
	fromAlbum   bool
	err         error
	appendPage  bool
	tracks      []site.Track
	topCharts   *site.TopCharts
	albums      []site.Album
	album       site.Album
	formats     []site.Format
	resolved    *site.Track
	more        bool
	advance     int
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
}

func (m *Model) load(operation func(context.Context) loaded) tea.Cmd {
	if m.loading && m.cancel != nil {
		m.cancel()
	}
	m.loading, m.status = true, ""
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

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case statusTick:
		m.statusPending = false
		if msg.now.After(m.statusNow) {
			m.statusNow = msg.now
		}
		if !m.toastUntil.IsZero() && !m.statusNow.Before(m.toastUntil) {
			m.note = ""
			m.toastUntil = time.Time{}
		}
		m.queue.sample(m.statusNow)
		return m, m.statusClock()
	case workerEvent:
		if m.displayPage() == queuePage {
			m.bodyCache = nil
		}
		return m, tea.Batch(m.handleWorker(msg), m.statusClock())
	case queueWake:
		if m.displayPage() == queuePage {
			m.bodyCache = nil
		}
		return m, tea.Batch(m.wakeQueue(msg), m.statusClock())
	case configSaved:
		m.savePending = false
		if msg.err != nil {
			m.note = i18n.T("Failed to save refreshed credential", "保存站点返回的凭证失败")
			m.bodyCache = nil
		}
		if m.saveDirty {
			m.saveDirty = false
			return m, m.persistConfig()
		}
		return m, nil
	}

	m.bodyCache = nil
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.page == detailPage && m.layout().split {
			m.page = m.detailBack
			m.detailBack = query
		}
		cmd = m.syncActiveCover(false)
	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.IsDark())
		cmd = m.syncActiveCover(false)
	case tea.TerminalVersionMsg:
		var seq []tea.Cmd
		if !m.theme.noColor && !m.cover.trueColorApplied && isTrueColorTerminalVersion(msg.Name) {
			m.cover.trueColorApplied = true
			seq = append(seq,
				func() tea.Msg { return tea.ColorProfileMsg{Profile: colorprofile.TrueColor} },
				tea.ClearScreen,
			)
		}
		if isKittyTerminalVersion(msg.Name) && os.Getenv("TMUX") == "" && !m.cover.kittyDetected {
			m.cover.kittyDetected = true
			if syncCmd := m.syncActiveCover(false); syncCmd != nil {
				seq = append(seq, syncCmd)
			}
		}
		cmd = tea.Sequence(seq...)
	case coverDebounce:
		if msg.seq == m.cover.debounceSeq && msg.url != "" && m.activeCoverURL() == msg.url {
			cmd = tea.Batch(m.fetchCover(msg.url), m.prefetchNeighborCovers())
		}
	case coverLoaded:
		if m.cover.loadingURL == msg.url {
			m.cover.loadingURL = ""
			m.cover.fetchCancel = nil
		}
		if msg.err == nil && msg.img != nil && m.cover.cache != nil {
			m.cover.cache.put(msg.url, previewArt{img: msg.img, pngData: msg.pngData})
		}
		if m.activeCoverURL() == msg.url {
			if msg.err != nil {
				m.cover.errURL = msg.url
				m.cover.err = msg.err.Error()
			} else if msg.img != nil {
				m.cover.errURL = ""
				m.cover.err = ""
				m.cover.url = msg.url
				m.cover.img = msg.img
				m.cover.pngData = msg.pngData
				m.cover.halfLines = nil
				m.cover.halfCols, m.cover.halfRows = 0, 0
				cmd = tea.Batch(m.syncCoverRender(), m.prefetchNeighborCovers())
			}
		}
	case coverUploaded:
		if m.activeCoverURL() == msg.url && m.cover.pendingKittyID == msg.id && m.cover.pendingKittyURL == msg.url && m.cover.img != nil {
			m.cover.pendingKittyID, m.cover.pendingKittyURL, m.cover.pendingKittyCols, m.cover.pendingKittyRows = 0, "", 0, 0
			m.cover.kittyID, m.cover.kittyURL, m.cover.kittyCols, m.cover.kittyRows = msg.id, msg.url, msg.cols, msg.rows
		}
	case tea.PasteMsg:
		prevCover := m.activeCoverURL()
		if m.filterActive {
			m.insertInto(&m.filterInput, msg.Content)
			m.syncFilter()
		} else if m.inputPage() && !m.queryPick {
			m.insert(msg.Content)
			m.resetHistoryBrowse()
		}
		if m.activeCoverURL() != prevCover {
			cmd = m.syncActiveCover(true)
		}
	case loaded:
		cmd = m.finishLoad(msg)
	case maintenanceStatus:
		m.maintenance = bool(msg)
	case startupCheckWarning:
		if msg != "" && m.status == "" {
			m.status = string(msg)
			m.note = ""
			m.toastUntil = time.Time{}
		}
	case sourceStatus:
		if m.page == query && m.source == msg.source {
			ready := msg.status.Download
			if msg.source == site.Qobuz {
				ready = msg.status.LoggedIn
			}
			if ready != nil && !*ready {
				m.note = i18n.Tf("%s downloads may currently be unavailable", "%s 下载当前可能不可用", msg.source.String())
			}
		}
	case tableTick:
		m.tableScroll.pending = false
		m.tableScroll.frame++
	case tea.KeyPressMsg:
		prevCover := m.activeCoverURL()
		cmd = m.key(msg)
		if m.activeCoverURL() != prevCover {
			cmd = tea.Batch(cmd, m.syncActiveCover(true))
		}
	}
	return m, tea.Batch(cmd, m.animateTable(), m.statusClock())
}

func (m *Model) displayPage() page {
	if m.queue.open {
		return queuePage
	}
	return m.page
}

func (m *Model) inputPage() bool {
	return m.displayPage() == query
}

func (m *Model) insert(value string) {
	m.insertInto(&m.input, value)
}

func (m *Model) insertInto(input *textInput, value string) {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				return ' '
			}
			return -1
		}
		return r
	}, value)
	text := []rune(value)
	if n := 4096 - len(input.value); n < len(text) {
		text = text[:max(n, 0)]
	}
	input.value = slices.Insert(input.value, input.at, text...)
	input.at += len(text)
}

func (m *Model) editInput(input *textInput, key tea.KeyPressMsg) bool {
	switch key.String() {
	case "left":
		input.at = max(0, input.at-1)
	case "right":
		input.at = min(len(input.value), input.at+1)
	case "home", "ctrl+a":
		input.at = 0
	case "end", "ctrl+e":
		input.at = len(input.value)
	case "ctrl+u":
		clear(input.value)
		*input = textInput{}
	case "backspace":
		if input.at > 0 {
			input.value = slices.Delete(input.value, input.at-1, input.at)
			input.at--
		}
	case "delete":
		if input.at < len(input.value) {
			input.value = slices.Delete(input.value, input.at, input.at+1)
		}
	default:
		if text := key.Key().Text; text != "" {
			m.insertInto(input, text)
			return true
		}
		return false
	}
	return true
}

func (m *Model) resetHistoryBrowse() {
	m.historyPos = 0
	m.historyDraft = nil
}

func (m *Model) recordSearchHistory(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	filtered := make([]string, 0, min(len(m.searchHistory)+1, maxSearchHistory))
	filtered = append(filtered, q)
	for _, item := range m.searchHistory {
		if item == q {
			continue
		}
		if len(filtered) >= maxSearchHistory {
			break
		}
		filtered = append(filtered, item)
	}
	m.searchHistory = filtered
	m.resetHistoryBrowse()
}

func (m *Model) historyDown() {
	if len(m.searchHistory) == 0 {
		return
	}
	if m.historyPos == 0 {
		m.historyDraft = slices.Clone(m.input.value)
		if len(m.searchHistory) > 1 && strings.TrimSpace(string(m.input.value)) == m.searchHistory[0] {
			m.historyPos = 2
		} else {
			m.historyPos = 1
		}
	} else if m.historyPos < len(m.searchHistory) {
		m.historyPos++
	} else {
		draft := slices.Clone(m.historyDraft)
		m.input = textInput{value: draft, at: len(draft)}
		m.resetHistoryBrowse()
		return
	}
	runes := []rune(m.searchHistory[m.historyPos-1])
	m.input = textInput{value: runes, at: len(runes)}
}

func (m *Model) historyUp() {
	if len(m.searchHistory) == 0 {
		return
	}
	if m.historyPos == 0 {
		m.historyDraft = slices.Clone(m.input.value)
		m.historyPos = len(m.searchHistory)
	} else if m.historyPos > 1 {
		m.historyPos--
	} else {
		draft := slices.Clone(m.historyDraft)
		m.input = textInput{value: draft, at: len(draft)}
		m.resetHistoryBrowse()
		return
	}
	runes := []rune(m.searchHistory[m.historyPos-1])
	m.input = textInput{value: runes, at: len(runes)}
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
	m.queryPick = false
	m.resetHistoryBrowse()
	m.albumMode, m.topMode, m.more, m.resultPageIdx = false, true, false, 0
	m.trackPages = nil
	m.note, m.status = "", ""
	return m.load(func(ctx context.Context) loaded {
		charts, err := m.client.TopCharts(ctx)
		return loaded{dest: tracks, topCharts: &charts, err: err}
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
	m.clearFilter()
	m.status = ""
	m.catalogRev++
	return m.syncActiveCover(false)
}

func (m *Model) edit(key tea.KeyPressMsg) tea.Cmd {
	k := key.String()
	if m.queryPick {
		maxIdx := len(searchTargets) // last row is Top Charts
		switch k {
		case "up", "k":
			m.queryPickCursor = max(0, m.queryPickCursor-1)
		case "down", "j":
			m.queryPickCursor = min(maxIdx, m.queryPickCursor+1)
		case "1", "2", "3", "4", "5":
			return m.applySearchTarget(int(k[0] - '1'))
		case "6":
			return m.openTopCharts()
		case "enter":
			if m.queryPickCursor == len(searchTargets) {
				return m.openTopCharts()
			}
			return m.applySearchTarget(m.queryPickCursor)
		case "ctrl+s":
			m.queryPick = false
		}
		return nil
	}
	switch k {
	case "enter":
		return m.submit(strings.TrimSpace(string(m.input.value)))
	case "ctrl+t":
		return m.openTopCharts()
	case "ctrl+s":
		m.queryPick = true
		m.queryPickCursor = m.currentSearchTargetIndex()
		return nil
	case "up":
		m.historyUp()
		return nil
	case "down":
		m.historyDown()
		return nil
	}
	if m.editInput(&m.input, key) {
		m.resetHistoryBrowse()
	}
	return nil
}

func (m *Model) canFilter(p page) bool {
	return p == tracks || p == albums || p == albumTracks || p == queuePage
}

func (m *Model) clearFilter() {
	m.filterActive = false
	m.filterInput = textInput{}
	m.filterQuery = ""
	m.clampCursor(m.displayPage())
}

func (m *Model) syncFilter() {
	m.filterQuery = strings.ToLower(strings.TrimSpace(string(m.filterInput.value)))
	m.clampCursor(m.displayPage())
}

func (m *Model) clampCursor(p page) {
	if p == queuePage {
		n := m.visibleCount(queuePage)
		if n == 0 {
			m.queue.cursor, m.queue.scrollOff = 0, 0
		} else {
			m.queue.cursor = min(max(0, m.queue.cursor), n-1)
		}
		return
	}
	n := m.visibleCount(p)
	if n == 0 {
		m.cursor, m.scrollOff = 0, 0
	} else {
		m.cursor = min(max(0, m.cursor), n-1)
	}
}

func matchesFilter(q string, fields ...string) bool {
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func (m *Model) visibleIndices(p page) []int {
	q := m.filterQuery
	if q == "" || !m.canFilter(p) {
		return nil
	}
	var out []int
	switch p {
	case tracks:
		for i, t := range m.tracks {
			if matchesFilter(q, t.Title, t.Artist, t.Album, t.Version, t.Source.String()) {
				out = append(out, i)
			}
		}
	case albums:
		for i, a := range m.albums {
			if matchesFilter(q, a.Title, a.Version, a.Artist, a.Label, a.Genre, releaseYear(a)) {
				out = append(out, i)
			}
		}
	case albumTracks:
		for i, t := range m.album.Tracks {
			if matchesFilter(q, t.Title, t.Artist, t.Version) {
				out = append(out, i)
			}
		}
	case queuePage:
		for i, j := range m.queue.items {
			if matchesFilter(q, j.title, j.label()) {
				out = append(out, i)
			}
		}
	}
	return out
}

func (m *Model) visibleCount(p page) int {
	if indices := m.visibleIndices(p); indices != nil {
		return len(indices)
	}
	switch p {
	case tracks:
		return len(m.tracks)
	case albums:
		return len(m.albums)
	case albumTracks:
		return len(m.album.Tracks)
	case queuePage:
		return len(m.queue.items)
	default:
		return 0
	}
}

func (m *Model) realIndex(p page, visIdx int) int {
	if visIdx < 0 {
		return -1
	}
	if indices := m.visibleIndices(p); indices != nil {
		if visIdx >= len(indices) {
			return -1
		}
		return indices[visIdx]
	}
	if visIdx >= m.visibleCount(p) {
		return -1
	}
	return visIdx
}

func (m *Model) exitVisual(commit bool) {
	if !m.visualMode {
		return
	}
	if !commit && m.visualBase != nil {
		m.selected = m.visualBase
		m.catalogRev++
	}
	m.visualMode = false
	m.visualBase = nil
}

func (m *Model) applyVisualRange() {
	if !m.visualMode {
		return
	}
	next := make(map[int]bool, len(m.visualBase)+4)
	for k, v := range m.visualBase {
		if v {
			next[k] = true
		}
	}
	lo, hi := min(m.visualAnchor, m.cursor), max(m.visualAnchor, m.cursor)
	for pos := lo; pos <= hi; pos++ {
		if real := m.realIndex(albumTracks, pos); real >= 0 {
			if m.visualValue {
				next[real] = true
			} else {
				delete(next, real)
			}
		}
	}
	m.selected = next
	m.catalogRev++
}

func (m *Model) openGlobalSearch() tea.Cmd {
	fromQueue := m.queue.open
	fromPage := m.page
	fromCursor := m.cursor
	m.cancelLoad()
	m.exitVisual(false)
	m.clearFilter()
	m.closeFormatModal()
	m.queue.open = false
	m.queryPick = false
	m.resetHistoryBrowse()
	m.status, m.note = "", ""

	m.queryReturnPage = fromPage
	m.queryReturnCursor = fromCursor
	m.queryReturnQueue = fromQueue

	var statusCmd tea.Cmd
	if m.source == "" {
		statusCmd = m.applySearchTarget(0)
	}

	originPage := fromPage
	if originPage == detailPage {
		originPage = m.detailBack
	}
	if !fromQueue && !m.topMode && (originPage == tracks || originPage == albums || originPage == albumTracks) && m.queryText != "" {
		runes := []rune(m.queryText)
		m.input = textInput{value: runes, at: len(runes)}
	} else {
		m.input = textInput{}
	}
	m.page = query
	return statusCmd
}

func (m *Model) submit(value string) tea.Cmd {
	if m.displayPage() == query && value != "" {
		m.recordSearchHistory(value)
		m.queryPick = false
		m.topMode = false
		m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
		m.queryText, m.offset, m.more, m.resultPageIdx = value, 0, false, 0
		m.trackPages, m.albumPages = nil, nil
		m.tracks, m.albums = nil, nil
		m.catalogRev++
		return m.search(false)
	}
	return nil
}

func (m *Model) persistConfig() tea.Cmd {
	if m.savePending {
		m.saveDirty = true
		return nil
	}
	m.savePending = true
	path, cfg := m.paths.Config, m.cfg
	return func() tea.Msg {
		return configSaved{err: config.Save(path, cfg)}
	}
}

func (m *Model) applyGrant(value string, expiry time.Time) {
	m.cfg.FDSP = value
	m.remain = nil
	m.grantExpiry, m.grantRejected, m.statusNow = expiry, false, time.Now()
	if m.client != nil {
		m.client.SetGrant(value)
	}
}

func (m *Model) savePreparedGrant(previous, value string) (bool, tea.Cmd) {
	if value == "" || value == previous || value == m.cfg.FDSP {
		return false, nil
	}
	expiry, err := config.Expiry(value)
	if err != nil || !expiry.After(time.Now()) {
		return false, nil
	}
	m.applyGrant(value, expiry)
	return true, m.persistConfig()
}

func (m *Model) key(key tea.KeyPressMsg) tea.Cmd {
	if m.quitting {
		if key.String() == "ctrl+c" {
			return tea.Quit
		}
		return nil
	}
	k := key.String()
	if m.quitConfirm {
		return m.quitConfirmKey(k)
	}
	if k == "ctrl+c" {
		return m.requestQuit()
	}
	if m.helpOpen {
		if k == "?" || k == "esc" || k == "q" {
			m.helpOpen = false
		}
		return nil
	}
	if m.filterActive {
		switch k {
		case "esc":
			m.clearFilter()
		case "enter":
			m.filterActive = false
		default:
			if m.editInput(&m.filterInput, key) {
				m.syncFilter()
			}
		}
		return nil
	}
	if k != "g" {
		m.pendingG = false
	}
	switch k {
	case "tab":
		m.exitVisual(false)
		m.clearFilter()
		m.queryPick = false
		m.closeFormatModal()
		m.queue.open = !m.queue.open
		m.queue.confirming = false
		return nil
	case "esc":
		if m.queue.open {
			if m.queue.confirming {
				m.queue.confirming = false
			} else if m.filterQuery != "" {
				m.clearFilter()
			} else {
				m.queue.open = false
			}
			return nil
		}
		if m.formatOpen {
			m.closeFormatModal()
			return nil
		}
		if m.page == query && m.queryPick {
			m.queryPick = false
			return nil
		}
		if m.page == detailPage {
			return m.back()
		}
		if m.visualMode {
			m.exitVisual(false)
			return nil
		}
		if m.filterQuery != "" {
			m.clearFilter()
			return nil
		}
		if m.loading {
			m.cancelLoad()
			return nil
		}
		return m.back()
	}
	if m.formatOpen && !m.queue.open {
		return m.formatKey(key)
	}
	if m.inputPage() {
		return m.edit(key)
	}
	switch k {
	case "?":
		m.helpOpen = true
		return nil
	case "q":
		return m.requestQuit()
	case "s":
		if !m.queue.confirming {
			return m.openGlobalSearch()
		}
	}
	if m.queue.open {
		return m.queueKey(key)
	}
	if m.page == detailPage {
		if k == "i" {
			return m.back()
		}
		return nil
	}
	halfPage := max(1, (m.height-4)/2)
	count := m.itemCount()
	moveCursor := func(next int) {
		if count <= 0 {
			m.cursor = 0
			return
		}
		m.cursor = min(max(0, next), count-1)
		if m.visualMode {
			m.applyVisualRange()
		}
	}
	switch k {
	case "g":
		if m.pendingG {
			m.pendingG = false
			moveCursor(0)
		} else {
			m.pendingG = true
		}
		return nil
	case "G":
		moveCursor(count - 1)
	case "up", "k":
		moveCursor(m.cursor - 1)
	case "down", "j":
		moveCursor(m.cursor + 1)
	case "ctrl+u":
		moveCursor(m.cursor - halfPage)
	case "ctrl+d":
		moveCursor(m.cursor + halfPage)
	case "pgup":
		moveCursor(m.cursor - max(1, m.height-8))
	case "pgdown":
		moveCursor(m.cursor + max(1, m.height-8))
	case "home":
		moveCursor(0)
	case "end":
		moveCursor(count - 1)
	case "enter":
		if m.visualMode {
			m.exitVisual(true)
			return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", len(m.selected), len(m.album.Tracks)))
		}
		return m.enter()
	case "/":
		if m.canFilter(m.page) && !m.visualMode {
			m.filterActive = true
			runes := []rune(m.filterQuery)
			m.filterInput = textInput{value: runes, at: len(runes)}
		}
	case "i":
		if m.canOpenDetail() {
			m.detailBack = m.page
			m.page = detailPage
			return m.syncActiveCover(false)
		}
	case "left":
		if m.page == tracks && m.topMode {
			return m.switchTopTab(m.topTabIdx - 1)
		}
		if (m.page == tracks || m.page == albums) && !m.topMode {
			return m.prevPage()
		}
	case "right":
		if m.page == tracks && m.topMode {
			return m.switchTopTab(m.topTabIdx + 1)
		}
		if (m.page == tracks || m.page == albums) && !m.topMode {
			return m.nextPage()
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if m.page == tracks && m.topMode {
			if idx := int(k[0] - '1'); idx < len(m.topTabs) {
				return m.switchTopTab(idx)
			}
		}
	case "space":
		if m.page == albumTracks {
			if m.visualMode {
				m.exitVisual(true)
				return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", len(m.selected), len(m.album.Tracks)))
			}
			if real := m.realIndex(albumTracks, m.cursor); real >= 0 {
				if m.selected[real] {
					delete(m.selected, real)
				} else {
					m.selected[real] = true
				}
				m.status = ""
				m.catalogRev++
				if m.cursor+1 < count {
					m.cursor++
				}
			}
		}
	case "v":
		if m.page == albumTracks {
			if m.visualMode {
				m.exitVisual(true)
				return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", len(m.selected), len(m.album.Tracks)))
			}
			if real := m.realIndex(albumTracks, m.cursor); real >= 0 {
				base := make(map[int]bool, len(m.selected))
				for idx, sel := range m.selected {
					if sel {
						base[idx] = true
					}
				}
				m.visualBase = base
				m.visualMode = true
				m.visualAnchor = m.cursor
				m.visualValue = !m.selected[real]
				m.applyVisualRange()
			}
		}
	case "a":
		if m.page == albumTracks && !m.visualMode {
			vis := m.visibleIndices(albumTracks)
			total := len(m.album.Tracks)
			if vis != nil {
				total = len(vis)
			}
			allSelected := total > 0
			for pos := range total {
				idx := pos
				if vis != nil {
					idx = vis[pos]
				}
				if !m.selected[idx] {
					allSelected = false
					break
				}
			}
			for pos := range total {
				idx := pos
				if vis != nil {
					idx = vis[pos]
				}
				if allSelected {
					delete(m.selected, idx)
				} else {
					m.selected[idx] = true
				}
			}
			m.status = ""
			m.catalogRev++
			if allSelected {
				return m.showToast(i18n.T("Cleared selection", "已取消全选"))
			}
			return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", len(m.selected), len(m.album.Tracks)))
		}
	case "u":
		if m.page == albumTracks && !m.visualMode {
			clear(m.selected)
			m.status = ""
			m.catalogRev++
			return m.showToast(i18n.T("Cleared selection", "已清空选择"))
		}
	}
	return nil
}

func (m *Model) enter() tea.Cmd {
	switch m.page {
	case tracks:
		if real := m.realIndex(tracks, m.cursor); real >= 0 {
			t := m.tracks[real]
			return m.selectTrack(t, m.topMode)
		}
	case albums:
		if real := m.realIndex(albums, m.cursor); real >= 0 {
			item := m.albums[real]
			source := item.Source
			if source == "" {
				source = m.source
			}
			id := item.ID
			m.clearFilter()
			return m.load(func(ctx context.Context) loaded {
				album, opts, err := m.fetchAlbum(ctx, source, id)
				return loaded{dest: albumTracks, album: album, formats: opts, err: err}
			})
		}
	case albumTracks:
		candidates := make([]site.Track, 0, len(m.selected))
		for i, t := range m.album.Tracks {
			if m.selected[i] {
				candidates = append(candidates, t)
			}
		}
		if len(candidates) == 0 {
			m.candidates = nil
			m.status = i18n.T("Please select at least one track", "请至少选择一首曲目")
			return nil
		}
		if m.album.Source == site.Tidal {
			sample := candidates[0]
			hasLossless := false
			for _, t := range candidates {
				if t.Lossless == nil || *t.Lossless {
					sample = t
					hasLossless = true
					break
				}
			}
			if hasLossless && len(m.albumFormats) > 0 {
				m.openFormatModal(candidates, m.albumFormats, true)
				return nil
			}
			batch := append([]site.Track(nil), candidates...)
			return m.load(func(ctx context.Context) loaded {
				options, err := m.client.Formats(ctx, sample)
				return loaded{openFormats: true, fromAlbum: true, formats: options, tracks: batch, err: err}
			})
		}
		m.openFormatModal(candidates, m.albumOptions(), true)
	}
	return nil
}

func (m *Model) openFormatModal(candidates []site.Track, options []site.Format, fromAlbum bool) {
	m.candidates = candidates
	m.formats = options
	m.formatFromAlbum = fromAlbum
	m.formatCursor = 0
	m.formatScrollOff = 0
	m.formatOpen = true
	m.status = ""
}

func (m *Model) closeFormatModal() {
	m.formatOpen = false
	m.formatFromAlbum = false
	m.formatCursor = 0
	m.formatScrollOff = 0
}

func (m *Model) formatKey(key tea.KeyPressMsg) tea.Cmd {
	k := key.String()
	n := len(m.formats)
	switch k {
	case "?":
		m.helpOpen = true
	case "q":
		return m.requestQuit()
	case "s":
		m.closeFormatModal()
		return m.openGlobalSearch()
	case "up", "k":
		if n > 0 {
			m.formatCursor = max(0, m.formatCursor-1)
		}
	case "down", "j":
		if n > 0 {
			m.formatCursor = min(n-1, m.formatCursor+1)
		}
	case "home", "g":
		m.formatCursor = 0
	case "end", "G":
		if n > 0 {
			m.formatCursor = n - 1
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if idx := int(k[0] - '1'); idx < n {
			m.formatCursor = idx
			return m.confirmFormat()
		}
	case "enter":
		return m.confirmFormat()
	}
	return nil
}

func (m *Model) confirmFormat() tea.Cmd {
	if !m.formatOpen || m.formatCursor < 0 || m.formatCursor >= len(m.formats) || len(m.candidates) == 0 {
		m.closeFormatModal()
		return nil
	}
	format := m.formats[m.formatCursor]
	name := title(m.candidates[0])
	var album *site.Album
	if m.formatFromAlbum {
		current := m.album
		album = &current
		name = albumTitle(current)
	}
	tasks := make([]download.Task, 0, len(m.candidates))
	for _, track := range m.candidates {
		tasks = append(tasks, download.Task{Track: track, Format: format, Album: album})
	}
	m.closeFormatModal()
	return m.enqueue(tasks, name)
}

func (m *Model) canOpenDetail() bool {
	if m.layout().split || m.visualMode || m.queue.open {
		return false
	}
	switch m.page {
	case tracks, albums:
		return m.visibleCount(m.page) > 0
	case albumTracks:
		return true
	default:
		return false
	}
}

func (m *Model) back() tea.Cmd {
	if m.page == detailPage {
		m.page = m.detailBack
		m.detailBack = query
		return m.syncActiveCover(false)
	}
	m.cancelLoad()
	m.status, m.note = "", ""
	m.exitVisual(false)
	m.clearFilter()
	m.scrollOff = 0
	switch m.page {
	case query:
		m.queryPick = false
		m.resetHistoryBrowse()
		if m.queryReturnQueue {
			m.page = m.queryReturnPage
			m.cursor = m.queryReturnCursor
			m.queue.open = true
			m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
			return nil
		}
		if m.queryReturnPage != query {
			m.page = m.queryReturnPage
			if m.page == detailPage && m.layout().split {
				m.page = m.detailBack
				m.detailBack = query
			}
			m.cursor = m.queryReturnCursor
			m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
			return nil
		}
		if len(m.input.value) > 0 {
			m.input = textInput{}
			return nil
		}
		return m.requestQuit()
	case tracks:
		m.cursor = 0
		m.topMode = false
		m.page = query
		m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
	case albums:
		m.page, m.cursor = query, 0
		m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
	case albumTracks:
		if len(m.albums) == 0 {
			m.page = query
			m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
		} else {
			m.page = albums
		}
		m.cursor = 0
		return nil
	}
	return nil
}

func (m *Model) itemCount() int {
	switch m.page {
	case tracks, albums, albumTracks:
		return m.visibleCount(m.page)
	default:
		return 1
	}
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
	if source == site.Tidal {
		album, err := m.client.TidalAlbum(ctx, id)
		if err != nil {
			return site.Album{}, nil, err
		}
		var opts []site.Format
		for _, t := range album.Tracks {
			if t.Lossless == nil || *t.Lossless {
				if fetched, err := m.client.Formats(ctx, t); err == nil {
					opts = fetched
				}
				break
			}
		}
		return album, opts, nil
	}
	album, err := m.client.Album(ctx, id)
	if err != nil {
		return site.Album{}, nil, err
	}
	return album, album.Formats(), nil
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
	q, offset, source, albumsOnly := m.queryText, m.offset, m.source, m.albumMode
	limit := m.desiredPageSize()
	return m.load(func(ctx context.Context) loaded {
		if albumsOnly {
			if strings.Contains(q, "://") {
				targetSource := source
				if detected := site.SourceForURL(q); detected == site.Qobuz || detected == site.Tidal {
					targetSource = detected
				}
				var id site.ID
				var err error
				if targetSource == site.Tidal {
					id, err = site.TidalAlbumID(q)
				} else {
					id, err = site.AlbumID(q)
				}
				if err != nil {
					return loaded{err: err}
				}
				album, opts, err := m.fetchAlbum(ctx, targetSource, id)
				return loaded{dest: albumTracks, album: album, formats: opts, err: err}
			}
			var result site.Albums
			var err error
			if source == site.Tidal {
				result, err = m.client.SearchTidalAlbumsWithLimit(ctx, q, offset, limit)
			} else {
				result, err = m.client.SearchAlbums(ctx, q, offset)
			}
			return loaded{dest: albums, albums: result.Albums, err: err, more: result.HasMore, advance: len(result.Albums), appendPage: appendPage}
		}
		if strings.Contains(q, "://") {
			if resolvedSource := site.SourceForURL(q); resolvedSource != "" {
				source = resolvedSource
			} else {
				return loaded{err: i18n.Error("please enter a Qobuz, TIDAL, or Deezer track URL", "请输入 Qobuz、TIDAL 或 Deezer 的曲目链接")}
			}
			t, err := m.client.Resolve(ctx, source, q)
			return loaded{err: err, resolved: &t}
		}
		result, err := m.client.SearchWithLimit(ctx, source, q, offset, limit)
		return loaded{dest: tracks, tracks: result.Tracks, err: err, more: result.HasMore, advance: len(result.Tracks), appendPage: appendPage}
	})
}

func (m *Model) selectTrack(t site.Track, resolve bool) tea.Cmd {
	// Deezer uses fixed formats and its download endpoints only need url/title/artist,
	// so both search results and Top Charts can open the quality modal immediately.
	if t.Source == site.Deezer {
		if opts, ok := m.client.CachedFormats(t); ok {
			m.openFormatModal([]site.Track{t}, opts, false)
			return nil
		}
	}
	if !resolve && m.client != nil {
		if opts, ok := m.client.CachedFormats(t); ok {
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
		return loaded{openFormats: true, fromAlbum: false, formats: options, tracks: []site.Track{t}, err: err}
	})
}

func (m *Model) finishLoad(msg loaded) tea.Cmd {
	if msg.id != m.requestID || !m.loading {
		return nil
	}
	m.loading = false
	m.cancel = nil
	if msg.err != nil {
		m.status = msg.err.Error()
		return nil
	}
	if msg.resolved != nil {
		return m.selectTrack(*msg.resolved, false)
	}
	if msg.openFormats {
		m.openFormatModal(msg.tracks, msg.formats, msg.fromAlbum)
		return nil
	}
	m.closeFormatModal()
	m.page = msg.dest
	m.cursor = 0
	m.scrollOff = 0
	m.clearFilter()
	m.exitVisual(false)
	switch msg.dest {
	case tracks:
		if msg.topCharts != nil {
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
		for i := range m.album.Tracks {
			m.selected[i] = true
		}
		m.catalogRev++
		return m.syncActiveCover(false)
	}
	return nil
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
	count := m.visibleCount(active)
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
		real := m.realIndex(active, pos)
		if real < 0 {
			continue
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
			data, err := encodeKittyPNG(m.cover.img)
			if err != nil {
				m.cover.errURL, m.cover.err = target, err.Error()
				return nil
			}
			m.cover.pngData = data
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
	m.cover.halfLines = renderHalfBlock(m.cover.img, cols, rows)
	m.cover.halfCols, m.cover.halfRows = cols, rows
	return nil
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

func (m *Model) grantStatus() string {
	if m.grantExpiry.IsZero() {
		return i18n.T("fd_sp not configured", "未配置 fd_sp")
	}
	if !m.grantExpiry.After(m.statusNow) {
		return i18n.T("fd_sp expired", "fd_sp 已过期")
	}
	if m.grantRejected {
		return i18n.T("fd_sp needs renewal", "fd_sp 需更新")
	}
	left := (m.grantExpiry.Sub(m.statusNow) + time.Second - 1) / time.Second
	label := i18n.Tf("fd_sp valid until %s (%02d:%02d left)", "fd_sp 有效至 %s（剩 %02d:%02d）", m.grantExpiry.Local().Format("15:04:05"), left/60, left%60)
	if m.remain != nil {
		label += i18n.Tf(" · Quota %d left", " · 剩余解析额度 %d", *m.remain)
	}
	return label
}

type statusTick struct{ now time.Time }

func (m *Model) statusClock() tea.Cmd {
	grantValid := m.debug && m.grantExpiry.After(m.statusNow)
	toastActive := !m.toastUntil.IsZero() && m.toastUntil.After(m.statusNow)
	if m.statusPending || m.quitting || (!grantValid && !toastActive && len(m.queue.runs) == 0 && m.queue.cooldown().IsZero()) {
		return nil
	}
	m.statusPending = true
	delay := time.Second
	if len(m.queue.runs) == 0 {
		if grantValid {
			delay = max(0, min(delay, time.Until(m.grantExpiry)))
		}
		if toastActive {
			delay = max(0, min(delay, time.Until(m.toastUntil)))
		}
	}
	return tea.Tick(delay, func(now time.Time) tea.Msg { return statusTick{now} })
}
