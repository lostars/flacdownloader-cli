package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

func (m *Model) layout() uiLayout {
	return computeLayout(m.width, m.height)
}

func shortPath(p string) string {
	p = safe(p)
	if p == "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	prefix := home + string(filepath.Separator)
	if after, ok := strings.CutPrefix(p, prefix); ok {
		return "~" + string(filepath.Separator) + after
	}
	return p
}

func safe(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) && r != '\u200d' {
			return ' '
		}
		return r
	}, value)
}

func (m *Model) renderInputLine(prefix string, input textInput, width int) string {
	before, after := string(input.value[:input.at]), string(input.value[input.at:])
	avail := max(1, width-ansi.StringWidth(prefix)-2)
	if ansi.StringWidth(before) >= avail {
		before = "…" + ansi.Cut(before, ansi.StringWidth(before)-max(0, avail-2), ansi.StringWidth(before))
	}
	return m.theme.prompt(prefix) + safe(before) + ansiReverse + " " + ansiReset + safe(after)
}

func (m *Model) inputView(width int) string {
	return m.renderInputLine("> ", m.input, width)
}

func (m *Model) renderPageBody(target page, l uiLayout, bodyHeight int) []string {
	padStr := strings.Repeat(" ", l.padX)
	if target == queuePage {
		left := m.queue.body(l.leftWidth, bodyHeight, l.split, m.visibleIndices(queuePage), m.filterQuery, m.tableScroll, m.theme)
		if len(left) > bodyHeight {
			left = left[:bodyHeight]
		}
		if l.split {
			right := m.previewPane(queuePage, l.rightWidth, bodyHeight)
			joined := joinPanes(left, right, l.leftWidth, l.rightWidth, bodyHeight, m.theme)
			out := make([]string, len(joined))
			for i, line := range joined {
				out[i] = padStr + line
			}
			return out
		}
		out := make([]string, len(left))
		for i, line := range left {
			out[i] = padStr + ansi.Truncate(line, l.innerWidth, "…")
		}
		return out
	}

	if target == detailPage {
		lines := m.previewPane(m.detailBack, l.innerWidth, bodyHeight)
		if len(lines) > bodyHeight {
			lines = lines[:bodyHeight]
		}
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = padStr + ansi.Truncate(line, l.innerWidth, "…")
		}
		return out
	}

	left := m.leftBodyView(target, l.leftWidth, bodyHeight, l.split)
	if len(left) > bodyHeight {
		left = left[:bodyHeight]
	}
	if l.split {
		right := m.previewPane(target, l.rightWidth, bodyHeight)
		joined := joinPanes(left, right, l.leftWidth, l.rightWidth, bodyHeight, m.theme)
		out := make([]string, len(joined))
		for i, line := range joined {
			out[i] = padStr + line
		}
		return out
	}
	out := make([]string, len(left))
	for i, line := range left {
		out[i] = padStr + ansi.Truncate(line, l.innerWidth, "…")
	}
	return out
}

type bodyCacheKey struct {
	active       page
	width        int
	height       int
	bodyHeight   int
	lang         i18n.Lang
	rev          int
	rawCount     int
	cursor       int
	scrollOff    int
	filter       string
	topMode      bool
	topTabIdx    int
	queryPick    bool
	queryPickCur int
	inputVal     string
	inputAt      int
	historyLen   int
	historyPos   int
	maintenance  bool
	tableFrame   int
	coverURL     string
	coverMode    coverMode
	coverKittyID uint8
	coverRawMode coverMode
	coverRawCols int
	coverRawRows int
	themeDark    bool
	themeNoColor bool
	selectedCnt  int
}

func (m *Model) currentBodyCacheKey(active page, l uiLayout, bodyHeight int) bodyCacheKey {
	cur := m.cursor
	scrollOff := m.scrollOff
	if active == queuePage {
		cur = m.queue.cursor
		scrollOff = m.queue.scrollOff
	}
	var inputVal string
	if active == query {
		inputVal = string(m.input.value)
	}
	return bodyCacheKey{
		active:       active,
		width:        l.width,
		height:       l.height,
		bodyHeight:   bodyHeight,
		lang:         i18n.Current(),
		rev:          m.pageRev(active),
		rawCount:     m.rawCount(active),
		cursor:       cur,
		scrollOff:    scrollOff,
		filter:       m.filterQuery,
		topMode:      m.topMode,
		topTabIdx:    m.topTabIdx,
		queryPick:    m.queryPick,
		queryPickCur: m.queryPickCursor,
		inputVal:     inputVal,
		inputAt:      m.input.at,
		historyLen:   len(m.searchHistory),
		historyPos:   m.historyPos,
		maintenance:  m.maintenance,
		tableFrame:   m.tableScroll.frame,
		coverURL:     m.cover.url,
		coverMode:    m.coverMode(),
		coverKittyID: m.cover.kittyID,
		coverRawMode: m.cover.rawMode,
		coverRawCols: m.cover.rawRect.cols,
		coverRawRows: m.cover.rawRect.rows,
		themeDark:    m.theme.dark,
		themeNoColor: m.theme.noColor,
		selectedCnt:  m.selectedTrackCount(),
	}
}

