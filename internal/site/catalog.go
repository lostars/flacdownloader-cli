package site

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

type Availability struct {
	LoggedIn *bool `json:"loggedIn"`
	Search   *bool `json:"search"`
	Download *bool `json:"download"`
}

func (c *Client) Status(ctx context.Context, source Source) (Availability, error) {
	var out Availability
	if source != Qobuz && source != Tidal {
		return out, nil
	}
	path := "/api/" + string(source) + "/status"
	err := c.json(ctx, mainURL, http.MethodGet, path, path, nil, "", nil, &out)
	return out, err
}

func (c *Client) Maintenance(ctx context.Context) (bool, error) {
	var out struct{ Enabled bool }
	const path = "/api/maintenance"
	err := c.json(ctx, mainURL, http.MethodGet, path, path, nil, "", nil, &out)
	return out.Enabled, err
}

func (c *Client) Search(ctx context.Context, source Source, query string, offset int) (Tracks, error) {
	q := url.Values{"q": {query}, "offset": {strconv.Itoa(offset)}}
	var out Tracks
	switch source {
	case Qobuz, Tidal:
		path := "/api/" + string(source) + "/search"
		if err := c.json(ctx, mainURL, http.MethodGet, path, path, q, "", nil, &out); err != nil {
			return out, err
		}
	case Deezer:
		index := strconv.Itoa(offset)
		var direct struct {
			Data  []deezerTrack
			Next  string
			Error *struct{ Code int }
		}
		err := c.json(ctx, deezerURL, http.MethodGet, "Deezer /search", "/search",
			url.Values{"q": {query}, "index": {index}, "limit": {"20"}}, "", nil, &direct)
		if err == nil && direct.Error == nil {
			for _, track := range direct.Data {
				out.Tracks = append(out.Tracks, track.track())
			}
			out.HasMore = direct.Next != ""
		} else if err == nil || mayFallback(ctx, err) {
			var fallback struct {
				Tracks  []flatDeezer `json:"tracks"`
				HasMore bool         `json:"has_more"`
			}
			err = c.json(ctx, mainURL, http.MethodGet, "/search", "/search",
				url.Values{"q": {query}, "index": {index}}, "", nil, &fallback)
			if err != nil {
				return out, err
			}
			for _, track := range fallback.Tracks {
				out.Tracks = append(out.Tracks, track.track())
			}
			out.HasMore = fallback.HasMore
		} else {
			return out, err
		}
	default:
		return out, errors.New("无法识别音乐来源")
	}
	for i := range out.Tracks {
		out.Tracks[i].setSource(source)
	}
	return out, nil
}

func mayFallback(ctx context.Context, err error) bool {
	var h *HTTPError
	return ctx.Err() == nil && (!errors.As(err, &h) || h.Status != 429)
}

func (t *Track) setSource(source Source) {
	t.Source = source
	if t.Artist == "" {
		t.Artist = strings.Join(t.Artists, ", ")
	}
	if t.URL != "" || t.ID == "" {
		return
	}
	switch source {
	case Qobuz:
		t.URL = "https://open.qobuz.com/track/" + url.PathEscape(string(t.ID))
	case Tidal:
		t.URL = "https://tidal.com/browse/track/" + url.PathEscape(string(t.ID))
	case Deezer:
		t.URL = "https://www.deezer.com/track/" + url.PathEscape(string(t.ID))
	}
}

type deezerTrack struct {
	ID           ID
	Title        string
	TitleVersion string `json:"title_version"`
	Link         string
	Artist       struct{ Name string }
	Album        struct {
		Title   string
		Cover   string
		CoverXL string `json:"cover_xl"`
	}
	Duration int
	ISRC     string
	BPM      float64
	Track    int    `json:"track_position"`
	Disc     int    `json:"disk_number"`
	Release  string `json:"release_date"`
	Explicit bool   `json:"explicit_lyrics"`
	Error    *struct{ Code int }
}

func (d deezerTrack) track() Track {
	return Track{ID: d.ID, Title: d.Title, URL: d.Link, Artist: d.Artist.Name,
		Album: d.Album.Title, Cover: first(d.Album.CoverXL, d.Album.Cover), Version: d.TitleVersion,
		DurationMS: d.Duration * 1000, TrackNumber: d.Track, DiscNumber: d.Disc,
		ReleaseDate: d.Release, ISRC: d.ISRC, Explicit: d.Explicit}
}

type flatDeezer struct {
	Track
	Link     string
	Duration int
}

func (d flatDeezer) track() Track {
	d.URL = first(d.URL, d.Link)
	if d.DurationMS == 0 {
		d.DurationMS = d.Duration * 1000
	}
	return d.Track
}

func (c *Client) Resolve(ctx context.Context, source Source, location string) (Track, error) {
	q := url.Values{"url": {location}}
	var out Track
	switch source {
	case Deezer:
		u, err := url.Parse(location)
		if err == nil && (u.Hostname() == "deezer.com" || u.Hostname() == "www.deezer.com") {
			segments := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(segments) >= 2 && segments[len(segments)-2] == "track" {
				id := segments[len(segments)-1]
				if _, err := strconv.ParseUint(id, 10, 64); err == nil {
					var direct deezerTrack
					err := c.json(ctx, deezerURL, http.MethodGet, "Deezer /track/{id}",
						"/track/"+url.PathEscape(id), nil, "", nil, &direct)
					if err == nil && direct.ID != "" {
						out = direct.track()
					} else if err != nil && !mayFallback(ctx, err) {
						return out, err
					}
				}
			}
		}
		if out.ID == "" {
			var response flatDeezer
			if err := c.json(ctx, mainURL, http.MethodGet, "/resolve", "/resolve", q, "", nil, &response); err != nil {
				return out, err
			}
			out = response.track()
		}
	case Qobuz, Tidal:
		path := "/api/" + string(source) + "/track"
		if err := c.json(ctx, mainURL, http.MethodGet, path, path, q, "", nil, &out); err != nil {
			return out, err
		}
	default:
		return out, errors.New("无法识别音乐来源")
	}
	if out.ID == "" || out.Title == "" {
		return Track{}, errors.New("站点未找到曲目")
	}
	out.setSource(source)
	return out, nil
}

