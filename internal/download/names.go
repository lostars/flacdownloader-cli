package download

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"flacdownloader/internal/config"
	"flacdownloader/internal/site"
)

func component(name, fallback string, limit int) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(name, "_"))
	name = strings.Join(strings.Fields(name), " ")
	name = strings.TrimRight(name, " .")
	if name == "" {
		name = fallback
	}
	base, _, _ := strings.Cut(name, ".")
	stem := strings.ToUpper(strings.TrimSpace(base))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		name = "_" + name
	default:
		if len(stem) > 3 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) &&
			strings.Contains("1 2 3 4 5 6 7 8 9 ¹ ² ³", stem[3:]) && !strings.ContainsAny(stem[3:], " ") {
			name = "_" + name
		}
	}
	// Keep each name portable to both 255-byte and 255-UTF-16-unit filesystems.
	var bytes, units int
	for index, r := range name {
		bytes += utf8.RuneLen(r)
		units++
		if r > 0xffff {
			units++
		}
		if bytes > 240 || units > limit {
			name = name[:index]
			break
		}
	}
	if name = strings.TrimRightFunc(name, func(r rune) bool { return r == '.' || unicode.IsSpace(r) }); name == "" {
		return fallback
	}
	return name
}

type templateVars struct {
	artist string
	title  string
	track  string
	album  string
	year   string
}