func (m *Model) renderBodyForPage(active page, l uiLayout, bodyHeight int) []string {
	if active == query {
		padStr := strings.Repeat(" ", l.padX)
		centered := m.queryPageView(l.innerWidth, bodyHeight)
		out := make([]string, len(centered))
		for i, line := range centered {
			out[i] = padStr + ansi.Truncate(line, l.innerWidth, "…")
		}
		return out
	}
	return m.renderPageBody(active, l, bodyHeight)
}

func (m *Model) bodyHeightFor(active page, l uiLayout) int {
	header := m.headerLines(active, l)
	footer := m.footerLines(active, l)
	topGap, botGap := 0, 0
	if !l.compact {
		topGap, botGap = 1, 1
	}
	return max(1, l.height-len(header)-len(footer)-topGap-botGap)
}

// syncViewState updates scroll offsets, table caches, and bodyCache inside Update()
// so View() remains completely side-effect free.
func (m *Model) syncViewState() {
	m.syncFilterCache()
	l := m.layout()
	active := m.displayPage()
	bodyHeight := m.bodyHeightFor(active, l)

	switch active {
	case queuePage:
		indices := m.visibleIndices(queuePage)
		m.queue.syncTableCache(l.leftWidth, indices, m.filterQuery)
		m.queue.syncScroll(l.leftWidth, bodyHeight, l.split, indices, m.theme)
	case tracks, albums, albumTracks:
		m.syncCatalogTableCache()
		headerLines := 0
		if m.maintenance {
			headerLines++
		}
		if active == tracks && m.topMode {
			headerLines += len(m.topChartBar(l.leftWidth))
		} else if active == albumTracks && !l.split && formatSummary(m.albumOptions()) != "" {
			headerLines++
		}
		space := max(1, bodyHeight-headerLines)
		rowsSpace := max(1, space-1)
		rowCount := m.visibleCount(active)
		if rowCount > 0 {
			m.scrollOff = scrollWindow(m.cursor, rowCount, rowsSpace, m.scrollOff)
		} else {
			m.scrollOff = 0
		}
	}

	if m.formatOpen && active != queuePage && len(m.formats) > 0 {
		chrome := 4
		if bodyHeight >= 6 {
			chrome++
		}
		listSpace := max(1, bodyHeight-chrome)
		cur := min(max(0, m.formatCursor), len(m.formats)-1)
		m.formatScrollOff = scrollWindow(cur, len(m.formats), listSpace, m.formatScrollOff)
	}

	key := m.currentBodyCacheKey(active, l, bodyHeight)
	if m.bodyCache == nil || m.bodyCacheKey != key {
		m.bodyCache = m.renderBodyForPage(active, l, bodyHeight)
		m.bodyCacheKey = key
	}
}

