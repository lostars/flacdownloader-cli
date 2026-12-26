package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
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

type resultPage[T any] struct {
	items      []T
	hasMore    bool
	nextOffset int
}

const maxNavStackDepth = 10

type navSnapshot struct {
	page          page
	source        site.Source
	albumMode     bool
	topMode       bool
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
	album         site.Album
	albumFormats  []site.Format
	selected      map[int]bool
	cursor        int
	scrollOff     int
}

type Model struct {
	ctx    context.Context
	client *site.Client
	cfg    config.Config
	paths  config.Paths
	debug  bool

	page                  page
	detailBack            page
	formatOpen            bool
	formatFromAlbum       bool
	formatBatchPolicy     bool
	formatCursor          int
	formatScrollOff       int
	source                site.Source
	albumMode             bool
	topMode               bool
	cursor, width, height int
	scrollOff             int
	theme                 theme
	input                 textInput
	queryPick             bool
	queryPickCursor       int
	queryReturnPage       page
	queryReturnCursor     int
	queryReturnQueue      bool
	queryReturnSnap       *navSnapshot
	searchHistory         []string
	historyPos            int
	historyDraft          []rune
	status, note          string
	toastUntil            time.Time
	addedUntil            time.Time
	maintenance           bool
	helpOpen              bool
	quitConfirm           bool
	quitChoice            int
	pendingG              bool
	filterActive          bool
	filterInput           textInput
	filterQuery           string
	filterCache           filterCache
	visualMode            bool
	visualAnchor          int
	visualValue           bool
	visualBase            map[int]bool
	tableScroll           tableScroll
	catalogRev            int
	tableCache            tableCache
	bodyCache             []string
	bodyCacheKey          bodyCacheKey
	shortOutputDir        string

	grantExpiry      time.Time
	remain           *int
	statusNow        time.Time
	statusPending    bool
	savePending      bool
	saveDirty        bool
	stateSavePending bool
	stateSaveDirty   bool
	stateVersion     int
	stateExtra       map[string]json.RawMessage

	requestID      int
	loading        bool
	spinnerFrame   int
	spinnerPending bool
	cancel         context.CancelFunc
	queryText      string
	offset         int
	more           bool
	resultPageIdx  int
	trackPages     []resultPage[site.Track]
	albumPages     []resultPage[site.Album]
	topCharts      site.TopCharts
	topTabs        []site.TopChartTab
	topTabIdx      int
	tracks         []site.Track
	albums         []site.Album
	album          site.Album
	albumFormats   []site.Format
	selected       map[int]bool
	candidates     []site.Track
	formats        []site.Format
	navStack       []navSnapshot

	covers   *download.CoverCache
	cover    coverPreview
	queue    downloadQueue
	quitting bool
}

type configSaved struct {
	err error
}

type configReloaded struct {
	cfg config.Config
	err error
}

func New(ctx context.Context, client *site.Client, cfg config.Config, paths config.Paths) *Model {
	now := time.Now()
	expiry, _ := config.Expiry(cfg.FDSP)
	covers := download.NewCoverCache(0, 0)
	sched := *download.NewScheduler(client, paths.State, cfg, covers)
	var history []string
	var stateNote string
	stateVersion := config.AppStateVersion
	var stateExtra map[string]json.RawMessage
	stateFile := paths.StateFile()
	if st, err := config.LoadState(stateFile); err == nil {
		history = st.SearchHistory
		stateVersion = st.Version
		stateExtra = st.Extra
		jobs, maxJobID := decodeQueueState(st.QueueJobs)
		sched.RestoreJobs(jobs, maxJobID, now)
	} else if stateFile != "" {
		_ = os.Rename(stateFile, stateFile+".corrupt")
		stateNote = i18n.T("Corrupted state.json was backed up and reset", "state.json 已损坏，已备份并重置")
	}
	return &Model{
		ctx: ctx, client: client, cfg: cfg, paths: paths,
		page: query, source: site.Qobuz, queryReturnPage: query,
		width: 80, height: 24, theme: defaultTheme(), statusNow: now, grantExpiry: expiry,
		shortOutputDir: shortPath(cfg.OutputDir),
		note:           stateNote,
		searchHistory:  history,
		stateVersion:   stateVersion,
		stateExtra:     stateExtra,
		covers:         covers,
		cover:          coverPreview{cache: newPreviewArtCache(64)},
		queue:          downloadQueue{sched: sched},
	}
}

