package site

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"flacdownloader/internal/i18n"
)

type Source string

const (
	Qobuz  Source = "qobuz"
	Tidal  Source = "tidal"
	Deezer Source = "deezer"
)

func (s Source) String() string {
	switch s {
	case Qobuz:
		return "Qobuz"
	case Tidal:
		return "TIDAL"
	case Deezer:
		return "Deezer"
	default:
		return string(s)
	}
}

type ID string

func (id *ID) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*id = ""
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*id = ID(value)
		return nil
	}
	if _, err := strconv.ParseUint(string(data), 10, 64); err != nil {
		return i18n.Error("invalid numeric ID", "无效的数字 ID")
	}
	*id = ID(data)
	return nil
}

func (id ID) wire() any {
	if n, err := strconv.ParseUint(string(id), 10, 64); err == nil {
		return n
	}
	return string(id)
}

type Artists []string

func (a *Artists) UnmarshalJSON(data []byte) error {
	var values []json.RawMessage
	if err := json.Unmarshal(data, &values); err != nil {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*a = []string{value}
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		var name string
		if err := json.Unmarshal(value, &name); err != nil {
			var artist struct{ Name string }
			if err := json.Unmarshal(value, &artist); err != nil {
				return err
			}
			name = artist.Name
		}
		if name != "" {
			out = append(out, name)
		}
	}
	*a = out
	return nil
}

type Track struct {
	ID           ID      `json:"id"`
	Source       Source  `json:"source"`
	URL          string  `json:"url"`
	Title        string  `json:"title"`
	Artist       string  `json:"artist"`
	Artists      Artists `json:"artists"`
	Album        string  `json:"album"`
	AlbumArtist  string  `json:"albumArtist"`
	Version      string  `json:"version"`
	Cover        string  `json:"cover"`
	Date         string  `json:"date"`
	ReleaseDate  string  `json:"releaseDate"`
	Genre        string  `json:"genre"`
	Label        string  `json:"label"`
	ISRC         string  `json:"isrc"`
	Barcode      string  `json:"barcode"`
	Copyright    string  `json:"copyright"`
	Composer     string  `json:"composer"`
	Producer     string  `json:"producer"`
	Work         string  `json:"work"`
	DurationMS   int     `json:"durationMs"`
	TrackNumber  int     `json:"trackNumber"`
	TrackTotal   int     `json:"trackTotal"`
	DiscNumber   int     `json:"discNumber"`
	DiscTotal    int     `json:"discTotal"`
	BitDepth     int     `json:"bitDepth"`
	SamplingRate float64 `json:"samplingRate"`
	Hires        bool    `json:"hires"`
	Explicit     bool    `json:"explicit"`
	Lossless     *bool   `json:"lossless"`
	Streamable   *bool   `json:"streamable,omitempty"`
}

// Available reports whether the track is streamable/downloadable in the server region.
// A nil Streamable field defaults to true for sources/responses that omit the flag.
func (t Track) Available() bool {
	return t.Streamable == nil || *t.Streamable
}

type Album struct {
	ID           ID      `json:"id"`
	Source       Source  `json:"source,omitempty"`
	Title        string  `json:"title"`
	Artist       string  `json:"artist"`
	Version      string  `json:"version"`
	Cover        string  `json:"cover"`
	Date         string  `json:"date"`
	Year         ID      `json:"year"`
	UPC          string  `json:"upc"`
	Label        string  `json:"label"`
	Genre        string  `json:"genre"`
	Copyright    string  `json:"copyright"`
	Explicit     bool    `json:"explicit"`
	DiscCount    int     `json:"discCount"`
	TrackCount   int     `json:"tracksCount"`
	BitDepth     int     `json:"bitDepth"`
	Hires        bool    `json:"hires"`
	Lossless     *bool   `json:"lossless,omitempty"`
	SamplingRate float64 `json:"samplingRate"`
	Tracks       []Track
}

// AvailableTracks returns only tracks that are streamable/downloadable in the current region.
func (a Album) AvailableTracks() []Track {
	out := make([]Track, 0, len(a.Tracks))
	for _, t := range a.Tracks {
		if t.Available() {
			out = append(out, t)
		}
	}
	return out
}

type Format struct {
	ID    ID     `json:"id"`
	Label string `json:"label"`
}

func (f Format) Extension() string {
	id, label := strings.ToLower(string(f.ID)), strings.ToLower(f.Label)
	switch {
	case id == "5" || strings.Contains(id, "mp3") || strings.Contains(label, "mp3"):
		return ".mp3"
	case id == "6" || id == "7" || id == "27" || strings.Contains(id, "lossless") ||
		id == "hi_res" || id == "flac" || strings.Contains(label, "flac"):
		return ".flac"
	default:
		return ""
	}
}