func (c *Client) Formats(ctx context.Context, track Track) ([]Format, error) {
	var q url.Values
	switch track.Source {
	case Deezer:
		return []Format{{"flac", "FLAC"}, {"mp3_320", "MP3 320"}, {"mp3_128", "MP3 128"}}, nil
	case Qobuz:
		q = url.Values{"url": {track.URL}}
		if track.BitDepth > 0 {
			q.Set("bd", strconv.Itoa(track.BitDepth))
		}
		if track.SamplingRate > 0 {
			q.Set("sr", strconv.FormatFloat(track.SamplingRate, 'f', -1, 64))
		}
	case Tidal:
		if track.Lossless != nil && !*track.Lossless {
			q = url.Values{"lossless": {"0"}}
		}
	default:
		return nil, errors.New("无法识别音乐来源")
	}
	path := "/api/" + string(track.Source) + "/formats"
	var out struct{ Formats []Format }
	if err := c.json(ctx, mainURL, http.MethodGet, path, path, q, "", nil, &out); err != nil {
		return nil, err
	}
	var supported []Format
	for _, format := range out.Formats {
		if format.Extension() != "" {
			supported = append(supported, format)
		}
	}
	if len(supported) == 0 {
		return nil, errors.New("此曲没有可保存的 FLAC 或 MP3 格式")
	}
	return supported, nil
}

func (c *Client) SearchAlbums(ctx context.Context, query string, offset int) (Albums, error) {
	var out Albums
	const path = "/api/qobuz/albums/search"
	q := url.Values{"q": {query}, "offset": {strconv.Itoa(offset)}}
	err := c.json(ctx, mainURL, http.MethodGet, path, path, q, "", nil, &out)
	return out, err
}

func (c *Client) Album(ctx context.Context, id ID) (Album, error) {
	var out struct {
		Album  Album
		Tracks []Track
	}
	const endpoint = "/api/qobuz/album/{id}"
	if err := c.json(ctx, mainURL, http.MethodGet, endpoint, "/api/qobuz/album/"+url.PathEscape(string(id)), nil, "", nil, &out); err != nil {
		return Album{}, err
	}
	if out.Album.Title == "" || len(out.Tracks) == 0 {
		return Album{}, errors.New("站点未返回专辑曲目")
	}
	if out.Album.ID == "" {
		out.Album.ID = id
	}
	discTotal := max(1, out.Album.DiscCount)
	for _, track := range out.Tracks {
		discTotal = max(discTotal, track.DiscNumber, track.DiscTotal)
	}
	for i := range out.Tracks {
		t := &out.Tracks[i]
		t.setSource(Qobuz)
		t.Album = first(t.Album, out.Album.Title)
		t.AlbumArtist = first(t.AlbumArtist, out.Album.Artist)
		t.Cover = first(t.Cover, out.Album.Cover)
		t.Date = first(t.Date, out.Album.Date)
		t.Barcode = first(t.Barcode, out.Album.UPC)
		t.DiscTotal = discTotal
		if t.TrackTotal == 0 && discTotal == 1 {
			t.TrackTotal = len(out.Tracks)
		}
	}
	sort.SliceStable(out.Tracks, func(i, j int) bool {
		a, b := out.Tracks[i], out.Tracks[j]
		if max(1, a.DiscNumber) != max(1, b.DiscNumber) {
			return a.DiscNumber < b.DiscNumber
		}
		return a.TrackNumber < b.TrackNumber
	})
	out.Album.Tracks = out.Tracks
	return out.Album, nil
}

func (c *Client) Top(ctx context.Context) ([]Track, error) {
	var out struct {
		Tops  struct{ Global []Track }
		Items []Track
	}
	for _, path := range []string{"/api/top/web", "/api/top"} {
		if err := c.json(ctx, mainURL, http.MethodGet, path, path, nil, "", nil, &out); err != nil {
			if path == "/api/top" || !mayFallback(ctx, err) {
				return nil, err
			}
			continue
		}
		break
	}
	var tracks []Track
	for _, track := range append(out.Tops.Global, out.Items...) {
		if track.ID == "" || (track.Source != Deezer && track.Source != Qobuz && track.Source != Tidal) {
			continue
		}
		track.setSource(track.Source)
		tracks = append(tracks, track)
	}
	return tracks, nil
}

func SourceForURL(raw string) Source {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	for source, domains := range map[Source][]string{
		Qobuz: {"qobuz.com"}, Tidal: {"tidal.com", "tidal.link"}, Deezer: {"deezer.com", "deezer.page.link", "dzr.page.link"},
	} {
		for _, domain := range domains {
			if host == domain || strings.HasSuffix(host, "."+domain) {
				return source
			}
		}
	}
	return ""
}

func AlbumID(input string) (ID, error) {
	if !strings.Contains(input, "://") && input != "" && !strings.ContainsAny(input, "/?# \t") {
		return ID(input), nil
	}
	u, err := url.Parse(input)
	if err == nil && SourceForURL(input) == Qobuz {
		segments := strings.Split(strings.Trim(u.Path, "/"), "/")
		for _, part := range segments[:len(segments)-1] {
			if part == "album" {
				return ID(segments[len(segments)-1]), nil
			}
		}
	}
	return "", fmt.Errorf("请输入 Qobuz 专辑链接")
}
