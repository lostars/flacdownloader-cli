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
	DiscCount    int     `json:"discCount"`
	TrackCount   int     `json:"tracksCount"`
	BitDepth     int     `json:"bitDepth"`
	Hires        bool    `json:"hires"`
	Lossless     *bool   `json:"lossless,omitempty"`
	SamplingRate float64 `json:"samplingRate"`
	Tracks       []Track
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