func (m *Model) View() tea.View {
	l := m.layout()
	active := m.displayPage()

	header := m.headerLines(active, l)
	footer := m.footerLines(active, l)
	topGap, botGap := 0, 0
	if !l.compact {
		topGap, botGap = 1, 1
	}
	bodyHeight := max(1, l.height-len(header)-len(footer)-topGap-botGap)

	var body []string
	key := m.currentBodyCacheKey(active, l, bodyHeight)
	if m.bodyCache != nil && m.bodyCacheKey == key {
		body = m.bodyCache
	} else {
		body = m.renderBodyForPage(active, l, bodyHeight)
	}

	if m.formatOpen && active != queuePage {
		modal, boxW := m.formatModalBox(l.innerWidth, bodyHeight)
		body = overlayModal(body, modal, boxW, l.padX, l.innerWidth, bodyHeight, m.theme.noColor)
	}
	if m.queryPick && active != query && active != queuePage {
		modal, boxW := m.sourcePickModalBox(l.innerWidth, bodyHeight)
		body = overlayModal(body, modal, boxW, l.padX, l.innerWidth, bodyHeight, m.theme.noColor)
	}
	if m.queue.open && m.queue.confirming {
		modal, boxW := m.conflictModalBox(l.innerWidth, bodyHeight)
		body = overlayModal(body, modal, boxW, l.padX, l.innerWidth, bodyHeight, m.theme.noColor)
	}
	if m.queue.open && m.queue.actionConfirm != queueActionNone {
		modal, boxW := m.queueActionModalBox(l.innerWidth, bodyHeight)
		body = overlayModal(body, modal, boxW, l.padX, l.innerWidth, bodyHeight, m.theme.noColor)
	}
	if m.helpOpen {
		modal, boxW := m.helpModalBox(active, l.innerWidth, bodyHeight)
		body = overlayModal(body, modal, boxW, l.padX, l.innerWidth, bodyHeight, m.theme.noColor)
	}
	if m.quitConfirm {
		modal, boxW := m.quitModalBox(l.innerWidth, bodyHeight)
		body = overlayModal(body, modal, boxW, l.padX, l.innerWidth, bodyHeight, m.theme.noColor)
	}

	lines := make([]string, 0, l.height)
	lines = append(lines, header...)
	for range topGap {
		lines = append(lines, "")
	}
	lines = append(lines, body...)
	for len(lines) < l.height-len(footer) {
		lines = append(lines, "")
	}
	lines = append(lines, footer...)
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}

func (m *Model) pageCrumb(active page, maxW int) string {
	prefix := ""
	if depth := len(m.navStack); depth > 0 && (active == tracks || active == albums || active == albumTracks) {
		prefix = fmt.Sprintf("‹%d ", depth)
	}
	avail := max(1, maxW-ansi.StringWidth(prefix))
	switch active {
	case query:
		if m.isHomeQuery() {
			return ""
		}
		return m.queryTargetLabel()
	case tracks:
		if m.topMode {
			base := i18n.T("Top Charts", "站点榜单")
			if m.topTabIdx >= 0 && m.topTabIdx < len(m.topTabs) {
				return prefix + ansi.Truncate(base+" · "+m.topTabs[m.topTabIdx].Label, avail, "…")
			}
			return prefix + base
		}
		return prefix + m.source.String() + i18n.T(" Tracks", " 曲目")
	case albums:
		if m.source == "" {
			return prefix + i18n.T("Qobuz Albums", "Qobuz 专辑")
		}
		return prefix + m.source.String() + i18n.T(" Albums", " 专辑")
	case albumTracks:
		label := safe(albumTitle(m.album))
		if m.album.Artist != "" {
			label += " · " + safe(m.album.Artist)
		}
		if year := releaseYear(m.album); year != "—" {
			suffix := " · " + year
			return prefix + ansi.Truncate(label, max(0, avail-ansi.StringWidth(suffix)), "…") + suffix
		}
		return prefix + ansi.Truncate(label, avail, "…")
	case detailPage:
		if m.detailBack == albums {
			return i18n.T("Album Details", "专辑详情")
		}
		return i18n.T("Track Details", "曲目详情")
	case queuePage:
		return m.queueHeading(maxW)
	default:
		return ""
	}
}

