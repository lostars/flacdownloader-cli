package download

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"flacdownloader/internal/site"
)

func component(name, fallback string, limit int) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r) {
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

func targetName(task Task, name string, format string) string {
	if len(format) == 0 {
		format = task.Format.Extension()
	}
	if task.Album == nil {
		if old := filepath.Ext(name); strings.EqualFold(old, ".flac") || strings.EqualFold(old, ".mp3") {
			name = strings.TrimSuffix(name, old)
		}
		if strings.Trim(name, ". ") == "" {
			name = task.Track.Title
		}
		return component(name, "Track", 150) + format
	}
	t := task.Track
	title := t.Title
	if t.Version != "" && !strings.HasSuffix(title, "("+t.Version+")") {
		title += " (" + t.Version + ")"
	}
	artist := t.Artist
	if artist == "" {
		artist = task.Album.Artist
	}
	if artist != "" {
		title = artist + " - " + title
	}
	prefix := fmt.Sprintf("%02d. ", t.TrackNumber)
	if t.DiscTotal > 1 {
		prefix = fmt.Sprintf("%d-%02d. ", max(1, t.DiscNumber), t.TrackNumber)
	}
	return filepath.Join(component(task.Album.Artist+" - "+task.Album.Title, "Album", 150),
		component(prefix+title, "Track", 150)+format)
}

func mediaExtension(name string, format site.Format) string {
	if ext := strings.ToLower(filepath.Ext(name)); ext == ".flac" || ext == ".mp3" {
		return ext
	}
	return format.Extension()
}