func extractYear(values ...string) string {
	for _, raw := range values {
		s := strings.TrimSpace(raw)
		if len(s) >= 4 && s[0] >= '0' && s[0] <= '9' && s[1] >= '0' && s[1] <= '9' &&
			s[2] >= '0' && s[2] <= '9' && s[3] >= '0' && s[3] <= '9' {
			return s[:4]
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func formatTrackNumber(task Task) string {
	t := task.Track
	if t.TrackNumber <= 0 {
		return ""
	}
	discTotal := t.DiscTotal
	if task.Album != nil && task.Album.DiscCount > discTotal {
		discTotal = task.Album.DiscCount
	}
	if discTotal > 1 {
		return fmt.Sprintf("%d-%02d", max(1, t.DiscNumber), t.TrackNumber)
	}
	return fmt.Sprintf("%02d", t.TrackNumber)
}

func formatTrackTitle(t site.Track, serverName string) string {
	title := strings.TrimSpace(t.Title)
	if title != "" {
		if ver := strings.TrimSpace(t.Version); ver != "" && !strings.HasSuffix(title, "("+ver+")") {
			title += " (" + ver + ")"
		}
		return title
	}
	if ext := filepath.Ext(serverName); strings.EqualFold(ext, ".flac") || strings.EqualFold(ext, ".mp3") {
		serverName = strings.TrimSuffix(serverName, ext)
	}
	return strings.Trim(serverName, ". ")
}

type tmplToken struct {
	isVar bool
	text  string
}

var templateVarNames = []string{"%artist", "%title", "%track", "%album", "%year"}

func tokenizeTemplate(tmpl string) []tmplToken {
	var tokens []tmplToken
	var lit strings.Builder
	flushLit := func() {
		if lit.Len() > 0 {
			tokens = append(tokens, tmplToken{isVar: false, text: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(tmpl); {
		matched := ""
		if tmpl[i] == '%' {
			for _, name := range templateVarNames {
				if strings.HasPrefix(tmpl[i:], name) {
					matched = name
					break
				}
			}
		}
		if matched != "" {
			flushLit()
			tokens = append(tokens, tmplToken{isVar: true, text: matched})
			i += len(matched)
			continue
		}
		lit.WriteByte(tmpl[i])
		i++
	}
	flushLit()
	return tokens
}

func isSeparatorLiteral(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '-', '_', '.', ',', ':', '·', '—', '–', '|', '+':
			continue
		default:
			return false
		}
	}
	return true
}

func isEmptyBracketPair(left, right string) (string, string, bool) {
	lTrim := strings.TrimRightFunc(left, unicode.IsSpace)
	rTrim := strings.TrimLeftFunc(right, unicode.IsSpace)
	pairs := [][2]string{{"(", ")"}, {"[", "]"}, {"{", "}"}, {"（", "）"}, {"【", "】"}}
	for _, p := range pairs {
		if strings.HasSuffix(lTrim, p[0]) && strings.HasPrefix(rTrim, p[1]) {
			return strings.TrimSuffix(lTrim, p[0]), strings.TrimPrefix(rTrim, p[1]), true
		}
	}
	return left, right, false
}

// renderTemplateSegment substitutes template variables and cleans up separators
// adjacent to missing/empty fields so names like "taylor swift-2014-.mp3" never occur.
func renderTemplateSegment(tmpl string, vars templateVars) string {
	rawTokens := tokenizeTemplate(tmpl)
	type resolved struct {
		isVar bool
		value string
	}
	parts := make([]resolved, 0, len(rawTokens))
	lookup := func(name string) string {
		switch name {
		case "%artist":
			return vars.artist
		case "%title":
			return vars.title
		case "%track":
			return vars.track
		case "%album":
			return vars.album
		case "%year":
			return vars.year
		default:
			return ""
		}
	}
	for _, tok := range rawTokens {
		if tok.isVar {
			parts = append(parts, resolved{isVar: true, value: strings.TrimSpace(lookup(tok.text))})
		} else {
			parts = append(parts, resolved{isVar: false, value: tok.text})
		}
	}

	// Remove empty bracketed groups like " (%year)" when %year is empty.
	for i := 0; i < len(parts); i++ {
		if !parts[i].isVar || parts[i].value != "" {
			continue
		}
		if i > 0 && i+1 < len(parts) && !parts[i-1].isVar && !parts[i+1].isVar {
			if newL, newR, ok := isEmptyBracketPair(parts[i-1].value, parts[i+1].value); ok {
				parts[i-1].value = newL
				parts[i+1].value = newR
			}
		}
	}

	// Collapse empty variables along with dangling separator literals.
	changed := true
	for changed {
		changed = false
		for i := 0; i < len(parts); i++ {
			if !parts[i].isVar || parts[i].value != "" {
				continue
			}
			hasPrev := i > 0
			hasNext := i+1 < len(parts)
			prevSep := hasPrev && !parts[i-1].isVar && isSeparatorLiteral(parts[i-1].value)
			nextSep := hasNext && !parts[i+1].isVar && isSeparatorLiteral(parts[i+1].value)

			switch {
			case !hasPrev && nextSep:
				// Leading empty var + separator -> drop both.
				parts = append(parts[:i], parts[i+2:]...)
			case !hasNext && prevSep:
				// Trailing separator + empty var -> drop both.
				parts = append(parts[:i-1], parts[i+1:]...)
			case prevSep && nextSep:
				// Middle empty var between two separators -> keep first separator only.
				parts = append(parts[:i], parts[i+2:]...)
			default:
				// Drop the empty var itself.
				parts = append(parts[:i], parts[i+1:]...)
			}
			changed = true
			break
		}
	}

	// Trim any remaining leading/trailing pure separator literals if variables
	// were removed from ends.
	for len(parts) > 0 && !parts[0].isVar && isSeparatorLiteral(parts[0].value) {
		parts = parts[1:]
	}
	for len(parts) > 0 && !parts[len(parts)-1].isVar && isSeparatorLiteral(parts[len(parts)-1].value) {
		parts = parts[:len(parts)-1]
	}

	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.value)
	}
	return strings.TrimSpace(b.String())
}

func targetName(task Task, name string, format string) string {
	return targetNameWithTemplates(task, name, format, "", "")
}

func targetNameWithTemplates(task Task, name, format, trackTmpl, albumTmpl string) string {
	if len(format) == 0 {
		format = task.Format.Extension()
	}
	t := task.Track
	if task.Album == nil {
		tmpl := strings.TrimSpace(trackTmpl)
		if tmpl == "" {
			if old := filepath.Ext(name); strings.EqualFold(old, ".flac") || strings.EqualFold(old, ".mp3") {
				name = strings.TrimSuffix(name, old)
			}
			if strings.Trim(name, ". ") == "" {
				name = t.Title
			}
			return component(name, "Track", 150) + format
		}
		vars := templateVars{
			artist: firstNonEmpty(t.Artist, t.AlbumArtist),
			title:  formatTrackTitle(t, name),
			track:  formatTrackNumber(task),
			album:  strings.TrimSpace(t.Album),
			year:   extractYear(t.Date, t.ReleaseDate),
		}
		rendered := renderTemplateSegment(tmpl, vars)
		if rendered == "" {
			rendered = formatTrackTitle(t, name)
		}
		return component(rendered, "Track", 150) + format
	}

	tmpl := strings.TrimSpace(albumTmpl)
	if tmpl == "" {
		tmpl = config.DefaultAlbumTemplate
	}
	albumYear := extractYear(string(task.Album.Year), task.Album.Date, t.Date, t.ReleaseDate)
	dirVars := templateVars{
		artist: firstNonEmpty(task.Album.Artist, t.AlbumArtist, t.Artist),
		album:  firstNonEmpty(task.Album.Title, t.Album),
		year:   albumYear,
	}
	fileVars := templateVars{
		artist: firstNonEmpty(t.Artist, task.Album.Artist, t.AlbumArtist),
		title:  formatTrackTitle(t, name),
		track:  formatTrackNumber(task),
		album:  firstNonEmpty(task.Album.Title, t.Album),
		year:   albumYear,
	}
	segments := strings.Split(tmpl, "/")
	var dirParts []string
	for _, seg := range segments[:len(segments)-1] {
		rendered := renderTemplateSegment(seg, dirVars)
		if rendered == "" {
			continue
		}
		dirParts = append(dirParts, component(rendered, "Album", 150))
	}
	if len(segments) > 1 && len(dirParts) == 0 {
		dirParts = append(dirParts, "Album")
	}
	fileRendered := renderTemplateSegment(segments[len(segments)-1], fileVars)
	fileName := component(fileRendered, "Track", 150) + format
	if len(dirParts) == 0 {
		return fileName
	}
	return filepath.Join(append(dirParts, fileName)...)
}

func mediaExtension(name string, format site.Format) string {
	if ext := strings.ToLower(filepath.Ext(name)); ext == ".flac" || ext == ".mp3" {
		return ext
	}
	return format.Extension()
}
