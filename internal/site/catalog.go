package site

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"flacdownloader/internal/i18n"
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
	return c.SearchWithLimit(ctx, source, query, offset, 0)
}

func (c *Client) SearchWithLimit(ctx context.Context, source Source, query string, offset, limit int) (Tracks, error) {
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
		pageLimit := 20
		if limit > 0 {
			pageLimit = min(max(limit, 1), 50)
		}
		var direct struct {
			Data  []deezerTrack
			Next  string
			Error *struct{ Code int }
		}
		err := c.json(ctx, deezerURL, http.MethodGet, "Deezer /search", "/search",
			url.Values{"q": {query}, "index": {index}, "limit": {strconv.Itoa(pageLimit)}}, "", nil, &direct)
		switch {
		case err == nil && direct.Error == nil:
			for _, track := range direct.Data {
				out.Tracks = append(out.Tracks, track.track())
			}
			out.HasMore = direct.Next != ""
		case err == nil || mayFallback(ctx, err):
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
		default:
			return out, err
		}
	default:
		return out, i18n.Error("unrecognized music source", "无法识别音乐来源")
	}
	for i := range out.Tracks {
		setTrackSource(&out.Tracks[i], source)
	}
	return out, nil
}

func mayFallback(ctx context.Context, err error) bool {
	var h *HTTPError
	return ctx.Err() == nil && (!errors.As(err, &h) || h.Status != 429)
}

func setTrackSource(t *Track, source Source) {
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
		return out, i18n.Error("unrecognized music source", "无法识别音乐来源")
	}
	if out.ID == "" || out.Title == "" {
		return Track{}, i18n.Error("track not found on site", "站点未找到曲目")
	}
	setTrackSource(&out, source)
	return out, nil
}

const maxFormatCacheEntries = 256

func formatCacheKey(track Track) string {
	switch track.Source {
	case Qobuz:
		return fmt.Sprintf("qobuz:%s:%d:%g", track.URL, track.BitDepth, track.SamplingRate)
	case Tidal:
		if track.Lossless != nil && !*track.Lossless {
			return "tidal:aac"
		}
		return "tidal:lossless"
	default:
		return ""
	}
}

var deezerFormats = []Format{
	{ID: "flac", Label: "FLAC"},
	{ID: "mp3_320", Label: "MP3 320"},
	{ID: "mp3_128", Label: "MP3 128"},
}

// CachedFormats returns formats without network I/O when the source uses fixed
// options (Deezer) or the track's formats are already cached in memory.
func (c *Client) CachedFormats(track Track) ([]Format, bool) {
	if track.Source == Deezer {
		return slices.Clone(deezerFormats), true
	}
	if c == nil {
		return nil, false
	}
	cacheKey := formatCacheKey(track)
	if cacheKey == "" {
		return nil, false
	}
	c.mu.Lock()
	cached, ok := c.formatCache[cacheKey]
	c.mu.Unlock()
	if !ok {
		return nil, false
	}
	return slices.Clone(cached), true
}

func (c *Client) Formats(ctx context.Context, track Track) ([]Format, error) {
	if track.Source == Deezer {
		return slices.Clone(deezerFormats), nil
	}
	var q url.Values
	switch track.Source {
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
		return nil, i18n.Error("unrecognized music source", "无法识别音乐来源")
	}
	cacheKey := formatCacheKey(track)
	if cacheKey != "" {
		c.mu.Lock()
		cached, ok := c.formatCache[cacheKey]
		c.mu.Unlock()
		if ok {
			return slices.Clone(cached), nil
		}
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
		return nil, i18n.Error("no downloadable FLAC or MP3 format available for this track", "此曲没有可保存的 FLAC 或 MP3 格式")
	}
	if cacheKey != "" {
		c.mu.Lock()
		if c.formatCache == nil {
			c.formatCache = make(map[string][]Format)
		}
		if len(c.formatCache) >= maxFormatCacheEntries {
			clear(c.formatCache)
		}
		c.formatCache[cacheKey] = slices.Clone(supported)
		c.mu.Unlock()
	}
	return supported, nil
}