func (m *Model) headerLines(active page, l uiLayout) []string {
	th := m.theme
	pad := strings.Repeat(" ", l.padX)
	w := l.innerWidth

	brand := "Flac Downloader"
	outPath := m.shortOutputDir
	if outPath == "" {
		outPath = shortPath(m.cfg.OutputDir)
	}
	output := i18n.T("Output ", "下载目录 ") + outPath
	rightPlain := output
	rightStyled := th.mutedText(output)
	if m.debug {
		grant := safe(m.grantStatus())
		if active == query && m.isHomeQuery() {
			rightPlain = grant + " · " + output
			rightStyled = th.mutedText(rightPlain)
		} else {
			rightPlain = grant
			rightStyled = th.mutedText(rightPlain)
		}
	} else if compact, tone := m.grantStatusCompact(); compact != "" {
		compactSafe := safe(compact)
		compactStyled := th.mutedText(compactSafe)
		if tone == toneWarn {
			compactStyled = th.warnText(compactSafe)
		}
		rightPlain = compactSafe + " · " + output
		rightStyled = compactStyled + th.mutedText(" · "+output)
	}
	var preferPlain, preferStyled string
	if lbl := config.PreferPolicyLabel(m.cfg.PreferPolicy); lbl != "" {
		preferPlain = i18n.T("Prefer ", "偏好 ") + lbl
		preferStyled = th.okText(preferPlain)
	}
	rightW := ansi.StringWidth(rightPlain)
	if preferStyled != "" {
		rightStyled = preferStyled + th.mutedText(" · ") + rightStyled
		rightW += ansi.StringWidth(preferPlain) + 3
	}

	crumbBudget := max(8, w-ansi.StringWidth(brand)-3)
	if active == albumTracks && w < 45 {
		// On very narrow album detail screens, give the breadcrumb the full width so the year stays visible.
		crumb := m.pageCrumb(active, w)
		return []string{pad + th.heading(crumb)}
	}

	crumb := m.pageCrumb(active, crumbBudget)
	leftStyled := th.title(brand)
	leftW := ansi.StringWidth(brand)
	if crumb != "" {
		sep := " › "
		leftStyled += th.mutedText(sep) + th.heading(crumb)
		leftW += ansi.StringWidth(sep) + ansi.StringWidth(crumb)
	}
	if leftW+2+rightW <= w {
		return []string{pad + leftStyled + strings.Repeat(" ", w-leftW-rightW) + rightStyled}
	}
	// If breadcrumb + right info doesn't fit on 1 line, try truncating breadcrumb first on wide enough screens.
	if crumb != "" && ansi.StringWidth(brand)+3+10+2+rightW <= w {
		shortCrumb := m.pageCrumb(active, w-ansi.StringWidth(brand)-3-2-rightW)
		ls := th.title(brand) + th.mutedText(" › ") + th.heading(shortCrumb)
		lw := ansi.StringWidth(brand) + 3 + ansi.StringWidth(shortCrumb)
		return []string{pad + ls + strings.Repeat(" ", max(1, w-lw-rightW)) + rightStyled}
	}
	return []string{
		pad + ansi.Truncate(leftStyled, w, "…"),
		pad + ansi.Truncate(rightStyled, w, "…"),
	}
}

func (m *Model) modePill(active page) (string, cellTone) {
	switch {
	case m.quitConfirm:
		return i18n.T("CONFIRM", "确认"), toneDanger
	case m.helpOpen:
		return i18n.T("HELP", "帮助"), toneAccent
	case m.filterActive:
		return i18n.T("FILTER", "筛选"), toneOK
	case m.queue.open && (m.queue.confirming || m.queue.actionConfirm != queueActionNone):
		return i18n.T("CONFIRM", "确认"), toneDanger
	case active == queuePage:
		return i18n.T("QUEUE", "队列"), toneQueue
	case active == detailPage:
		return i18n.T("DETAIL", "详情"), toneAccent
	case m.formatOpen:
		return i18n.T("QUALITY", "音质"), toneWarn
	case m.visualMode:
		return i18n.T("VISUAL", "框选"), toneWarn
	case m.loading && active != queuePage:
		frame := spinnerFrames[m.spinnerFrame%len(spinnerFrames)]
		return frame + " " + i18n.T("LOADING", "加载中"), toneWarn
	case !m.addedUntil.IsZero() && m.addedUntil.After(m.statusNow):
		return i18n.T("ADDED", "已加入"), toneOK
	case m.queryPick && active != queuePage:
		return i18n.T("SOURCE", "选源"), toneWarn
	case active == query && m.isHomeQuery():
		return i18n.T("HOME", "首页"), toneAccent
	case active == query:
		return i18n.T("SEARCH", "搜索"), toneOK
	default:
		return i18n.T("NORMAL", "浏览"), toneAccent
	}
}

func (m *Model) footerLines(active page, l uiLayout) []string {
	return []string{
		m.statusLine(active, l),
		m.commandLine(active, l),
	}
}