func (f Format) qualityRank() int {
	id, label := strings.ToLower(string(f.ID)), strings.ToLower(f.Label)
	switch {
	case id == "27" || id == "hi_res_lossless" || id == "hi_res" || strings.Contains(label, "192"):
		return 50
	case id == "7" || strings.Contains(label, "24-bit") || strings.Contains(label, "hi-res") || strings.Contains(label, "96"):
		return 40
	case f.Extension() == ".flac":
		return 30
	case id == "5" || id == "mp3_320" || strings.Contains(label, "320"):
		return 20
	case id == "mp3_128" || strings.Contains(label, "128") || f.Extension() == ".mp3":
		return 10
	default:
		return 0
	}
}

// SelectFormat chooses the best matching Format for policy ("max", "flac_high",
// "flac_cd", "mp3_320", "mp3_128"), automatically falling back to the closest
// available quality when the exact tier is unavailable.
func SelectFormat(options []Format, policy string) (Format, bool) {
	var valid []Format
	for _, f := range options {
		if f.Extension() != "" {
			valid = append(valid, f)
		}
	}
	if len(valid) == 0 {
		return Format{}, false
	}
	p := strings.ToLower(strings.TrimSpace(policy))
	if p == "" || p == "max" {
		best := valid[0]
		bestRank := best.qualityRank()
		for _, f := range valid[1:] {
			if r := f.qualityRank(); r > bestRank {
				best, bestRank = f, r
			}
		}
		return best, true
	}
	target := 30
	switch p {
	case "flac_high":
		target = 40
	case "flac_cd":
		target = 30
	case "mp3_320":
		target = 20
	case "mp3_128":
		target = 10
	}
	absDiff := func(a, b int) int {
		if a > b {
			return a - b
		}
		return b - a
	}
	best := valid[0]
	bestRank := best.qualityRank()
	bestDiff := absDiff(bestRank, target)
	for _, f := range valid[1:] {
		r := f.qualityRank()
		d := absDiff(r, target)
		if d < bestDiff || (d == bestDiff && r > bestRank) {
			best, bestRank, bestDiff = f, r, d
		}
	}
	return best, true
}

func (a Album) Formats() []Format {
	if a.Source == Tidal {
		return []Format{{"LOSSLESS", "FLAC CD"}}
	}
	formats := []Format{{"6", "FLAC CD"}, {"5", "MP3 320"}}
	if a.Hires {
		rate := a.SamplingRate
		if rate == 0 {
			rate = 44.1
		}
		formats = append(formats, Format{"7", fmt.Sprintf("FLAC 24-bit / %g kHz", min(rate, 96))})
		if rate > 96 {
			formats = append(formats, Format{"27", fmt.Sprintf("FLAC 24-bit / %g kHz", rate)})
		}
	}
	return formats
}

type Tracks struct {
	Tracks  []Track `json:"tracks"`
	HasMore bool    `json:"has_more"`
}

type Albums struct {
	Albums  []Album `json:"albums"`
	HasMore bool    `json:"has_more"`
}

type tagNumber string

func (n *tagNumber) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*n = ""
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*n = tagNumber(value)
		return nil
	}
	if _, err := strconv.ParseFloat(string(data), 64); err != nil {
		return err
	}
	*n = tagNumber(data)
	return nil
}

type flexInt64 int64

func (v *flexInt64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*v = 0
		return nil
	}
	if s[0] == '"' {
		var raw string
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		s = strings.TrimSpace(raw)
		if s == "" {
			*v = 0
			return nil
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*v = flexInt64(n)
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	*v = flexInt64(f)
	return nil
}

type flexText string

func (v *flexText) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*v = ""
		return nil
	}
	switch s[0] {
	case '"':
		var raw string
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		*v = flexText(raw)
		return nil
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return err
		}
		var parts []string
		seen := make(map[string]struct{}, len(items))
		for _, item := range items {
			var elem flexText
			if err := json.Unmarshal(item, &elem); err != nil {
				continue
			}
			text := strings.TrimSpace(string(elem))
			if text == "" {
				continue
			}
			if _, ok := seen[text]; !ok {
				seen[text] = struct{}{}
				parts = append(parts, text)
			}
		}
		*v = flexText(strings.Join(parts, ", "))
		return nil
	case '{':
		var obj struct {
			Name  flexText `json:"name"`
			Title flexText `json:"title"`
		}
		if err := json.Unmarshal(data, &obj); err != nil {
			return err
		}
		*v = flexText(first(string(obj.Name), string(obj.Title)))
		return nil
	default:
		*v = flexText(s)
		return nil
	}
}

type flexBool struct {
	ptr *bool
}

func (v *flexBool) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		v.ptr = nil
		return nil
	}
	if s[0] == '"' {
		var raw string
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		s = strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			v.ptr = nil
			return nil
		}
	}
	switch s {
	case "true", "1", "yes":
		b := true
		v.ptr = &b
		return nil
	case "false", "0", "no":
		b := false
		v.ptr = &b
		return nil
	default:
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			b := f != 0
			v.ptr = &b
		}
		return nil
	}
}