func (m *Model) SetDebug(enabled bool) {
	m.debug = enabled
	m.bodyCache = nil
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

func (m *Model) showAdded() {
	now := time.Now()
	if m.statusNow.After(now) {
		now = m.statusNow
	}
	m.addedUntil = now.Add(2 * time.Second)
}

func (m *Model) Init() tea.Cmd {
	cmds := m.runStartupTasks()
	cmds = append(cmds, tea.RequestBackgroundColor, tea.RequestTerminalVersion, m.statusClock())
	if !m.theme.noColor && os.Getenv("TMUX") == "" && detectCoverMode(m.theme) != coverKitty {
		cmds = append(cmds, tea.Raw(ansi.RequestPrimaryDeviceAttributes))
	}
	return tea.Batch(cmds...)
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
		if !m.addedUntil.IsZero() && !m.statusNow.Before(m.addedUntil) {
			m.addedUntil = time.Time{}
		}
		m.queue.sample(m.statusNow)
		cmd := m.statusClock()
		return m, cmd
	case spinnerTick:
		m.spinnerPending = false
		if m.loading {
			m.spinnerFrame = (m.spinnerFrame + 1) % len(spinnerFrames)
			cmd := m.spinnerClock()
			return m, cmd
		}
		m.spinnerFrame = 0
		return m, nil
	case workerEvent:
		cmd := m.handleWorker(msg)
		if m.displayPage() == queuePage {
			m.bodyCache = nil
			m.syncViewState()
		}
		return m, tea.Batch(cmd, m.statusClock())
	case queueWake:
		cmd := m.wakeQueue(msg)
		if m.displayPage() == queuePage {
			m.bodyCache = nil
			m.syncViewState()
		}
		return m, tea.Batch(cmd, m.statusClock())
	case configSaved:
		m.savePending = false
		if msg.err != nil {
			m.note = i18n.T("Failed to save refreshed credential", "保存站点返回的凭证失败")
			m.bodyCache = nil
		}
		if m.saveDirty {
			m.saveDirty = false
			cmd := m.persistConfig()
			return m, cmd
		}
		return m, nil
	case stateSaved:
		m.stateSavePending = false
		if msg.err != nil {
			m.note = i18n.T("Failed to save application state", "保存应用状态失败")
			m.bodyCache = nil
		}
		if m.stateSaveDirty {
			m.stateSaveDirty = false
			cmd := m.persistState()
			return m, cmd
		}
		return m, nil
	case coverRawPaintDue:
		if msg.seq == m.cover.rawPaintSeq &&
			!m.quitting &&
			!m.hasCoverOverlay() &&
			m.coverMode() == m.cover.rawMode &&
			m.cover.rawMode.isRawOverlay() &&
			m.activeCoverURL() == m.cover.rawURL &&
			m.cover.rawPayload != "" {
			if vp, ok := m.coverViewport(); ok && vp.originRow == m.cover.rawRect.row && vp.originCol == m.cover.rawRect.col {
				m.cover.rawPainted = true
				return m, tea.Raw(rawOverlayPaintSeq(m.cover.rawRect.row, m.cover.rawRect.col, m.cover.rawPayload))
			}
		}
		return m, nil
	}

	m.bodyCache = nil
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		clearRaw := m.clearRawCover()
		m.width, m.height = msg.Width, msg.Height
		if m.page == detailPage && m.layout().split {
			m.page = m.detailBack
			m.detailBack = query
		}
		cmd = tea.Batch(clearRaw, m.syncActiveCover(false))
	case tea.BackgroundColorMsg:
		clearRaw := m.clearRawCover()
		m.theme = newTheme(msg.IsDark())
		cmd = tea.Batch(clearRaw, m.syncActiveCover(false))
	case uv.PrimaryDeviceAttributesEvent:
		if hasSixelAttribute(msg) && os.Getenv("TMUX") == "" && !m.cover.sixelDetected {
			m.cover.sixelDetected = true
			cmd = m.syncActiveCover(false)
		}
	case tea.TerminalVersionMsg:
		var seq []tea.Cmd
		if !m.theme.noColor && !m.cover.trueColorApplied && isTrueColorTerminalVersion(msg.Name) {
			m.cover.trueColorApplied = true
			if clearRaw := m.clearRawCover(); clearRaw != nil {
				seq = append(seq, clearRaw)
			}
			seq = append(seq,
				func() tea.Msg { return tea.ColorProfileMsg{Profile: colorprofile.TrueColor} },
				tea.ClearScreen,
			)
		}
		if isKittyTerminalVersion(msg.Name) && os.Getenv("TMUX") == "" && !m.cover.kittyDetected {
			m.cover.kittyDetected = true
			if clearRaw := m.resetRawCover(); clearRaw != nil {
				seq = append(seq, clearRaw)
			}
			if syncCmd := m.syncActiveCover(false); syncCmd != nil {
				seq = append(seq, syncCmd)
			}
		} else if isITerm2TerminalVersion(msg.Name) && os.Getenv("TMUX") == "" && !m.cover.iterm2Detected {
			m.cover.iterm2Detected = true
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
				cmd = tea.Batch(m.syncCoverRender(), m.prefetchNeighborCovers())
			}
		}
	case coverRendered:
		switch msg.mode {
		case coverKitty, coverITerm2:
			if m.cover.pendingEncodeURL == msg.url {
				m.cover.pendingEncodeURL = ""
			}
			if m.activeCoverURL() == msg.url && m.cover.url == msg.url && m.cover.img != nil {
				if msg.err != nil {
					m.cover.errURL, m.cover.err = msg.url, msg.err.Error()
				} else {
					m.cover.pngData = msg.pngData
					if m.cover.cache != nil {
						m.cover.cache.put(msg.url, previewArt{img: m.cover.img, pngData: msg.pngData})
					}
					cmd = m.syncCoverRender()
				}
			}
		case coverSixel:
			if m.cover.pendingRawURL == msg.url && m.cover.pendingRawMode == coverSixel && m.cover.pendingRawCols == msg.cols && m.cover.pendingRawRows == msg.rows {
				m.cover.pendingRawURL, m.cover.pendingRawMode, m.cover.pendingRawCols, m.cover.pendingRawRows = "", coverNone, 0, 0
			}
			if m.activeCoverURL() == msg.url && m.cover.url == msg.url && m.cover.img != nil {
				if msg.err != nil {
					m.cover.errURL, m.cover.err = msg.url, msg.err.Error()
				} else if msg.rawPayload != "" && m.coverMode() == coverSixel {
					if vp, ok := m.coverViewport(); ok {
						clearOld := m.clearRawCover()
						m.cover.rawURL = msg.url
						m.cover.rawMode = coverSixel
						m.cover.rawRect = rawCoverRect{row: vp.originRow, col: vp.originCol, cols: msg.cols, rows: msg.rows}
						m.cover.rawPayload = msg.rawPayload
						if !m.hasCoverOverlay() {
							cmd = tea.Batch(clearOld, m.scheduleRawCoverPaint())
						} else {
							cmd = clearOld
						}
					}
				}
			}
		}
	case coverUploaded:
		if m.activeCoverURL() == msg.url && m.cover.pendingKittyID == msg.id && m.cover.pendingKittyURL == msg.url && m.cover.img != nil {
			m.cover.pendingKittyID, m.cover.pendingKittyURL, m.cover.pendingKittyCols, m.cover.pendingKittyRows = 0, "", 0, 0
			m.cover.kittyID, m.cover.kittyURL, m.cover.kittyCols, m.cover.kittyRows = msg.id, msg.url, msg.cols, msg.rows
		}
	case tea.PasteMsg:
		if m.quitting || m.quitConfirm || m.helpOpen || m.formatOpen {
			break
		}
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
		prevOverlay := m.hasCoverOverlay()
		cmd = m.finishLoad(msg)
		if m.hasCoverOverlay() != prevOverlay {
			if m.hasCoverOverlay() {
				cmd = tea.Batch(cmd, m.clearRawCover())
			} else {
				cmd = tea.Batch(cmd, m.syncActiveCover(false))
			}
		}
	case maintenanceStatus:
		m.maintenance = bool(msg)
	case startupCheckWarning:
		if msg != "" && m.status == "" {
			m.status = string(msg)
			m.note = ""
			m.toastUntil = time.Time{}
		}
	case configReloaded:
		cmd = m.applyReloadedConfig(msg)
	case revealResult:
		m.handleRevealResult(msg)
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
		prevOverlay := m.hasCoverOverlay()
		cmd = m.key(msg)
		switch {
		case m.hasCoverOverlay() && !prevOverlay:
			cmd = tea.Batch(cmd, m.clearRawCover())
		case !m.hasCoverOverlay() && prevOverlay:
			cmd = tea.Batch(cmd, m.syncActiveCover(false))
		case m.activeCoverURL() != prevCover:
			cmd = tea.Batch(cmd, m.syncActiveCover(true))
		}
	}
	m.syncViewState()
	return m, tea.Batch(cmd, m.animateTable(), m.statusClock(), m.spinnerClock())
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

