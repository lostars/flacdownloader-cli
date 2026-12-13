package ui

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

type page uint8

const (
	menu page = iota
	query
	tracks
	albums
	albumTracks
	formats
	loading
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

	page, previous, formatBack page
	formatCursor               int
	source                     site.Source
	albumMode                  bool
	topMode                    bool
	cursor, width, height      int
	theme                      theme
	input                      textInput
	status, note               string
	maintenance                bool
	tableScroll                tableScroll
	catalogRev                 int
	tableCache                 tableCache
	bodyCache                  []string
	bodyWidth                  int
	bodyMinWidth               int

	grantExpiry   time.Time
	grantRejected bool
	remain        *int
	statusNow     time.Time
	statusPending bool
	savePending   bool
	saveDirty     bool

	requestID  int
	cancel     context.CancelFunc
	queryText  string
	offset     int
	more       bool
	tracks       []site.Track
	albums       []site.Album
	album        site.Album
	albumFormats []site.Format
	selected     map[int]bool
	candidates   []site.Track
	formats      []site.Format

	covers   *download.CoverCache
	queue    downloadQueue
	quitting bool
}

func New(ctx context.Context, client *site.Client, cfg config.Config, paths config.Paths) *Model {
	now := time.Now()
	expiry, _ := config.Expiry(cfg.FDSP)
	return &Model{
		ctx: ctx, client: client, cfg: cfg, paths: paths,
		width: 80, height: 24, theme: defaultTheme(), statusNow: now, grantExpiry: expiry,
		covers: download.NewCoverCache(0, 0),
	}
}

func (m *Model) SetDebug(enabled bool) {
	m.debug = enabled
	m.bodyCache = nil
}

type maintenanceStatus bool

type sourceStatus struct {
	source site.Source
	status site.Availability
}

type configSaved struct {
	err error
}

func (m *Model) Init() tea.Cmd {
	maintenance := func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 8*time.Second)
		defer cancel()
		enabled, err := m.client.Maintenance(ctx)
		return maintenanceStatus(enabled && err == nil)
	}
	return tea.Batch(maintenance, tea.RequestBackgroundColor, m.statusClock())
}

type loaded struct {
	id         int
	dest       page
	err        error
	appendPage bool
	tracks     []site.Track
	albums     []site.Album
	album      site.Album
	formats    []site.Format
	resolved   *site.Track
	more       bool
	advance    int
}

func (m *Model) load(prev page, operation func(context.Context) loaded) tea.Cmd {
	m.page, m.previous, m.status = loading, prev, ""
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
	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.IsDark())
	case tea.PasteMsg:
		if m.inputPage() {
			m.insert(msg.Content)
		}
	case loaded:
		cmd = m.finishLoad(msg)
	case maintenanceStatus:
		m.maintenance = bool(msg)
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
		cmd = m.key(msg)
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
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				return ' '
			}
			return -1
		}
		return r
	}, value)
	input := &m.input
	text := []rune(value)
	if n := 4096 - len(input.value); n < len(text) {
		text = text[:max(n, 0)]
	}
	input.value = slices.Insert(input.value, input.at, text...)
	input.at += len(text)
}

func (m *Model) edit(key tea.KeyPressMsg) tea.Cmd {
	input := &m.input
	switch key.String() {
	case "enter":
		return m.submit(strings.TrimSpace(string(input.value)))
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
		m.insert(key.Key().Text)
	}
	return nil
}