func (m *Model) statusLine(active page, l uiLayout) string {
	th := m.theme
	pad := strings.Repeat(" ", l.padX)
	w := l.innerWidth
	modeLabel, modeTone := m.modePill(active)

	var leftBuf strings.Builder
	leftW := 0
	pill := th.statusPill(modeTone, modeLabel)
	leftBuf.WriteString(pill)
	leftW += ansi.StringWidth(modeLabel) + 2

	if (active == albumTracks && len(m.album.Tracks) > 0) ||
		(active == tracks && (m.visualMode || m.selectedTrackCount() > 0) && len(m.tracks) > 0) {
		selectedCount := m.selectedTrackCount()
		availCount := m.availableTrackCount()
		selText := i18n.Tf("Selected %d/%d", "已选 %d/%d", selectedCount, availCount)
		selTone := toneOK
		if selectedCount == 0 {
			selTone = toneWarn
		}
		leftBuf.WriteString(th.statusFill(2))
		leftBuf.WriteString(th.statusText(selTone, selText))
		leftW += 2 + ansi.StringWidth(selText)
		if totalTracks := len(m.selectableTracks()); totalTracks > availCount {
			uText := i18n.Tf("%d unavailable", "%d 首地区不可用", totalTracks-availCount)
			leftBuf.WriteString(th.statusFill(2))
			leftBuf.WriteString(th.statusText(toneWarn, uText))
			leftW += 2 + ansi.StringWidth(uText)
		}
	}

	if m.filterQuery != "" {
		fText := i18n.Tf("Filter: %s", "筛选：%s", safe(m.filterQuery))
		leftBuf.WriteString(th.statusFill(2))
		leftBuf.WriteString(th.statusText(toneOK, fText))
		leftW += 2 + ansi.StringWidth(fText)
	} else if (active == tracks || active == albums) && !m.topMode && m.queryText != "" {
		qText := fmt.Sprintf("%q", safe(m.queryText))
		maxQ := max(0, w/3)
		if maxQ >= 6 {
			qText = ansi.Truncate(qText, maxQ, "…")
			leftBuf.WriteString(th.statusFill(2))
			leftBuf.WriteString(th.statusText(toneMuted, qText))
			leftW += 2 + ansi.StringWidth(qText)
		}
	}

	var rightBuf strings.Builder
	rightW := 0
	if m.quitting {
		msg := i18n.T("Stopping downloads…", "正在停止下载…")
		rightBuf.WriteString(th.statusText(toneWarn, msg))
		rightW += ansi.StringWidth(msg)
	} else {
		posTag := m.positionTag(active)
		avail := max(8, w-leftW-3)
		if posTag != "" {
			avail = max(8, avail-ansi.StringWidth(posTag)-2)
		}
		summary := m.queue.summaryOnStatus(avail, m.statusNow, th)
		if summary != "" {
			rightBuf.WriteString(summary)
			rightW += ansi.StringWidth(summary)
		}
		if posTag != "" {
			if rightW > 0 {
				rightBuf.WriteString(th.statusFill(2))
				rightW += 2
			}
			rightBuf.WriteString(th.statusText(toneDefault, posTag))
			rightW += ansi.StringWidth(posTag)
		}
	}
	rightBuf.WriteString(th.statusFill(1))
	rightW++

	var bar string
	if leftW+1+rightW <= w {
		bar = leftBuf.String() + th.statusFill(w-leftW-rightW) + rightBuf.String()
	} else {
		bar = ansi.Truncate(leftBuf.String()+th.statusFill(1)+rightBuf.String(), w, "…")
	}
	if !th.noColor {
		bar += ansiReset
	}
	return pad + bar
}

func (m *Model) positionTag(active page) string {
	if m.formatOpen && active != queuePage {
		total := len(m.formats)
		if total == 0 {
			return ""
		}
		return fmt.Sprintf("%d/%d", min(max(m.formatCursor+1, 1), total), total)
	}
	switch active {
	case tracks, albums:
		total := m.visibleCount(active)
		pos := "0/0"
		if total > 0 {
			pos = fmt.Sprintf("%d/%d", min(max(m.cursor+1, 1), total), total)
		}
		if m.isPaginated(active) {
			pageTag := i18n.Tf("P%d", "第%d页", m.resultPageIdx+1)
			if m.hasNextPage() && m.filterQuery == "" {
				pos += "+"
			}
			return pageTag + " · " + pos
		}
		return pos
	case albumTracks:
		total := m.visibleCount(albumTracks)
		if total == 0 {
			return "0/0"
		}
		return fmt.Sprintf("%d/%d", min(max(m.cursor+1, 1), total), total)
	case detailPage:
		if m.detailBack == albums {
			return i18n.T("Album Details", "专辑详情")
		}
		return i18n.T("Track Details", "曲目详情")
	case queuePage:
		total := m.visibleCount(queuePage)
		if total == 0 {
			return ""
		}
		return fmt.Sprintf("%d/%d", min(max(m.queue.cursor+1, 1), total), total)
	default:
		return ""
	}
}