func (m *Model) itemCount() int {
	switch m.page {
	case tracks, albums, albumTracks:
		return m.visibleCount(m.page)
	default:
		return 1
	}
}

func (m *Model) reloadConfig() tea.Cmd {
	if strings.TrimSpace(m.paths.Config) == "" {
		return m.showToast(i18n.T("No config file path configured", "未指定配置文件路径"))
	}
	paths := m.paths
	return func() tea.Msg {
		cfg, err := paths.LoadConfig()
		return configReloaded{cfg: cfg, err: err}
	}
}

func (m *Model) applyReloadedConfig(msg configReloaded) tea.Cmd {
	if msg.err != nil {
		return m.showToast(i18n.Tf("Config reload failed: %s", "配置重载失败：%s", msg.err.Error()))
	}
	oldGrant := strings.TrimSpace(m.cfg.FDSP)
	oldBypass := strings.TrimSpace(m.cfg.CFBypassForScrapingServer)
	oldBypassToken := strings.TrimSpace(m.cfg.CFBypassForScrapingServerToken)

	newGrant := strings.TrimSpace(msg.cfg.FDSP)
	newBypass := strings.TrimSpace(msg.cfg.CFBypassForScrapingServer)
	newBypassToken := strings.TrimSpace(msg.cfg.CFBypassForScrapingServerToken)

	m.cfg = msg.cfg
	m.shortOutputDir = shortPath(msg.cfg.OutputDir)
	m.status = ""

	now := time.Now()
	m.statusNow = now
	expiry, expErr := config.Expiry(msg.cfg.FDSP)
	if newGrant != oldGrant {
		m.applyGrant(msg.cfg.FDSP, expiry)
	} else {
		m.grantExpiry = expiry
	}
	if m.client != nil {
		m.client.SetInterval(time.Duration(msg.cfg.RequestIntervalMS) * time.Millisecond)
		m.client.SetDownloadLimit(msg.cfg.DownloadConcurrency)
	}
	m.syncScheduler()

	grantReady := newGrant != "" && expErr == nil && expiry.After(now)
	canResume := (grantReady && (newGrant != oldGrant || !m.queue.sched.GrantRejected)) ||
		(newBypass != "" && (newBypass != oldBypass || newBypassToken != oldBypassToken || !m.queue.sched.GrantRejected))

	var resumed int
	var persistCmd tea.Cmd
	if canResume {
		resumed = m.queue.sched.RetryNeedsGrant()
		if resumed > 0 {
			m.queue.rev++
			persistCmd = m.persistState()
		}
	}
	if resumed > 0 {
		m.showToast(i18n.Tf("Config reloaded · resumed %d pending job(s)", "配置已重载 · 已续跑 %d 个等待凭证的任务", resumed))
	} else {
		m.showToast(i18n.T("Config reloaded", "配置已重载"))
	}
	return tea.Batch(m.startQueued(), m.startupCheck(), persistCmd)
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
	m.grantExpiry, m.statusNow = expiry, time.Now()
	m.queue.sched.SetGrant(value)
	if m.client != nil {
		m.client.SetGrant(value)
	}
}