func (c *Client) SearchAlbums(ctx context.Context, query string, offset int) (Albums, error) {
	var out Albums
	const path = "/api/qobuz/albums/search"
	q := url.Values{"q": {query}, "offset": {strconv.Itoa(offset)}}
	err := c.json(ctx, mainURL, http.MethodGet, path, path, q, "", nil, &out)
	for i := range out.Albums {
		out.Albums[i].Source = Qobuz
	}
	return out, err
}

type albumMessageError struct {
	message string
	cause   error
}

func (e albumMessageError) Error() string { return e.message }
func (e albumMessageError) Unwrap() error { return e.cause }

func albumError(source Source, err error) error {
	var h *HTTPError
	if !errors.As(err, &h) || h.Challenged {
		return err
	}
	switch h.Status {
	case http.StatusNotFound:
		return albumMessageError{
			message: i18n.T(
				"This album isn't available in our region. Try another edition of the same album.",
				"此专辑在我们的地区不可用。请尝试同一专辑的其他版本。",
			),
			cause: err,
		}
	case http.StatusServiceUnavailable:
		return albumMessageError{
			message: i18n.Tf(
				"%s is unavailable right now. Try again later.",
				"%s 暂时不可用，请稍后再试。",
				source.String(),
			),
			cause: err,
		}
	default:
		return err
	}
}