func (m *Model) commandLine(active page, l uiLayout) string {
	th := m.theme
	pad := strings.Repeat(" ", l.padX)
	w := l.innerWidth

	if m.filterActive {
		return pad + ansi.Truncate(m.renderInputLine("/ ", m.filterInput, w), w, "…")
	}
	if m.queue.open && m.queue.actionConfirm != queueActionNone {
		hint := i18n.T("↑/↓/←/→ Select · Enter Confirm · Esc Cancel", "↑/↓/←/→ 选择 · Enter 确认 · Esc 取消")
		return pad + th.mutedText(ansi.Truncate(hint, w, "…"))
	}
	if m.queue.open && m.queue.confirming {
		hint := i18n.T("↑/↓/←/→ Select · Enter Confirm · s/o/S/O Quick · Esc Cancel", "↑/↓/←/→ 选择 · Enter 确认 · s/o/S/O 快捷 · Esc 取消")
		return pad + th.mutedText(ansi.Truncate(hint, w, "…"))
	}
	if m.quitting {
		return pad + th.mutedText(ansi.Truncate(i18n.T("Stopping downloads, keeping partial files…", "正在结束下载，保留暂存文件…"), w, "…"))
	}
	if m.status != "" {
		return pad + th.warnText(ansi.Truncate(safe(m.status), w, "…"))
	}
	if m.note != "" {
		return pad + th.okText(ansi.Truncate(safe(m.note), w, "…"))
	}
	return pad + m.shortcutBar(active, w)
}

func (m *Model) topChartBar(width int) []string {
	if !m.topMode || len(m.topTabs) == 0 {
		return nil
	}
	th := m.theme
	var regIndices, srcIndices []int
	for i, tab := range m.topTabs {
		if tab.IsSource {
			srcIndices = append(srcIndices, i)
		} else {
			regIndices = append(regIndices, i)
		}
	}
	tabLabel := func(idx int) string {
		lbl := m.topTabs[idx].Label
		if idx < 9 {
			return fmt.Sprintf("%d:%s", idx+1, lbl)
		}
		return lbl
	}
	styleTab := func(idx int, lbl string) string {
		if idx == m.topTabIdx {
			return th.title(lbl)
		}
		return th.mutedText(lbl)
	}
	formatSingle := func(prefix string, indices []int) (string, int) {
		var b strings.Builder
		w := 0
		if prefix != "" {
			b.WriteString(th.mutedText(prefix))
			w += ansi.StringWidth(prefix)
		}
		for pos, idx := range indices {
			if pos > 0 || prefix != "" {
				b.WriteString("  ")
				w += 2
			}
			lbl := tabLabel(idx)
			b.WriteString(styleTab(idx, lbl))
			w += ansi.StringWidth(lbl)
		}
		return b.String(), w
	}
	wrapGroup := func(prefix string, indices []int) []string {
		if len(indices) == 0 {
			return nil
		}
		prefixW := ansi.StringWidth(prefix)
		indentW := prefixW + 2
		if indentW >= width-6 {
			indentW = 2
		}
		indent := strings.Repeat(" ", indentW)

		var lines []string
		var b strings.Builder
		lineW := 0
		if prefix != "" {
			b.WriteString(th.mutedText(prefix))
			lineW = prefixW
		}
		onFirstItem := true
		for _, idx := range indices {
			lbl := tabLabel(idx)
			itemW := ansi.StringWidth(lbl)
			sepW := 2
			if lineW == 0 {
				sepW = 0
			}
			if !onFirstItem && lineW+sepW+itemW > width {
				lines = append(lines, b.String())
				b.Reset()
				b.WriteString(indent)
				lineW = indentW
				sepW = 0
			}
			if sepW > 0 {
				b.WriteString("  ")
				lineW += sepW
			}
			b.WriteString(styleTab(idx, lbl))
			lineW += itemW
			onFirstItem = false
		}
		if b.Len() > 0 {
			lines = append(lines, b.String())
		}
		return lines
	}

	regPrefix := i18n.T("Region", "区域")
	srcPrefix := i18n.T("Source", "源")
	if len(regIndices) > 0 && len(srcIndices) > 0 {
		regLine, regW := formatSingle(regPrefix, regIndices)
		srcLine, srcW := formatSingle(srcPrefix, srcIndices)
		sep := th.sep()
		if regW+ansi.StringWidth(sep)+srcW <= width {
			return []string{regLine + sep + srcLine, ""}
		}
	}
	var out []string
	out = append(out, wrapGroup(regPrefix, regIndices)...)
	out = append(out, wrapGroup(srcPrefix, srcIndices)...)
	if len(out) > 0 {
		out = append(out, "")
	}
	return out
}