func (m *Model) grantStatus() string {
	if m.grantExpiry.IsZero() {
		return i18n.T("fd_sp not configured", "未配置 fd_sp")
	}
	if !m.grantExpiry.After(m.statusNow) {
		return i18n.T("fd_sp expired", "fd_sp 已过期")
	}
	if m.queue.sched.GrantRejected {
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

type spinnerTick struct{}

var spinnerFrames = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

func (m *Model) spinnerClock() tea.Cmd {
	if !m.loading || m.spinnerPending || m.quitting {
		return nil
	}
	m.spinnerPending = true
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return spinnerTick{} })
}

func (m *Model) grantStatusCompact() (string, cellTone) {
	if strings.TrimSpace(m.cfg.CFBypassForScrapingServer) != "" {
		if m.remain != nil {
			tone := toneMuted
			if *m.remain <= 2 {
				tone = toneWarn
			}
			return i18n.Tf("Quota %d", "额度 %d", *m.remain), tone
		}
		return "", toneDefault
	}
	if m.grantExpiry.IsZero() {
		return i18n.T("fd_sp unset", "fd_sp 未配置"), toneWarn
	}
	if !m.grantExpiry.After(m.statusNow) {
		return i18n.T("fd_sp expired", "fd_sp 已过期"), toneWarn
	}
	if m.queue.sched.GrantRejected {
		return i18n.T("fd_sp renew", "fd_sp 需更新"), toneWarn
	}
	left := m.grantExpiry.Sub(m.statusNow)
	var dur string
	switch {
	case left >= time.Hour:
		dur = fmt.Sprintf("%dh%02dm", int(left/time.Hour), int((left%time.Hour)/time.Minute))
	case left >= time.Minute:
		dur = fmt.Sprintf("%dm", int((left+time.Minute-1)/time.Minute))
	default:
		dur = "<1m"
	}
	label := "fd_sp " + dur
	tone := toneMuted
	if left <= 5*time.Minute {
		tone = toneWarn
	}
	if m.remain != nil {
		label += i18n.Tf(" (%d)", " (余%d)", *m.remain)
		if *m.remain <= 2 {
			tone = toneWarn
		}
	}
	return label, tone
}

