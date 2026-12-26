package ui

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

func (m *Model) insert(value string) {
	m.insertInto(&m.input, value)
}

func (m *Model) insertInto(input *textInput, value string) {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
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

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func wordBackward(runes []rune, at int) int {
	at = min(max(0, at), len(runes))
	for at > 0 && !isWordRune(runes[at-1]) {
		at--
	}
	for at > 0 && isWordRune(runes[at-1]) {
		at--
	}
	return at
}

func wordForward(runes []rune, at int) int {
	at = min(max(0, at), len(runes))
	for at < len(runes) && !isWordRune(runes[at]) {
		at++
	}
	for at < len(runes) && isWordRune(runes[at]) {
		at++
	}
	return at
}

func (m *Model) editInput(input *textInput, key tea.KeyPressMsg) bool {
	switch key.String() {
	case "left":
		input.at = max(0, input.at-1)
	case "right":
		input.at = min(len(input.value), input.at+1)
	case "alt+b", "alt+left", "ctrl+left":
		input.at = wordBackward(input.value, input.at)
	case "alt+f", "alt+right", "ctrl+right":
		input.at = wordForward(input.value, input.at)
	case "home", "ctrl+a":
		input.at = 0
	case "end", "ctrl+e":
		input.at = len(input.value)
	case "ctrl+u":
		clear(input.value)
		*input = textInput{}
	case "ctrl+k":
		if input.at < len(input.value) {
			clear(input.value[input.at:])
			input.value = input.value[:input.at]
		}
	case "ctrl+w", "alt+backspace":
		if input.at > 0 {
			prev := wordBackward(input.value, input.at)
			input.value = slices.Delete(input.value, prev, input.at)
			input.at = prev
		}
	case "backspace":
		if input.at > 0 {
			input.value = slices.Delete(input.value, input.at-1, input.at)
			input.at--
		}
	case "delete", "ctrl+d":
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

func (m *Model) recordSearchHistory(q string) tea.Cmd {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil
	}
	filtered := make([]string, 0, min(len(m.searchHistory)+1, config.MaxSearchHistory))
	filtered = append(filtered, q)
	for _, item := range m.searchHistory {
		if item == q {
			continue
		}
		if len(filtered) >= config.MaxSearchHistory {
			break
		}
		filtered = append(filtered, item)
	}
	m.searchHistory = filtered
	m.resetHistoryBrowse()
	return m.persistState()
}

func (m *Model) historyCandidates() ([]int, bool) {
	n := len(m.searchHistory)
	if n == 0 {
		return nil, false
	}
	draft := m.input.value
	if m.historyPos > 0 {
		draft = m.historyDraft
	}
	prefix := strings.ToLower(strings.TrimSpace(string(draft)))
	if prefix != "" {
		matches := make([]int, 0, n)
		for i, item := range m.searchHistory {
			if strings.HasPrefix(strings.ToLower(item), prefix) {
				matches = append(matches, i)
			}
		}
		// Only narrow the list when the prefix actually matches entries and is not just
		// an exact prefill of the newest history entry (which should still allow browsing all).
		exactTopOnly := len(matches) == 1 && matches[0] == 0 && strings.EqualFold(m.searchHistory[0], prefix)
		if len(matches) > 0 && !exactTopOnly {
			return matches, true
		}
	}
	all := make([]int, n)
	for i := range n {
		all[i] = i
	}
	return all, false
}

func (m *Model) historyDown() {
	candidates, filtered := m.historyCandidates()
	if len(candidates) == 0 {
		return
	}
	if m.historyPos == 0 {
		m.historyDraft = slices.Clone(m.input.value)
		if !filtered && len(candidates) > 1 && strings.TrimSpace(string(m.input.value)) == m.searchHistory[candidates[0]] {
			m.historyPos = candidates[1] + 1
		} else {
			m.historyPos = candidates[0] + 1
		}
	} else {
		slot := slices.Index(candidates, m.historyPos-1)
		if slot >= 0 && slot+1 < len(candidates) {
			m.historyPos = candidates[slot+1] + 1
		} else {
			draft := slices.Clone(m.historyDraft)
			m.input = textInput{value: draft, at: len(draft)}
			m.resetHistoryBrowse()
			return
		}
	}
	runes := []rune(m.searchHistory[m.historyPos-1])
	m.input = textInput{value: runes, at: len(runes)}
}

func (m *Model) historyUp() {
	candidates, _ := m.historyCandidates()
	if len(candidates) == 0 {
		return
	}
	if m.historyPos == 0 {
		m.historyDraft = slices.Clone(m.input.value)
		m.historyPos = candidates[len(candidates)-1] + 1
	} else {
		slot := slices.Index(candidates, m.historyPos-1)
		if slot > 0 {
			m.historyPos = candidates[slot-1] + 1
		} else {
			draft := slices.Clone(m.historyDraft)
			m.input = textInput{value: draft, at: len(draft)}
			m.resetHistoryBrowse()
			return
		}
	}
	runes := []rune(m.searchHistory[m.historyPos-1])
	m.input = textInput{value: runes, at: len(runes)}
}

func (m *Model) deleteSelectedHistory() tea.Cmd {
	idx := m.historyPos - 1
	if idx < 0 || idx >= len(m.searchHistory) {
		return nil
	}
	candidates, _ := m.historyCandidates()
	slot := slices.Index(candidates, idx)
	m.searchHistory = slices.Delete(m.searchHistory, idx, idx+1)
	nextCandidates, _ := m.historyCandidates()
	if len(nextCandidates) == 0 {
		draft := slices.Clone(m.historyDraft)
		m.input = textInput{value: draft, at: len(draft)}
		m.resetHistoryBrowse()
	} else {
		if slot < 0 {
			slot = 0
		}
		if slot >= len(nextCandidates) {
			slot = len(nextCandidates) - 1
		}
		m.historyPos = nextCandidates[slot] + 1
		runes := []rune(m.searchHistory[m.historyPos-1])
		m.input = textInput{value: runes, at: len(runes)}
	}
	m.showToast(i18n.T("Removed from search history", "已删除该条搜索历史"))
	return m.persistState()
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
	case "ctrl+d":
		if m.historyPos > 0 {
			return m.deleteSelectedHistory()
		}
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
		if n <= 0 {
			m.queue.cursor = 0
		} else if m.queue.cursor >= n {
			m.queue.cursor = n - 1
		}
		return
	}
	n := m.visibleCount(p)
	if n <= 0 {
		m.cursor = 0
	} else if m.cursor >= n {
		m.cursor = n - 1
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

type filterCache struct {
	valid   bool
	page    page
	query   string
	rev     int
	count   int
	lang    i18n.Lang
	indices []int
}

func (m *Model) pageRev(p page) int {
	if p == queuePage {
		return m.queue.rev
	}
	return m.catalogRev
}

func (m *Model) rawCount(p page) int {
	switch p {
	case tracks:
		return len(m.tracks)
	case albums:
		return len(m.albums)
	case albumTracks:
		return len(m.album.Tracks)
	case queuePage:
		return len(m.queue.sched.Jobs)
	default:
		return 0
	}
}

func (m *Model) computeVisibleIndices(p page, q string) []int {
	out := make([]int, 0)
	switch p {
	case tracks:
		for i, t := range m.tracks {
			if matchesFilter(q, t.Title, t.Artist, t.Album, t.Source.String()) {
				out = append(out, i)
			}
		}
	case albums:
		for i, a := range m.albums {
			if matchesFilter(q, a.Title, a.Artist, string(a.Year), a.Date) {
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
		for i, j := range m.queue.sched.Jobs {
			if matchesFilter(q, jobDisplayName(j), jobDisplayArtist(j), jobDisplaySource(j), jobDisplayQuality(j), j.Title, jobLabel(j)) {
				out = append(out, i)
			}
		}
	}
	return out
}

func (m *Model) syncFilterCache() {
	q := m.filterQuery
	if q == "" {
		m.filterCache = filterCache{}
		return
	}
	p := m.displayPage()
	rev := m.pageRev(p)
	count := m.rawCount(p)
	lang := i18n.Current()
	c := &m.filterCache
	if c.valid && c.page == p && c.query == q && c.rev == rev && c.count == count && c.lang == lang {
		return
	}
	*c = filterCache{
		valid:   true,
		page:    p,
		query:   q,
		rev:     rev,
		count:   count,
		lang:    lang,
		indices: m.computeVisibleIndices(p, q),
	}
}

func (m *Model) visibleIndices(p page) []int {
	q := m.filterQuery
	if q == "" {
		return nil
	}
	c := &m.filterCache
	if c.valid && c.page == p && c.query == q && c.rev == m.pageRev(p) && c.count == m.rawCount(p) && c.lang == i18n.Current() {
		return c.indices
	}
	return m.computeVisibleIndices(p, q)
}

func (m *Model) visibleCount(p page) int {
	if indices := m.visibleIndices(p); indices != nil {
		return len(indices)
	}
	return m.rawCount(p)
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
	}
	m.visualMode = false
	m.visualBase = nil
	m.catalogRev++
}

func (m *Model) applyVisualRange() {
	if !m.visualMode {
		return
	}
	list := m.selectableTracks()
	if len(list) == 0 {
		return
	}
	next := make(map[int]bool, len(m.visualBase)+4)
	for k, v := range m.visualBase {
		if v {
			next[k] = true
		}
	}
	lo, hi := min(m.visualAnchor, m.cursor), max(m.visualAnchor, m.cursor)
	indices := m.visibleIndices(m.page)
	total := len(list)
	for pos := lo; pos <= hi; pos++ {
		if pos < 0 {
			continue
		}
		real := pos
		if indices != nil {
			if pos >= len(indices) {
				continue
			}
			real = indices[pos]
		} else if pos >= total {
			continue
		}
		if m.visualValue {
			if list[real].Available() {
				next[real] = true
			}
		} else {
			delete(next, real)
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
	m.navStack = nil
	m.resetHistoryBrowse()
	m.status, m.note = "", ""

	m.queryReturnPage = fromPage
	m.queryReturnCursor = fromCursor
	m.queryReturnQueue = fromQueue
	m.queryReturnSnap = nil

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
		saveCmd := m.recordSearchHistory(value)
		m.queryPick = false
		m.topMode = false
		m.navStack = nil
		m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
		m.queryReturnSnap = nil
		m.queryText, m.offset, m.more, m.resultPageIdx = value, 0, false, 0
		m.trackPages, m.albumPages = nil, nil
		m.tracks, m.albums = nil, nil
		m.catalogRev++
		return tea.Batch(saveCmd, m.search(false))
	}
	return nil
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
	wasPendingG := m.pendingG
	if k != "g" && !m.queue.open {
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
		m.queue.actionConfirm = queueActionNone
		return nil
	case "esc":
		if m.queue.open {
			switch {
			case m.queue.actionConfirm != queueActionNone:
				m.queue.actionConfirm = queueActionNone
			case m.queue.confirming:
				m.queue.confirming = false
			case m.filterQuery != "":
				m.clearFilter()
			default:
				m.queue.open = false
			}
			return nil
		}
		if m.formatOpen {
			m.closeFormatModal()
			return nil
		}
		if m.queryPick {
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
		if m.page == tracks && m.selectedTrackCount() > 0 {
			clear(m.selected)
			m.catalogRev++
			return m.showToast(i18n.T("Cleared selection", "已清空选择"))
		}
		if m.loading {
			m.cancelLoad()
			return nil
		}
		return m.back()
	case "ctrl+r":
		if !m.queue.confirming && m.queue.actionConfirm == queueActionNone {
			return m.reloadConfig()
		}
		return nil
	}
	if m.formatOpen && !m.queue.open {
		return m.formatKey(key)
	}
	if m.queryPick && !m.queue.open && m.page != query {
		return m.sourcePickKey(key)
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
		if !m.queue.confirming && m.queue.actionConfirm == queueActionNone {
			return m.openGlobalSearch()
		}
	}
	if m.queue.open {
		return m.queueKey(key)
	}
	if m.page == detailPage {
		if wasPendingG {
			switch k {
			case "b":
				return m.searchRelatedAlbum()
			case "a":
				return m.searchRelatedArtist()
			case "h":
				return m.goHome()
			}
		}
		switch k {
		case "g":
			m.pendingG = true
		case "i":
			return m.back()
		case "y":
			return m.yankActive()
		}
		return nil
	}
	if wasPendingG && !m.visualMode {
		switch k {
		case "b":
			return m.searchRelatedAlbum()
		case "a":
			return m.searchRelatedArtist()
		case "h":
			return m.goHome()
		}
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
			return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", m.selectedTrackCount(), m.availableTrackCount()))
		}
		return m.enter()
	case "shift+enter", "d":
		if m.visualMode {
			m.exitVisual(true)
			return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", m.selectedTrackCount(), m.availableTrackCount()))
		}
		return m.quickDownload(k == "shift+enter")
	case "ctrl+s", "S":
		if (m.page == tracks || m.page == albums) && !m.visualMode {
			m.queryPick = true
			if m.topMode {
				m.queryPickCursor = len(searchTargets)
			} else {
				m.queryPickCursor = m.currentSearchTargetIndex()
			}
			return nil
		}
	case "/":
		if m.canFilter(m.page) && !m.visualMode {
			m.filterActive = true
			runes := []rune(m.filterQuery)
			m.filterInput = textInput{value: runes, at: len(runes)}
		}
	case "y":
		if !m.visualMode {
			return m.yankActive()
		}
	case "i":
		if m.canOpenDetail() {
			m.detailBack = m.page
			m.page = detailPage
			return m.syncActiveCover(false)
		}
	case "left", "h", "[":
		if m.page == tracks && m.topMode {
			return m.switchTopTab(m.topTabIdx - 1)
		}
		if (m.page == tracks || m.page == albums) && !m.topMode {
			return m.prevPage()
		}
	case "right", "l", "]":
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
		if list := m.selectableTracks(); len(list) > 0 {
			if m.visualMode {
				m.exitVisual(true)
				return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", m.selectedTrackCount(), m.availableTrackCount()))
			}
			if real := m.realIndex(m.page, m.cursor); real >= 0 && real < len(list) {
				if !list[real].Available() {
					if m.cursor+1 < count {
						m.cursor++
					}
					return m.showToast(i18n.T("This track is unavailable in the current region", "此曲在当前地区不可用"))
				}
				if m.selected == nil {
					m.selected = make(map[int]bool)
				}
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
		if list := m.selectableTracks(); len(list) > 0 {
			if m.visualMode {
				m.exitVisual(true)
				return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", m.selectedTrackCount(), m.availableTrackCount()))
			}
			if real := m.realIndex(m.page, m.cursor); real >= 0 && real < len(list) {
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
		if list := m.selectableTracks(); len(list) > 0 && !m.visualMode {
			vis := m.visibleIndices(m.page)
			total := len(list)
			if vis != nil {
				total = len(vis)
			}
			availVisible := 0
			allSelected := true
			for pos := range total {
				idx := pos
				if vis != nil {
					idx = vis[pos]
				}
				if !list[idx].Available() {
					continue
				}
				availVisible++
				if !m.selected[idx] {
					allSelected = false
				}
			}
			if availVisible == 0 {
				return m.showToast(i18n.T("No available tracks to select", "当前没有可选的可用曲目"))
			}
			if m.selected == nil {
				m.selected = make(map[int]bool, availVisible)
			}
			for pos := range total {
				idx := pos
				if vis != nil {
					idx = vis[pos]
				}
				if !list[idx].Available() {
					delete(m.selected, idx)
					continue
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
			return m.showToast(i18n.Tf("Selected %d/%d", "已选 %d/%d 首", m.selectedTrackCount(), m.availableTrackCount()))
		}
	case "u":
		if len(m.selectableTracks()) > 0 && !m.visualMode {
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
		if m.selectedTrackCount() > 0 {
			return m.selectMarkedTracks(false)
		}
		if real := m.realIndex(tracks, m.cursor); real >= 0 {
			t := m.tracks[real]
			return m.selectTrack(t, m.topMode, false)
		}
	case albums:
		if real := m.realIndex(albums, m.cursor); real >= 0 {
			item := m.albums[real]
			source := item.Source
			if source == "" {
				source = m.source
			}
			id := item.ID
			snap := m.captureNavSnapshot()
			m.clearFilter()
			return m.load(func(ctx context.Context) loaded {
				album, opts, err := m.fetchAlbum(ctx, source, id)
				return loaded{dest: albumTracks, album: album, formats: opts, err: err, navPrev: &snap}
			})
		}
	case albumTracks:
		return m.selectAlbumTracks(false)
	}
	return nil
}

func (m *Model) quickDownload(fallbackEnter bool) tea.Cmd {
	if strings.TrimSpace(m.cfg.PreferPolicy) == "" {
		if fallbackEnter {
			return m.enter()
		}
		if m.page == tracks || m.page == albums || m.page == albumTracks {
			return m.showToast(i18n.T("prefer_policy is not configured; press Enter to choose quality", "未配置 prefer_policy，请按 Enter 选择音质"))
		}
		return nil
	}
	switch m.page {
	case tracks:
		if m.selectedTrackCount() > 0 {
			return m.selectMarkedTracks(true)
		}
		if real := m.realIndex(tracks, m.cursor); real >= 0 {
			return m.selectTrack(m.tracks[real], m.topMode, true)
		}
	case albums:
		if real := m.realIndex(albums, m.cursor); real >= 0 {
			item := m.albums[real]
			source := item.Source
			if source == "" {
				source = m.source
			}
			id := item.ID
			return m.load(func(ctx context.Context) loaded {
				album, opts, err := m.fetchAlbum(ctx, source, id)
				if err == nil && len(opts) == 0 {
					opts = album.Formats()
				}
				return loaded{enqueueAlbum: true, album: album, formats: opts, err: err}
			})
		}
	case albumTracks:
		return m.selectAlbumTracks(true)
	}
	return nil
}

func (m *Model) selectMarkedTracks(autoPrefer bool) tea.Cmd {
	candidates := make([]site.Track, 0, len(m.selected))
	for i, t := range m.tracks {
		if m.selected[i] && t.Available() {
			candidates = append(candidates, t)
		}
	}
	if len(candidates) == 0 {
		m.candidates = nil
		m.status = i18n.T("Please select at least one track", "请至少选择一首曲目")
		return nil
	}
	if len(candidates) == 1 {
		return m.selectTrack(candidates[0], m.topMode, autoPrefer)
	}
	if autoPrefer {
		return m.batchResolveAndEnqueue(candidates, m.cfg.PreferPolicy, m.topMode)
	}
	m.openBatchFormatModal(candidates)
	return nil
}

func (m *Model) selectAlbumTracks(autoPrefer bool) tea.Cmd {
	if m.availableTrackCount() == 0 {
		m.candidates = nil
		m.status = i18n.T("All tracks in this album are unavailable in the current region", "该专辑所有曲目在当前地区均不可用")
		return nil
	}
	candidates := make([]site.Track, 0, len(m.selected))
	for i, t := range m.album.Tracks {
		if m.selected[i] && t.Available() {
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
			if autoPrefer {
				return m.enqueueWithPreferPolicy(candidates, m.albumFormats, true)
			}
			m.openFormatModal(candidates, m.albumFormats, true)
			return nil
		}
		batch := append([]site.Track(nil), candidates...)
		return m.load(func(ctx context.Context) loaded {
			options, err := m.client.Formats(ctx, sample)
			return loaded{
				openFormats: true,
				autoPrefer:  autoPrefer,
				fromAlbum:   true,
				formats:     options,
				tracks:      batch,
				err:         err,
			}
		})
	}
	opts := m.albumOptions()
	if autoPrefer {
		return m.enqueueWithPreferPolicy(candidates, opts, true)
	}
	m.openFormatModal(candidates, opts, true)
	return nil
}

func (m *Model) enqueueWithPreferPolicy(candidates []site.Track, options []site.Format, fromAlbum bool) tea.Cmd {
	if len(candidates) == 0 {
		return nil
	}
	format, ok := site.SelectFormat(options, m.cfg.PreferPolicy)
	if !ok {
		m.status = i18n.T("No downloadable format available", "没有可下载的音质格式")
		return nil
	}
	return m.enqueueCandidates(candidates, format, fromAlbum)
}

func (m *Model) enqueueCandidates(candidates []site.Track, format site.Format, fromAlbum bool) tea.Cmd {
	name := trackTitle(candidates[0])
	var album *site.Album
	if fromAlbum {
		current := m.album
		album = &current
		name = albumTitle(current)
	} else if m.page == tracks && len(m.selected) > 0 {
		clear(m.selected)
		m.catalogRev++
	}
	tasks := make([]download.Task, 0, len(candidates))
	for _, track := range candidates {
		tasks = append(tasks, download.Task{Track: track, Format: format, Album: album})
	}
	return m.enqueue(tasks, name)
}

func (m *Model) openFormatModal(candidates []site.Track, options []site.Format, fromAlbum bool) {
	m.candidates = candidates
	m.formats = options
	m.formatFromAlbum = fromAlbum
	m.formatBatchPolicy = false
	m.formatCursor = 0
	m.formatScrollOff = 0
	m.formatOpen = true
	m.status = ""
}

func (m *Model) openBatchFormatModal(candidates []site.Track) {
	m.candidates = candidates
	m.formats = batchPolicyFormats()
	m.formatFromAlbum = false
	m.formatBatchPolicy = true
	m.formatCursor = 0
	m.formatScrollOff = 0
	m.formatOpen = true
	m.status = ""
}

func (m *Model) closeFormatModal() {
	m.formatOpen = false
	m.formatFromAlbum = false
	m.formatBatchPolicy = false
	m.formatCursor = 0
	m.formatScrollOff = 0
}

func (m *Model) sourcePickKey(key tea.KeyPressMsg) tea.Cmd {
	k := key.String()
	maxIdx := len(searchTargets)
	switch k {
	case "?":
		m.helpOpen = true
	case "q":
		return m.requestQuit()
	case "ctrl+s", "S":
		m.queryPick = false
	case "up", "k":
		m.queryPickCursor = max(0, m.queryPickCursor-1)
	case "down", "j":
		m.queryPickCursor = min(maxIdx, m.queryPickCursor+1)
	case "home", "g":
		m.queryPickCursor = 0
	case "end", "G":
		m.queryPickCursor = maxIdx
	case "1", "2", "3", "4", "5":
		return m.switchSourceAndSearch(int(k[0] - '1'))
	case "6":
		return m.openTopCharts()
	case "enter":
		if m.queryPickCursor == len(searchTargets) {
			return m.openTopCharts()
		}
		return m.switchSourceAndSearch(m.queryPickCursor)
	}
	return nil
}

func (m *Model) switchSourceAndSearch(idx int) tea.Cmd {
	if idx < 0 || idx >= len(searchTargets) {
		return nil
	}
	wasTop := m.topMode
	snap := m.captureNavSnapshot()
	t := searchTargets[idx]
	if !wasTop && m.queryText != "" && !strings.Contains(m.queryText, "://") {
		m.queryPick = false
		m.note, m.status = "", ""
		return m.searchTargetWithNav(t.source, t.albumMode, m.queryText, &snap)
	}
	// From Top Charts or without a keyword, open search page ready on the chosen source
	// while remembering the previous list snapshot so Esc returns there cleanly.
	statusCmd := m.applySearchTarget(idx)
	m.navStack = nil
	m.page = query
	m.input = textInput{}
	m.resetHistoryBrowse()
	m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
	if snap.page == tracks || snap.page == albums || snap.page == albumTracks {
		m.queryReturnSnap = &snap
	} else {
		m.queryReturnSnap = nil
	}
	return statusCmd
}

func albumShareURL(album site.Album, fallbackSource site.Source) string {
	id := strings.TrimSpace(string(album.ID))
	if id == "" {
		return ""
	}
	src := album.Source
	if src == "" {
		src = fallbackSource
	}
	switch src {
	case site.Qobuz:
		return "https://open.qobuz.com/album/" + url.PathEscape(id)
	case site.Tidal:
		return "https://tidal.com/browse/album/" + url.PathEscape(id)
	case site.Deezer:
		return "https://www.deezer.com/album/" + url.PathEscape(id)
	default:
		return ""
	}
}

func (m *Model) yankTarget() (value, toast string, ok bool) {
	if m.queue.open {
		real := m.realIndex(queuePage, m.queue.cursor)
		if real < 0 || real >= len(m.queue.sched.Jobs) {
			return "", "", false
		}
		p := strings.TrimSpace(m.queue.sched.Jobs[real].Last.Path)
		if p == "" {
			return "", i18n.T("No saved file path yet", "该任务尚无已保存路径"), false
		}
		return p, i18n.T("Copied saved path", "已复制保存路径"), true
	}
	target := m.page
	if target == detailPage {
		target = m.detailBack
	}
	var link string
	switch target {
	case tracks:
		if real := m.realIndex(tracks, m.cursor); real >= 0 {
			link = strings.TrimSpace(m.tracks[real].URL)
		}
	case albums:
		if real := m.realIndex(albums, m.cursor); real >= 0 {
			link = albumShareURL(m.albums[real], m.source)
		}
	case albumTracks:
		if real := m.realIndex(albumTracks, m.cursor); real >= 0 {
			link = strings.TrimSpace(m.album.Tracks[real].URL)
		}
		if link == "" {
			link = albumShareURL(m.album, m.source)
		}
	default:
		return "", "", false
	}
	if link == "" {
		return "", i18n.T("No link available to copy", "当前条目无链接可复制"), false
	}
	return link, i18n.T("Copied link", "已复制链接"), true
}

func (m *Model) activeCatalogItem() (source site.Source, albumName, artistName string, fromTrack bool, ok bool) {
	target := m.page
	if target == detailPage {
		target = m.detailBack
	}
	switch target {
	case tracks:
		real := m.realIndex(tracks, m.cursor)
		if real < 0 || real >= len(m.tracks) {
			return "", "", "", false, false
		}
		t := m.tracks[real]
		src := t.Source
		if src == "" {
			src = m.source
		}
		artist := strings.TrimSpace(t.Artist)
		if artist == "" {
			artist = strings.TrimSpace(t.AlbumArtist)
		}
		return src, strings.TrimSpace(t.Album), artist, true, true
	case albums:
		real := m.realIndex(albums, m.cursor)
		if real < 0 || real >= len(m.albums) {
			return "", "", "", false, false
		}
		a := m.albums[real]
		src := a.Source
		if src == "" {
			src = m.source
		}
		return src, strings.TrimSpace(a.Title), strings.TrimSpace(a.Artist), false, true
	case albumTracks:
		src := m.album.Source
		if src == "" {
			src = m.source
		}
		artist := strings.TrimSpace(m.album.Artist)
		if real := m.realIndex(albumTracks, m.cursor); real >= 0 && real < len(m.album.Tracks) {
			if ta := strings.TrimSpace(m.album.Tracks[real].Artist); ta != "" {
				artist = ta
			}
		}
		return src, strings.TrimSpace(m.album.Title), artist, false, true
	default:
		return "", "", "", false, false
	}
}

func (m *Model) launchRelatedSearch(source site.Source, albumMode bool, q string) tea.Cmd {
	snap := m.captureNavSnapshot()
	m.queryPick = false
	m.status = ""
	return m.searchTargetWithNav(source, albumMode, q, &snap)
}

func (m *Model) goHome() tea.Cmd {
	m.cancelLoad()
	m.exitVisual(false)
	m.clearFilter()
	m.closeFormatModal()
	m.queue.open = false
	m.queryPick = false
	m.navStack = nil
	m.selected = nil
	m.topMode = false
	m.page = query
	m.detailBack = query
	m.cursor = 0
	m.scrollOff = 0
	m.input = textInput{}
	m.resetHistoryBrowse()
	m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
	m.queryReturnSnap = nil
	m.status, m.note = "", ""
	return m.syncActiveCover(false)
}

func (m *Model) searchRelatedAlbum() tea.Cmd {
	src, albumName, artistName, fromTrack, ok := m.activeCatalogItem()
	if !ok || !fromTrack {
		return nil
	}
	if src != site.Qobuz && src != site.Tidal {
		label := src.String()
		if label == "" {
			label = i18n.T("Current source", "当前来源")
		}
		return m.showToast(i18n.Tf("%s does not support album search", "%s 暂不支持专辑搜索", label))
	}
	if albumName == "" {
		return m.showToast(i18n.T("This track has no album metadata", "当前曲目缺少所属专辑信息"))
	}
	q := albumName
	if artistName != "" && !strings.Contains(strings.ToLower(albumName), strings.ToLower(artistName)) {
		q = artistName + " " + albumName
	}
	return m.launchRelatedSearch(src, true, q)
}

func (m *Model) searchRelatedArtist() tea.Cmd {
	src, _, artistName, _, ok := m.activeCatalogItem()
	if !ok {
		return nil
	}
	if artistName == "" {
		return m.showToast(i18n.T("This item has no artist metadata", "当前条目缺少艺人信息"))
	}
	if src == "" {
		src = m.source
	}
	if src == "" {
		src = site.Qobuz
	}
	return m.launchRelatedSearch(src, false, artistName)
}

func (m *Model) yankActive() tea.Cmd {
	value, toast, ok := m.yankTarget()
	if toast != "" {
		m.showToast(toast)
	}
	if !ok {
		return nil
	}
	return tea.SetClipboard(value)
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
	candidates := m.candidates
	fromAlbum := m.formatFromAlbum
	batchPolicy := m.formatBatchPolicy
	m.closeFormatModal()
	if batchPolicy {
		return m.batchResolveAndEnqueue(candidates, string(format.ID), m.topMode)
	}
	return m.enqueueCandidates(candidates, format, fromAlbum)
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
		if m.queryReturnSnap != nil {
			snap := *m.queryReturnSnap
			m.restoreNavSnapshot(snap)
			return m.syncActiveCover(false)
		}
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
	case tracks, albums, albumTracks:
		if m.popNavSnapshot() {
			return m.syncActiveCover(false)
		}
		if m.page == albumTracks && len(m.albums) > 0 {
			m.page = albums
			m.cursor = 0
			return m.syncActiveCover(false)
		}
		m.cursor = 0
		m.topMode = false
		m.selected = nil
		m.page = query
		m.queryReturnPage, m.queryReturnCursor, m.queryReturnQueue = query, 0, false
	}
	return nil
}