func (m *Model) leftBodyView(active page, width, height int, split bool) []string {
	th := m.theme
	var lines []string
	if m.maintenance {
		lines = append(lines, th.warnText(i18n.T("Site under maintenance", "站点维护中")))
	}
	var grid table
	if active == m.page {
		grid = m.catalogTable()
	}
	switch active {
	case tracks:
		if m.topMode {
			lines = append(lines, m.topChartBar(width)...)
		}
	case albumTracks:
		if !split {
			if opts := formatSummary(m.albumOptions()); opts != "" {
				lines = append(lines, th.mutedText(i18n.T("Formats: ", "可选音质：")+opts))
			}
		}
	}

	space := max(1, height-len(lines))
	if active == tracks || active == albums || active == albumTracks {
		switch {
		case len(grid.rows) > 0:
			rowsSpace := max(1, space-1)
			rendered := grid.render(m.cursor, rowsSpace, width, m.scrollOff, m.tableScroll, th)
			lines = append(lines, rendered...)
		case m.filterQuery != "":
			lines = append(lines, th.mutedText(i18n.T("No matching results", "没有匹配的结果")))
		case active == albums || active == tracks:
			lines = append(lines, th.mutedText(i18n.T("No results found", "没有找到结果")))
		}
	}
	return lines
}

type shortcut struct {
	key, desc string
	essential bool
}

// shortcutBar renders a minimal 4-item hint line (no duplication with status bar).
func (m *Model) shortcutBar(active page, width int) string {
	var items []shortcut
	add := func(key, en, zh string, essential bool) {
		items = append(items, shortcut{key: key, desc: i18n.T(en, zh), essential: essential})
	}
	if m.quitConfirm {
		add("Enter", "Confirm", "确认", true)
		add("y", "Exit", "退出", true)
		add("Esc", "Cancel", "取消", true)
		return renderShortcuts(items, width, m.theme)
	}
	if m.loading && active != queuePage {
		add("Esc", "Cancel", "取消", true)
		if active == query {
			add("Tab", "Queue", "队列", true)
			add("Ctrl+C", "Quit", "退出", true)
		} else {
			add("Tab", "Queue", "队列", true)
			add("?", "Help", "帮助", false)
			add("q", "Quit", "退出", true)
		}
		return renderShortcuts(items, width, m.theme)
	}
	if m.formatOpen && active != queuePage {
		add("Enter", "Enqueue", "加入队列", true)
		if n := min(len(m.formats), 9); n > 1 {
			add(fmt.Sprintf("1-%d", n), "Quick", "直选", true)
		}
		add("Esc", "Cancel", "取消", true)
		add("Tab", "Queue", "队列", false)
		return renderShortcuts(items, width, m.theme)
	}
	if m.queryPick && active != query && active != queuePage {
		add("Enter", "Select", "确认", true)
		add("1-6", "Quick", "直选", true)
		add("Esc", "Cancel", "取消", true)
		add("Tab", "Queue", "队列", false)
		return renderShortcuts(items, width, m.theme)
	}
	switch active {
	case query:
		switch {
		case m.queryPick:
			add("Enter", "Select", "确认", true)
			add("1-6", "Quick", "直选", true)
			add("Esc", "Cancel", "取消", true)
			add("Tab", "Queue", "队列", true)
		case m.isHomeQuery():
			add("Enter", "Search", "搜索", true)
			add("Ctrl+S", "Source", "切换来源", true)
			add("Ctrl+T", "Charts", "榜单", true)
			add("Tab", "Queue", "队列", true)
		default:
			add("Enter", "Search", "搜索", true)
			add("Ctrl+S", "Source", "切换来源", true)
			add("Esc", "Back", "返回", true)
			add("Tab", "Queue", "队列", true)
		}
	case tracks, albums:
		if active == tracks && m.visualMode {
			add("j/k", "Range", "框选", true)
			add("v/Enter", "Confirm", "确认", true)
			add("Esc", "Cancel", "取消", true)
			break
		}
		add("Enter", "Open", "打开", true)
		if m.cfg.PreferPolicy != "" {
			add("d", "Quick", "偏好下载", true)
		}
		if m.canOpenDetail() {
			add("i", "Info", "详情", true)
		}
		switch {
		case active == tracks && m.topMode && len(m.topTabs) > 1:
			add("h/l", "Chart", "切榜", true)
		case m.filterQuery == "" && m.hasPrevPage() && m.hasNextPage():
			add("h/l", "Page", "翻页", true)
		case m.filterQuery == "" && m.hasNextPage():
			add("l/→", "Next", "下一页", true)
		case m.filterQuery == "" && m.hasPrevPage():
			add("h/←", "Prev", "上一页", true)
		default:
			add("/", "Filter", "筛选", true)
		}
		add("Tab", "Queue", "队列", true)
		add("S", "Source", "切源", false)
		add("?", "Help", "帮助", false)
	case albumTracks:
		if m.visualMode {
			add("j/k", "Range", "框选", true)
			add("v/Enter", "Confirm", "确认", true)
			add("Esc", "Cancel", "取消", true)
		} else {
			add("Space", "Toggle", "选曲", true)
			if m.canOpenDetail() {
				add("i", "Info", "详情", true)
			} else {
				add("v", "Visual", "框选", false)
			}
			add("Enter", "Quality", "选音质", true)
			if m.cfg.PreferPolicy != "" {
				add("d", "Quick", "偏好下载", true)
			}
			add("?", "Help", "帮助", false)
		}
	case detailPage:
		add("i/Esc", "Back", "返回", true)
		add("Tab", "Queue", "队列", true)
		add("s", "Search", "搜索", false)
		add("?", "Help", "帮助", false)
	case queuePage:
		q := &m.queue
		if len(q.sched.Jobs) > 0 {
			real := m.realIndex(queuePage, q.cursor)
			if real >= 0 && real < len(q.sched.Jobs) {
				job := &q.sched.Jobs[real]
				if job.PendingConflict() >= 0 {
					add("Enter", "Resolve", "处理同名", true)
				} else {
					add("r", "Retry", "重试", false)
				}
				if q.hasRetryable() {
					add("R", "Retry All", "全部重试", true)
				}
				add("x", "Cancel", "取消", false)
				add("Backspace", "Delete", "删除", true)
				if q.completedCount() > 0 {
					add("c", "Clear Done", "清空已完成", true)
				}
			}
		}
		add("Esc", "Back", "返回", true)
		add("?", "Help", "帮助", false)
	}
	return renderShortcuts(items, width, m.theme)
}