func (m *Model) statusClock() tea.Cmd {
	debugGrant := m.debug && m.grantExpiry.After(m.statusNow)
	compactGrant := !m.debug && strings.TrimSpace(m.cfg.CFBypassForScrapingServer) == "" && m.grantExpiry.After(m.statusNow)
	toastActive := !m.toastUntil.IsZero() && m.toastUntil.After(m.statusNow)
	addedActive := !m.addedUntil.IsZero() && m.addedUntil.After(m.statusNow)
	if m.statusPending || m.quitting || (!debugGrant && !compactGrant && !toastActive && !addedActive && len(m.queue.sched.Runs) == 0 && m.queue.cooldown().IsZero()) {
		return nil
	}
	m.statusPending = true
	delay := time.Second
	if len(m.queue.sched.Runs) == 0 && !debugGrant && !toastActive && !addedActive && m.queue.cooldown().IsZero() && compactGrant {
		delay = min(30*time.Second, max(time.Second, time.Until(m.grantExpiry)))
	} else if len(m.queue.sched.Runs) == 0 {
		if debugGrant {
			delay = max(0, min(delay, time.Until(m.grantExpiry)))
		}
		if toastActive {
			delay = max(0, min(delay, time.Until(m.toastUntil)))
		}
		if addedActive {
			delay = max(0, min(delay, time.Until(m.addedUntil)))
		}
	}
	return tea.Tick(delay, func(now time.Time) tea.Msg { return statusTick{now} })
}