func (m *Model) submit(value string) tea.Cmd {
	if m.displayPage() == query && value != "" {
		m.queryText, m.offset, m.more = value, 0, false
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
	switch key.String() {
	case "ctrl+c":
		return m.quit()
	case "tab":
		m.queue.open = !m.queue.open
		m.queue.confirming = false
		return nil
	case "esc":
		if m.queue.open {
			if m.queue.confirming {
				m.queue.confirming = false
			} else {
				m.queue.open = false
			}
			return nil
		}
		return m.back()
	}
	if m.inputPage() {
		return m.edit(key)
	}
	if key.String() == "q" {
		return m.quit()
	}
	if m.queue.open {
		return m.queueKey(key)
	}
	switch key.String() {
	case "up", "k":
		m.cursor = max(0, m.cursor-1)
	case "down", "j":
		m.cursor = min(max(0, m.itemCount()-1), m.cursor+1)
	case "left":
		m.tableScroll.pan = max(0, m.tableScroll.pan-4)
	case "right":
		m.tableScroll.pan = min(m.tableScroll.pan+4, m.catalogTable().maxPan(m.contentWidth()))
	case "pgup":
		m.cursor = max(0, m.cursor-max(1, m.height-8))
	case "pgdown":
		m.cursor = min(max(0, m.itemCount()-1), m.cursor+max(1, m.height-8))
	case "home":
		m.cursor = 0
	case "end":
		m.cursor = max(0, m.itemCount()-1)
	case "enter":
		return m.enter()
	case "n":
		if m.more && (m.page == tracks || m.page == albums) {
			return m.search(true)
		}
	case "space":
		if m.page == albumTracks && m.cursor < len(m.album.Tracks) {
			m.selected[m.cursor] = !m.selected[m.cursor]
			m.status = ""
			m.catalogRev++
		}
	case "a":
		if m.page == albumTracks {
			any := len(m.album.Tracks) != 0
			for i := range m.album.Tracks {
				any = any && m.selected[i]
			}
			for i := range m.album.Tracks {
				m.selected[i] = !any
			}
			m.status = ""
			m.catalogRev++
		}
	}
	return nil
}

func (m *Model) enter() tea.Cmd {
	switch m.page {
	case menu:
		m.note, m.status = "", ""
		switch m.cursor {
		case 0, 1, 2, 3, 4:
			m.source = []site.Source{site.Qobuz, site.Tidal, site.Deezer, site.Qobuz, site.Tidal}[m.cursor]
			m.albumMode, m.topMode = m.cursor == 3 || m.cursor == 4, false
			m.page, m.input = query, textInput{}
			source := m.source
			if source != site.Deezer {
				return func() tea.Msg {
					ctx, cancel := context.WithTimeout(m.ctx, 8*time.Second)
					defer cancel()
					status, _ := m.client.Status(ctx, source)
					return sourceStatus{source, status}
				}
			}
		case 5:
			m.albumMode, m.topMode, m.more = false, true, false
			return m.load(menu, func(ctx context.Context) loaded {
				results, err := m.client.Top(ctx)
				return loaded{dest: tracks, tracks: results, err: err}
			})
		}
	case tracks:
		if m.cursor < len(m.tracks) {
			t := m.tracks[m.cursor]
			return m.selectTrack(t, m.topMode)
		}
	case albums:
		if m.cursor < len(m.albums) {
			item := m.albums[m.cursor]
			source := item.Source
			if source == "" {
				source = m.source
			}
			id := item.ID
			return m.load(albums, func(ctx context.Context) loaded {
				album, opts, err := m.fetchAlbum(ctx, source, id)
				return loaded{dest: albumTracks, album: album, formats: opts, err: err}
			})
		}
	case albumTracks:
		m.candidates = nil
		for i, t := range m.album.Tracks {
			if m.selected[i] {
				m.candidates = append(m.candidates, t)
			}
		}
		if len(m.candidates) == 0 {
			m.status = i18n.T("Please select at least one track", "请至少选择一首曲目")
			return nil
		}
		m.formatBack, m.formatCursor = albumTracks, m.cursor
		if m.album.Source == site.Tidal {
			sample := m.candidates[0]
			hasLossless := false
			for _, t := range m.candidates {
				if t.Lossless == nil || *t.Lossless {
					sample = t
					hasLossless = true
					break
				}
			}
			if hasLossless && len(m.albumFormats) > 0 {
				m.formats = m.albumFormats
				m.page, m.cursor = formats, 0
				return nil
			}
			candidates := append([]site.Track(nil), m.candidates...)
			return m.load(albumTracks, func(ctx context.Context) loaded {
				options, err := m.client.Formats(ctx, sample)
				return loaded{dest: formats, formats: options, tracks: candidates, err: err}
			})
		}
		m.formats = m.albumOptions()
		m.page, m.cursor = formats, 0
	case formats:
		if m.cursor < len(m.formats) && len(m.candidates) != 0 {
			format := m.formats[m.cursor]
			name := title(m.candidates[0])
			var album *site.Album
			if m.formatBack == albumTracks {
				current := m.album
				album = &current
				name = albumTitle(current)
			}
			tasks := make([]download.Task, 0, len(m.candidates))
			for _, track := range m.candidates {
				tasks = append(tasks, download.Task{Track: track, Format: format, Album: album})
			}
			m.page, m.cursor = m.formatBack, m.formatCursor
			return m.enqueue(tasks, name)
		}
	}
	return nil
}

func (m *Model) back() tea.Cmd {
	m.status, m.note = "", ""
	switch m.page {
	case menu:
		return m.quit()
	case query:
		m.page, m.cursor = menu, 0
	case loading:
		m.cancel()
		m.requestID++
		m.page = m.previous
	case tracks:
		m.cursor = 0
		if m.topMode {
			m.page = menu
		} else {
			m.page = query
		}
	case albums:
		m.page, m.cursor = query, 0
	case albumTracks:
		if len(m.albums) == 0 {
			m.page = query
		} else {
			m.page = albums
		}
		m.cursor = 0
	case formats:
		m.page, m.cursor = m.formatBack, m.formatCursor
	}
	return nil
}

func (m *Model) itemCount() int {
	switch m.page {
	case menu:
		return len(menuEntries())
	case tracks:
		return len(m.tracks)
	case albums:
		return len(m.albums)
	case albumTracks:
		return len(m.album.Tracks)
	case formats:
		return len(m.formats)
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

func (m *Model) search(appendPage bool) tea.Cmd {
	q, offset, source, albumsOnly := m.queryText, m.offset, m.source, m.albumMode
	previous := m.page
	return m.load(previous, func(ctx context.Context) loaded {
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
				result, err = m.client.SearchTidalAlbums(ctx, q, offset)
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
		result, err := m.client.Search(ctx, source, q, offset)
		return loaded{dest: tracks, tracks: result.Tracks, err: err, more: result.HasMore, advance: len(result.Tracks), appendPage: appendPage}
	})
}

func (m *Model) selectTrack(t site.Track, resolve bool) tea.Cmd {
	m.formatBack, m.formatCursor = m.page, m.cursor
	return m.load(m.page, func(ctx context.Context) loaded {
		if resolve {
			enriched, err := m.client.Resolve(ctx, t.Source, t.URL)
			if err != nil {
				return loaded{err: err}
			}
			t = enriched
		}
		options, err := m.client.Formats(ctx, t)
		return loaded{dest: formats, formats: options, tracks: []site.Track{t}, err: err}
	})
}

func (m *Model) finishLoad(msg loaded) tea.Cmd {
	if msg.id != m.requestID || m.page != loading {
		return nil
	}
	if msg.err != nil {
		m.page, m.status = m.previous, msg.err.Error()
		return nil
	}
	if msg.resolved != nil {
		m.page = m.previous
		return m.selectTrack(*msg.resolved, false)
	}
	m.page = msg.dest
	if !msg.appendPage {
		m.cursor = 0
	}
	switch msg.dest {
	case tracks:
		if msg.appendPage {
			m.tracks = append(m.tracks, msg.tracks...)
		} else {
			m.tracks = msg.tracks
		}
		m.offset += msg.advance
		m.more = msg.more && msg.advance != 0
		m.catalogRev++
	case albums:
		if msg.appendPage {
			m.albums = append(m.albums, msg.albums...)
		} else {
			m.albums = msg.albums
		}
		m.offset += msg.advance
		m.more = msg.more && msg.advance != 0
		m.catalogRev++
	case albumTracks:
		m.album = msg.album
		m.albumFormats = msg.formats
		m.selected = make(map[int]bool, len(m.album.Tracks))
		for i := range m.album.Tracks {
			m.selected[i] = true
		}
		m.catalogRev++
	case formats:
		m.candidates, m.formats = msg.tracks, msg.formats
	}
	return nil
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
	if m.statusPending || m.quitting || (!grantValid && len(m.queue.runs) == 0 && m.queue.cooldown().IsZero()) {
		return nil
	}
	m.statusPending = true
	delay := time.Second
	if grantValid && len(m.queue.runs) == 0 {
		delay = max(0, min(time.Second, time.Until(m.grantExpiry)))
	}
	return tea.Tick(delay, func(now time.Time) tea.Msg { return statusTick{now} })
}