func renderShortcuts(items []shortcut, width int, th theme) string {
	const sep = "   "
	formatFull := func(list []shortcut) (string, int) {
		var b strings.Builder
		total := 0
		for i, item := range list {
			if i > 0 {
				b.WriteString(sep)
				total += len(sep)
			}
			b.WriteString(item.key)
			b.WriteByte(' ')
			b.WriteString(th.mutedText(item.desc))
			total += ansi.StringWidth(item.key) + 1 + ansi.StringWidth(item.desc)
		}
		return b.String(), total
	}
	if out, w := formatFull(items); w <= width {
		return out
	}
	var core []shortcut
	for _, item := range items {
		if item.essential {
			core = append(core, item)
		}
	}
	if out, w := formatFull(core); w <= width {
		return out
	}
	keys := make([]string, 0, len(core))
	for _, item := range core {
		keys = append(keys, item.key)
	}
	return ansi.Truncate(strings.Join(keys, " "), width, "")
}

func (m *Model) selectableTracks() []site.Track {
	switch m.page {
	case albumTracks:
		return m.album.Tracks
	case tracks:
		return m.tracks
	default:
		return nil
	}
}

func (m *Model) selectedTrackCount() int {
	n := 0
	for i, t := range m.selectableTracks() {
		if m.selected[i] && t.Available() {
			n++
		}
	}
	return n
}

func (m *Model) availableTrackCount() int {
	n := 0
	for _, t := range m.selectableTracks() {
		if t.Available() {
			n++
		}
	}
	return n
}

func formatSummary(options []site.Format) string {
	if len(options) == 0 {
		return ""
	}
	labels := make([]string, 0, len(options))
	for _, f := range options {
		if label := strings.TrimSpace(safe(f.Label)); label != "" {
			labels = append(labels, label)
		}
	}
	return strings.Join(labels, " · ")
}

func progressLine(bytes, total int64) string {
	const mib = 1 << 20
	if total <= 0 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/mib)
	}
	fraction := min(1, float64(bytes)/float64(total))
	return fmt.Sprintf("%.0f%%  %.1f / %.1f MiB", 100*fraction, float64(bytes)/mib, float64(total)/mib)
}