type Metadata struct {
	Title       string    `json:"title"`
	Artist      string    `json:"artist"`
	Artists     Artists   `json:"artists"`
	Album       string    `json:"album"`
	AlbumArtist string    `json:"album_artist"`
	Cover       string    `json:"cover"`
	Date        string    `json:"date"`
	Year        ID        `json:"year"`
	Track       ID        `json:"track"`
	TrackTotal  ID        `json:"track_total"`
	Disc        ID        `json:"disk"`
	DiscTotal   ID        `json:"disk_total"`
	Duration    ID        `json:"duration"`
	BPM         tagNumber `json:"bpm"`
	Genre       string    `json:"genre"`
	Label       string    `json:"label"`
	ISRC        string    `json:"isrc"`
	Barcode     ID        `json:"barcode"`
	Copyright   string    `json:"copyright"`
	Composer    string    `json:"composer"`
	Producer    string    `json:"producer"`
	Work        string    `json:"work"`
	Source      string    `json:"source"`
	SourceID    ID        `json:"source_id"`
	Explicit    *bool     `json:"explicit"`
}

func (m *Metadata) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" || s[0] == '[' {
		*m = Metadata{}
		return nil
	}
	var raw struct {
		Title       flexText `json:"title"`
		Artist      flexText `json:"artist"`
		Artists     Artists  `json:"artists"`
		Album       flexText `json:"album"`
		AlbumArtist flexText `json:"album_artist"`
		Cover       flexText `json:"cover"`
		Date        flexText `json:"date"`
		Year        flexText `json:"year"`
		Track       flexText `json:"track"`
		TrackTotal  flexText `json:"track_total"`
		Disc        flexText `json:"disk"`
		DiscTotal   flexText `json:"disk_total"`
		Duration    flexText `json:"duration"`
		BPM         flexText `json:"bpm"`
		Genre       flexText `json:"genre"`
		Label       flexText `json:"label"`
		ISRC        flexText `json:"isrc"`
		Barcode     flexText `json:"barcode"`
		Copyright   flexText `json:"copyright"`
		Composer    flexText `json:"composer"`
		Producer    flexText `json:"producer"`
		Work        flexText `json:"work"`
		Source      flexText `json:"source"`
		SourceID    flexText `json:"source_id"`
		Explicit    flexBool `json:"explicit"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*m = Metadata{
		Title:       string(raw.Title),
		Artist:      string(raw.Artist),
		Artists:     raw.Artists,
		Album:       string(raw.Album),
		AlbumArtist: string(raw.AlbumArtist),
		Cover:       string(raw.Cover),
		Date:        string(raw.Date),
		Year:        ID(raw.Year),
		Track:       ID(raw.Track),
		TrackTotal:  ID(raw.TrackTotal),
		Disc:        ID(raw.Disc),
		DiscTotal:   ID(raw.DiscTotal),
		Duration:    ID(raw.Duration),
		BPM:         tagNumber(raw.BPM),
		Genre:       string(raw.Genre),
		Label:       string(raw.Label),
		ISRC:        string(raw.ISRC),
		Barcode:     ID(raw.Barcode),
		Copyright:   string(raw.Copyright),
		Composer:    string(raw.Composer),
		Producer:    string(raw.Producer),
		Work:        string(raw.Work),
		Source:      string(raw.Source),
		SourceID:    ID(raw.SourceID),
		Explicit:    raw.Explicit.ptr,
	}
	return nil
}

func first(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (m Metadata) WithTrack(t Track) Metadata {
	keepID := func(current ID, n int) ID {
		if current == "" && n > 0 {
			return ID(strconv.Itoa(n))
		}
		return current
	}
	m.Title = first(m.Title, t.Title)
	if len(m.Artists) == 0 && m.Artist == "" {
		m.Artists = t.Artists
	}
	m.Artist = first(m.Artist, t.Artist)
	m.Album = first(m.Album, t.Album)
	m.AlbumArtist = first(m.AlbumArtist, t.AlbumArtist, m.Artist)
	m.Cover = first(m.Cover, t.Cover)
	m.Date = first(m.Date, string(m.Year), t.Date, t.ReleaseDate)
	m.Track = keepID(m.Track, t.TrackNumber)
	m.TrackTotal = keepID(m.TrackTotal, t.TrackTotal)
	m.Disc = keepID(m.Disc, t.DiscNumber)
	m.DiscTotal = keepID(m.DiscTotal, t.DiscTotal)
	m.Duration = keepID(m.Duration, (t.DurationMS+500)/1000)
	m.Genre = first(m.Genre, t.Genre)
	m.Label = first(m.Label, t.Label)
	m.ISRC = first(m.ISRC, t.ISRC)
	m.Barcode = ID(first(string(m.Barcode), t.Barcode))
	m.Copyright = first(m.Copyright, t.Copyright)
	m.Composer = first(m.Composer, t.Composer)
	m.Producer = first(m.Producer, t.Producer)
	m.Work = first(m.Work, t.Work)
	m.Source = first(m.Source, string(t.Source))
	m.SourceID = ID(first(string(m.SourceID), string(t.ID)))
	if m.Explicit == nil {
		m.Explicit = &t.Explicit
	}
	return m
}