func (c *Client) Album(ctx context.Context, id ID) (Album, error) {
	var out struct {
		Album  Album
		Tracks []Track
	}
	const endpoint = "/api/qobuz/album/{id}"
	if err := c.json(ctx, mainURL, http.MethodGet, endpoint, "/api/qobuz/album/"+url.PathEscape(string(id)), nil, "", nil, &out); err != nil {
		return Album{}, albumError(Qobuz, err)
	}
	if out.Album.Title == "" || len(out.Tracks) == 0 {
		return Album{}, i18n.Error("site returned no album tracks", "站点未返回专辑曲目")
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
		setTrackSource(t, Qobuz)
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
	out.Album.Source = Qobuz
	out.Album.Tracks = out.Tracks
	return out.Album, nil
}

const (
	tidalAlbumSearchLimit = 24
	tidalAlbumTrackLimit  = 50
	tidalAlbumTrackPages  = 20
)

func (c *Client) tidalKeys(ctx context.Context, forceRefresh bool) (string, string, error) {
	if !forceRefresh {
		c.mu.Lock()
		token, country, expiry := c.tidalToken, c.tidalCountry, c.tidalExpiry
		c.mu.Unlock()
		if token != "" && c.now().Add(30*time.Second).Before(expiry) {
			return token, country, nil
		}
	}
	var out struct {
		Token       string `json:"token"`
		CountryCode string `json:"countryCode"`
		ExpiresAt   int64  `json:"expiresAt"`
	}
	const path = "/api/tidal/keys"
	if err := c.json(ctx, mainURL, http.MethodGet, path, path, nil, "", nil, &out); err != nil {
		return "", "", err
	}
	if out.Token == "" {
		return "", "", i18n.Error("site did not return a TIDAL access token", "站点未返回 TIDAL 访问令牌")
	}
	country := out.CountryCode
	if country == "" {
		country = "US"
	}
	expiry := c.now().Add(3 * time.Hour)
	if out.ExpiresAt > 0 {
		expiry = time.UnixMilli(out.ExpiresAt)
	}
	c.mu.Lock()
	c.tidalToken, c.tidalCountry, c.tidalExpiry = out.Token, country, expiry
	c.mu.Unlock()
	return out.Token, country, nil
}

func (c *Client) tidalAPI(ctx context.Context, endpoint, route string, params url.Values, output any) error {
	for attempt := range 2 {
		token, country, err := c.tidalKeys(ctx, attempt > 0)
		if err != nil {
			return err
		}
		q := make(url.Values, len(params)+1)
		maps.Copy(q, params)
		q.Set("countryCode", country)
		err = c.json(ctx, tidalAPIURL, http.MethodGet, endpoint, route, q, "", nil, output,
			map[string]string{"Authorization": "Bearer " + token})
		if err == nil {
			return nil
		}
		var h *HTTPError
		if attempt == 0 && errors.As(err, &h) && h.Status == http.StatusUnauthorized {
			continue
		}
		return err
	}
	return nil
}

type tidalArtist struct {
	ID   ID     `json:"id"`
	Name string `json:"name"`
}

type tidalMediaMetadata struct {
	Tags []string `json:"tags"`
}

type tidalAlbumRaw struct {
	ID              ID                 `json:"id"`
	Title           string             `json:"title"`
	Version         string             `json:"version"`
	Cover           string             `json:"cover"`
	ReleaseDate     string             `json:"releaseDate"`
	StreamStartDate string             `json:"streamStartDate"`
	UPC             string             `json:"upc"`
	Copyright       string             `json:"copyright"`
	NumberOfVolumes int                `json:"numberOfVolumes"`
	NumberOfTracks  int                `json:"numberOfTracks"`
	AudioQuality    string             `json:"audioQuality"`
	MediaMetadata   tidalMediaMetadata `json:"mediaMetadata"`
	Artist          tidalArtist        `json:"artist"`
	Artists         []tidalArtist      `json:"artists"`
}

type tidalTrackRaw struct {
	ID              ID                 `json:"id"`
	Title           string             `json:"title"`
	Version         string             `json:"version"`
	Duration        int                `json:"duration"`
	TrackNumber     int                `json:"trackNumber"`
	VolumeNumber    int                `json:"volumeNumber"`
	Copyright       string             `json:"copyright"`
	ISRC            string             `json:"isrc"`
	Explicit        bool               `json:"explicit"`
	AllowStreaming  *bool              `json:"allowStreaming"`
	StreamStartDate string             `json:"streamStartDate"`
	AudioQuality    string             `json:"audioQuality"`
	MediaMetadata   tidalMediaMetadata `json:"mediaMetadata"`
	Artist          tidalArtist        `json:"artist"`
	Artists         []tidalArtist      `json:"artists"`
	Album           struct {
		ID          ID     `json:"id"`
		Title       string `json:"title"`
		Cover       string `json:"cover"`
		ReleaseDate string `json:"releaseDate"`
	} `json:"album"`
}

func tidalCoverURL(cover string) string {
	cover = strings.TrimSpace(cover)
	if cover == "" {
		return ""
	}
	if strings.HasPrefix(cover, "https://") {
		return cover
	}
	return "https://resources.tidal.com/images/" + strings.ReplaceAll(cover, "-", "/") + "/640x640.jpg"
}

func tidalArtistNames(artists []tidalArtist, primary tidalArtist) []string {
	var names []string
	for _, a := range artists {
		if name := strings.TrimSpace(a.Name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		if name := strings.TrimSpace(primary.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func datePrefix(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}

func tidalQualityFlags(audioQuality string, tags []string) (hires bool, lossless *bool) {
	hires = slices.Contains(tags, "HIRES_LOSSLESS")
	isLossless := hires || slices.Contains(tags, "LOSSLESS") || strings.EqualFold(audioQuality, "LOSSLESS")
	return hires, &isLossless
}

func (r tidalAlbumRaw) album() Album {
	date := first(datePrefix(r.ReleaseDate), datePrefix(r.StreamStartDate))
	var year ID
	if len(date) >= 4 {
		year = ID(date[:4])
	}
	hires, lossless := tidalQualityFlags(r.AudioQuality, r.MediaMetadata.Tags)
	return Album{
		ID:         r.ID,
		Source:     Tidal,
		Title:      r.Title,
		Artist:     strings.Join(tidalArtistNames(r.Artists, r.Artist), ", "),
		Version:    r.Version,
		Cover:      tidalCoverURL(r.Cover),
		Date:       date,
		Year:       year,
		UPC:        r.UPC,
		Copyright:  r.Copyright,
		DiscCount:  r.NumberOfVolumes,
		TrackCount: r.NumberOfTracks,
		Hires:      hires,
		Lossless:   lossless,
	}
}

func (r tidalTrackRaw) track(album Album, albumCopyright string) Track {
	artists := tidalArtistNames(r.Artists, r.Artist)
	hires, lossless := tidalQualityFlags(r.AudioQuality, r.MediaMetadata.Tags)
	date := first(datePrefix(r.StreamStartDate), datePrefix(r.Album.ReleaseDate), album.Date)
	t := Track{
		ID:          r.ID,
		Source:      Tidal,
		Title:       r.Title,
		Artist:      strings.Join(artists, ", "),
		Artists:     Artists(artists),
		Album:       first(r.Album.Title, album.Title),
		AlbumArtist: album.Artist,
		Version:     r.Version,
		Cover:       first(tidalCoverURL(r.Album.Cover), album.Cover),
		Date:        date,
		ReleaseDate: date,
		ISRC:        r.ISRC,
		Barcode:     album.UPC,
		Copyright:   first(r.Copyright, albumCopyright),
		DurationMS:  r.Duration * 1000,
		TrackNumber: r.TrackNumber,
		DiscNumber:  r.VolumeNumber,
		Hires:       hires,
		Explicit:    r.Explicit,
		Lossless:    lossless,
		Streamable:  r.AllowStreaming,
	}
	setTrackSource(&t, Tidal)
	return t
}

func (c *Client) SearchTidalAlbums(ctx context.Context, query string, offset int) (Albums, error) {
	return c.SearchTidalAlbumsWithLimit(ctx, query, offset, 0)
}

func (c *Client) SearchTidalAlbumsWithLimit(ctx context.Context, query string, offset, limit int) (Albums, error) {
	pageLimit := tidalAlbumSearchLimit
	if limit > 0 {
		pageLimit = min(max(limit, 1), 50)
	}
	var raw struct {
		Items              []tidalAlbumRaw `json:"items"`
		TotalNumberOfItems int             `json:"totalNumberOfItems"`
	}
	q := url.Values{
		"query":  {query},
		"limit":  {strconv.Itoa(pageLimit)},
		"offset": {strconv.Itoa(offset)},
	}
	if err := c.tidalAPI(ctx, "TIDAL /search/albums", "/search/albums", q, &raw); err != nil {
		return Albums{}, err
	}
	out := Albums{
		Albums:  make([]Album, 0, len(raw.Items)),
		HasMore: len(raw.Items) > 0 && offset+len(raw.Items) < raw.TotalNumberOfItems,
	}
	for _, item := range raw.Items {
		if item.ID == "" {
			continue
		}
		out.Albums = append(out.Albums, item.album())
	}
	return out, nil
}

func (c *Client) TidalAlbum(ctx context.Context, id ID) (Album, error) {
	var rawAlbum tidalAlbumRaw
	albumPath := "/albums/" + url.PathEscape(string(id))
	if err := c.tidalAPI(ctx, "TIDAL /albums/{id}", albumPath, nil, &rawAlbum); err != nil {
		return Album{}, albumError(Tidal, err)
	}
	album := rawAlbum.album()
	if album.ID == "" {
		album.ID = id
	}
	var tracks []Track
	offset := 0
	for range tidalAlbumTrackPages {
		var page struct {
			Items              []tidalTrackRaw `json:"items"`
			TotalNumberOfItems int             `json:"totalNumberOfItems"`
		}
		q := url.Values{
			"limit":  {strconv.Itoa(tidalAlbumTrackLimit)},
			"offset": {strconv.Itoa(offset)},
		}
		if err := c.tidalAPI(ctx, "TIDAL /albums/{id}/tracks", albumPath+"/tracks", q, &page); err != nil {
			return Album{}, albumError(Tidal, err)
		}
		if len(page.Items) == 0 {
			break
		}
		for _, item := range page.Items {
			if item.ID == "" {
				continue
			}
			tracks = append(tracks, item.track(album, rawAlbum.Copyright))
		}
		offset += len(page.Items)
		if offset >= page.TotalNumberOfItems {
			break
		}
	}
	if album.Title == "" || len(tracks) == 0 {
		return Album{}, i18n.Error("site returned no album tracks", "站点未返回专辑曲目")
	}
	discTotal := max(1, album.DiscCount)
	discCounts := make(map[int]int)
	for _, t := range tracks {
		disc := max(1, t.DiscNumber)
		discTotal = max(discTotal, disc, t.DiscTotal)
		discCounts[disc]++
	}
	for i := range tracks {
		t := &tracks[i]
		disc := max(1, t.DiscNumber)
		t.DiscTotal = discTotal
		if t.TrackTotal == 0 {
			t.TrackTotal = discCounts[disc]
		}
	}
	sort.SliceStable(tracks, func(i, j int) bool {
		a, b := tracks[i], tracks[j]
		if max(1, a.DiscNumber) != max(1, b.DiscNumber) {
			return max(1, a.DiscNumber) < max(1, b.DiscNumber)
		}
		return a.TrackNumber < b.TrackNumber
	})
	album.Tracks = tracks
	return album, nil
}

// AlbumWithFormats fetches an album and its downloadable formats for Qobuz or TIDAL.
// For TIDAL albums, it probes the first available lossless track via Formats (propagating
// context cancellation) and leaves formats empty if none is lossless or probing fails.
func (c *Client) AlbumWithFormats(ctx context.Context, source Source, id ID) (Album, []Format, error) {
	if source == Tidal {
		album, err := c.TidalAlbum(ctx, id)
		if err != nil {
			return Album{}, nil, err
		}
		var opts []Format
		for _, t := range album.AvailableTracks() {
			if t.Lossless == nil || *t.Lossless {
				fetched, fmtErr := c.Formats(ctx, t)
				if fmtErr != nil && ctx.Err() != nil {
					return Album{}, nil, ctx.Err()
				}
				if fmtErr == nil {
					opts = fetched
				}
				break
			}
		}
		return album, opts, nil
	}
	album, err := c.Album(ctx, id)
	if err != nil {
		return Album{}, nil, err
	}
	return album, album.Formats(), nil
}

type TopRegion struct {
	ISO  string `json:"iso"`
	Name string `json:"name"`
}

type TopChartTab struct {
	Key      string // "global", country name, or "p:qobuz"/"p:tidal"/"p:deezer"
	ISO      string
	Label    string
	IsSource bool
	Source   Source
	Tracks   []Track
}

type TopCharts struct {
	Regions   []TopRegion
	MyRegion  string
	ByRegion  map[string][]Track
	BySource  map[Source][]Track
	UpdatedAt int64
}

func localizedRegionName(iso, fallback string) string {
	key := strings.ToLower(strings.TrimSpace(iso))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(fallback))
	}
	switch key {
	case "us", "united states":
		return i18n.T("United States", "美国")
	case "es", "spain":
		return i18n.T("Spain", "西班牙")
	case "mx", "mexico":
		return i18n.T("Mexico", "墨西哥")
	case "fr", "france":
		return i18n.T("France", "法国")
	case "co", "colombia":
		return i18n.T("Colombia", "哥伦比亚")
	case "gb", "uk", "united kingdom":
		return i18n.T("United Kingdom", "英国")
	case "de", "germany":
		return i18n.T("Germany", "德国")
	case "it", "italy":
		return i18n.T("Italy", "意大利")
	case "jp", "japan":
		return i18n.T("Japan", "日本")
	case "kr", "south korea":
		return i18n.T("South Korea", "韩国")
	case "br", "brazil":
		return i18n.T("Brazil", "巴西")
	case "ca", "canada":
		return i18n.T("Canada", "加拿大")
	case "au", "australia":
		return i18n.T("Australia", "澳大利亚")
	case "ar", "argentina":
		return i18n.T("Argentina", "阿根廷")
	case "cl", "chile":
		return i18n.T("Chile", "智利")
	case "pe", "peru", "perú":
		return i18n.T("Peru", "秘鲁")
	case "ec", "ecuador":
		return i18n.T("Ecuador", "厄瓜多尔")
	case "ve", "venezuela":
		return i18n.T("Venezuela", "委内瑞拉")
	case "uy", "uruguay":
		return i18n.T("Uruguay", "乌拉圭")
	case "py", "paraguay":
		return i18n.T("Paraguay", "巴拉圭")
	case "bo", "bolivia":
		return i18n.T("Bolivia", "玻利维亚")
	case "cr", "costa rica":
		return i18n.T("Costa Rica", "哥斯达黎加")
	case "pa", "panama":
		return i18n.T("Panama", "巴拿马")
	case "gt", "guatemala":
		return i18n.T("Guatemala", "危地马拉")
	case "do", "dominican republic":
		return i18n.T("Dominican Republic", "多米尼加")
	case "pr", "puerto rico":
		return i18n.T("Puerto Rico", "波多黎各")
	case "pt", "portugal":
		return i18n.T("Portugal", "葡萄牙")
	case "nl", "netherlands":
		return i18n.T("Netherlands", "荷兰")
	case "be", "belgium":
		return i18n.T("Belgium", "比利时")
	case "ch", "switzerland":
		return i18n.T("Switzerland", "瑞士")
	case "at", "austria":
		return i18n.T("Austria", "奥地利")
	case "se", "sweden":
		return i18n.T("Sweden", "瑞典")
	case "no", "norway":
		return i18n.T("Norway", "挪威")
	case "dk", "denmark":
		return i18n.T("Denmark", "丹麦")
	case "fi", "finland":
		return i18n.T("Finland", "芬兰")
	case "pl", "poland":
		return i18n.T("Poland", "波兰")
	case "ru", "russia":
		return i18n.T("Russia", "俄罗斯")
	case "tr", "turkey":
		return i18n.T("Turkey", "土耳其")
	case "in", "india":
		return i18n.T("India", "印度")
	case "id", "indonesia":
		return i18n.T("Indonesia", "印度尼西亚")
	case "ph", "philippines":
		return i18n.T("Philippines", "菲律宾")
	case "th", "thailand":
		return i18n.T("Thailand", "泰国")
	case "vn", "vietnam":
		return i18n.T("Vietnam", "越南")
	case "my", "malaysia":
		return i18n.T("Malaysia", "马来西亚")
	case "sg", "singapore":
		return i18n.T("Singapore", "新加坡")
	case "hk", "hong kong":
		return i18n.T("Hong Kong", "中国香港")
	case "tw", "taiwan":
		return i18n.T("Taiwan", "中国台湾")
	case "nz", "new zealand":
		return i18n.T("New Zealand", "新西兰")
	case "ie", "ireland":
		return i18n.T("Ireland", "爱尔兰")
	case "za", "south africa":
		return i18n.T("South Africa", "南非")
	case "cn", "china":
		return i18n.T("China", "中国")
	default:
		if fallback != "" {
			return fallback
		}
		return strings.ToUpper(strings.TrimSpace(iso))
	}
}

func (tc TopCharts) Tabs() []TopChartTab {
	var tabs []TopChartTab
	if global := tc.ByRegion["global"]; len(global) > 0 || len(tc.Regions) > 0 {
		tabs = append(tabs, TopChartTab{
			Key:    "global",
			Label:  i18n.T("Global", "全球"),
			Tracks: global,
		})
	}
	seenRegion := map[string]bool{"global": true}
	for _, r := range tc.Regions {
		if r.Name == "" || seenRegion[r.Name] {
			continue
		}
		tracks := tc.ByRegion[r.Name]
		if len(tracks) == 0 {
			continue
		}
		seenRegion[r.Name] = true
		tabs = append(tabs, TopChartTab{
			Key:    r.Name,
			ISO:    r.ISO,
			Label:  localizedRegionName(r.ISO, r.Name),
			Tracks: tracks,
		})
	}
	for _, src := range []Source{Qobuz, Tidal, Deezer} {
		if list := tc.BySource[src]; len(list) > 0 {
			tabs = append(tabs, TopChartTab{
				Key:      "p:" + string(src),
				Label:    src.String(),
				IsSource: true,
				Source:   src,
				Tracks:   list,
			})
		}
	}
	return tabs
}

func (tc TopCharts) DefaultTabIndex() int {
	tabs := tc.Tabs()
	if tc.MyRegion != "" {
		for i, tab := range tabs {
			if !tab.IsSource && tab.Key == tc.MyRegion {
				return i
			}
		}
	}
	return 0
}

func normalizeTopTracks(raw []Track, fallbackSource Source) []Track {
	if len(raw) == 0 {
		return nil
	}
	tracks := make([]Track, 0, len(raw))
	for _, track := range raw {
		if track.ID == "" {
			continue
		}
		src := track.Source
		if src == "" {
			src = SourceForURL(track.URL)
		}
		if src == "" {
			src = fallbackSource
		}
		if src != Deezer && src != Qobuz && src != Tidal {
			continue
		}
		setTrackSource(&track, src)
		tracks = append(tracks, track)
	}
	return tracks
}

func (c *Client) TopCharts(ctx context.Context) (TopCharts, error) {
	type topChartsPayload struct {
		Paises      []TopRegion        `json:"paises"`
		TuPais      string             `json:"tuPais"`
		Tops        map[string][]Track `json:"tops"`
		Plataformas map[string][]Track `json:"plataformas"`
		Items       []Track            `json:"items"`
		UpdatedAt   int64              `json:"updated_at"`
	}
	var out topChartsPayload
	for _, path := range []string{"/api/top/web", "/api/top"} {
		var attempt topChartsPayload
		if err := c.json(ctx, mainURL, http.MethodGet, path, path, nil, "", nil, &attempt); err != nil {
			if path == "/api/top" || !mayFallback(ctx, err) {
				return TopCharts{}, err
			}
			continue
		}
		out = attempt
		break
	}
	charts := TopCharts{
		Regions:   out.Paises,
		MyRegion:  strings.TrimSpace(out.TuPais),
		ByRegion:  make(map[string][]Track, len(out.Tops)+1),
		BySource:  make(map[Source][]Track, len(out.Plataformas)),
		UpdatedAt: out.UpdatedAt,
	}
	for key, list := range out.Tops {
		if normalized := normalizeTopTracks(list, ""); len(normalized) > 0 {
			charts.ByRegion[key] = normalized
		}
	}
	if len(out.Items) > 0 {
		if normalized := normalizeTopTracks(out.Items, ""); len(normalized) > 0 {
			charts.ByRegion["global"] = append(charts.ByRegion["global"], normalized...)
		}
	}
	for key, list := range out.Plataformas {
		src := Source(strings.ToLower(strings.TrimSpace(key)))
		if src != Deezer && src != Qobuz && src != Tidal {
			continue
		}
		if normalized := normalizeTopTracks(list, src); len(normalized) > 0 {
			charts.BySource[src] = normalized
		}
	}
	return charts, nil
}

func (c *Client) Top(ctx context.Context) ([]Track, error) {
	charts, err := c.TopCharts(ctx)
	if err != nil {
		return nil, err
	}
	return charts.ByRegion["global"], nil
}

var sourceDomains = []struct {
	source  Source
	domains []string
}{
	{Qobuz, []string{"qobuz.com"}},
	{Tidal, []string{"tidal.com", "tidal.link"}},
	{Deezer, []string{"deezer.com", "deezer.page.link", "dzr.page.link"}},
}

func SourceForURL(raw string) Source {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, entry := range sourceDomains {
		for _, domain := range entry.domains {
			if host == domain || strings.HasSuffix(host, "."+domain) {
				return entry.source
			}
		}
	}
	return ""
}

type URLKind uint8

const (
	URLUnknown URLKind = iota
	URLTrack
	URLAlbum
	URLUnsupportedAlbum
)

type URLTarget struct {
	Kind    URLKind
	Source  Source
	AlbumID ID
}

// ClassifyURL inspects a Qobuz, TIDAL, or Deezer URL and reports whether it
// points to a track, a supported album (Qobuz/TIDAL), or an unsupported album (Deezer).
func ClassifyURL(raw string) URLTarget {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		return URLTarget{}
	}
	source := SourceForURL(raw)
	if source == "" {
		return URLTarget{}
	}
	switch source {
	case Qobuz:
		if !hasPathSegment(raw, "track") {
			if id, err := AlbumID(raw); err == nil {
				return URLTarget{Kind: URLAlbum, Source: Qobuz, AlbumID: id}
			}
		}
	case Tidal:
		if !hasPathSegment(raw, "track") {
			if id, err := TidalAlbumID(raw); err == nil {
				return URLTarget{Kind: URLAlbum, Source: Tidal, AlbumID: id}
			}
		}
	case Deezer:
		if hasPathSegment(raw, "album") && !hasPathSegment(raw, "track") {
			return URLTarget{Kind: URLUnsupportedAlbum, Source: Deezer}
		}
	}
	return URLTarget{Kind: URLTrack, Source: source}
}

func hasPathSegment(raw, want string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	for seg := range strings.SplitSeq(strings.Trim(u.Path, "/"), "/") {
		if strings.EqualFold(seg, want) {
			return true
		}
	}
	return false
}

func AlbumID(input string) (ID, error) {
	input = strings.TrimSpace(input)
	if !strings.Contains(input, "://") && input != "" && !strings.ContainsAny(input, "/?# \t\r\n") {
		return ID(input), nil
	}
	u, err := url.Parse(input)
	if err == nil && SourceForURL(input) == Qobuz {
		segments := strings.Split(strings.Trim(u.Path, "/"), "/")
		for _, part := range segments[:len(segments)-1] {
			if strings.EqualFold(part, "album") {
				return ID(segments[len(segments)-1]), nil
			}
		}
	}
	return "", i18n.Error("please enter a Qobuz album URL", "请输入 Qobuz 专辑链接")
}

func TidalAlbumID(input string) (ID, error) {
	input = strings.TrimSpace(input)
	if !strings.Contains(input, "://") && input != "" && !strings.ContainsAny(input, "/?# \t") {
		if _, err := strconv.ParseUint(input, 10, 64); err == nil {
			return ID(input), nil
		}
		return "", i18n.Error("please enter a TIDAL album URL", "请输入 TIDAL 专辑链接")
	}
	u, err := url.Parse(input)
	if err == nil && SourceForURL(input) == Tidal {
		segments := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i := 0; i < len(segments)-1; i++ {
			if strings.EqualFold(segments[i], "album") {
				var candidate string
				for _, part := range segments[i+1:] {
					lower := strings.ToLower(part)
					if lower == "u" || lower == "track" || lower == "video" || lower == "playlist" {
						break
					}
					if _, err := strconv.ParseUint(part, 10, 64); err == nil {
						candidate = part
					}
				}
				if candidate != "" {
					return ID(candidate), nil
				}
			}
		}
	}
	return "", i18n.Error("please enter a TIDAL album URL", "请输入 TIDAL 专辑链接")
}
