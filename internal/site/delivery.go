package site

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"flacdownloader/internal/i18n"
)

const (
	coverTimeout        = 25 * time.Second
	previewCoverTimeout = 10 * time.Second
	maxCover            = 8 << 20
)

type Asset struct {
	URL       string   `json:"u"`
	Name      string   `json:"n"`
	Size      int64    `json:"s"`
	Key       string   `json:"k"`
	Format    string   `json:"fmt"`
	Metadata  Metadata `json:"m"`
	Quality   ID       `json:"q"`
	TagFormat string   `json:"tagfmt"`
	Origin    string   `json:"origin"`
}

func (a *Asset) UnmarshalJSON(data []byte) error {
	var raw struct {
		URL       flexText  `json:"u"`
		Name      flexText  `json:"n"`
		Size      flexInt64 `json:"s"`
		Key       flexText  `json:"k"`
		Format    flexText  `json:"fmt"`
		Metadata  Metadata  `json:"m"`
		Quality   flexText  `json:"q"`
		TagFormat flexText  `json:"tagfmt"`
		Origin    flexText  `json:"origin"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*a = Asset{
		URL:       string(raw.URL),
		Name:      string(raw.Name),
		Size:      int64(raw.Size),
		Key:       string(raw.Key),
		Format:    string(raw.Format),
		Metadata:  raw.Metadata,
		Quality:   ID(raw.Quality),
		TagFormat: string(raw.TagFormat),
		Origin:    string(raw.Origin),
	}
	return nil
}

type Job struct {
	Status     string    `json:"status"`
	File       string    `json:"file"`
	Filename   string    `json:"filename"`
	PrettyName string    `json:"pretty_name"`
	Size       int64     `json:"size_bytes"`
	Quality    ID        `json:"quality"`
	Error      string    `json:"error"`
	ErrorType  string    `json:"error_type"`
	Message    string    `json:"message"`
	Metadata   Metadata  `json:"m"`
	Progress   tagNumber `json:"progress"`
	Mirror     *struct {
		Phase   string `json:"fase"`
		Quality ID     `json:"calidad"`
		Attempt int    `json:"try"`
		Total   int    `json:"total"`
	} `json:"mirror"`
}

func (j Job) Object() string { return first(j.File, j.Filename) }
func (j Job) Name() string   { return first(j.PrettyName, j.Object()) }

func assetParams(t Track, f Format, album bool) map[string]any {
	number := func(n int) any {
		if n > 0 {
			return n
		}
		return ""
	}
	p := map[string]any{
		"url": t.URL, "title": t.Title, "artist": t.Artist, "album": t.Album, "cover": t.Cover,
		"date": first(t.Date, t.ReleaseDate), "trackNumber": number(t.TrackNumber), "discNumber": number(t.DiscNumber),
		"isrc": t.ISRC, "barcode": t.Barcode, "copyright": t.Copyright, "version": t.Version,
		"duration": (t.DurationMS + 500) / 1000, "explicit": t.Explicit, "formatId": string(f.ID),
	}
	if t.Source == Tidal {
		p["id"] = t.ID.wire()
		return p
	}
	p["formatId"] = f.ID.wire()
	p["albumArtist"], p["discTotal"], p["trackTotal"] = t.AlbumArtist, number(t.DiscTotal), number(t.TrackTotal)
	p["genre"], p["label"], p["composer"], p["work"] = t.Genre, t.Label, t.Composer, t.Work
	if album {
		p["fuente"] = "album"
	}
	return p
}

func protectedError(err error) error {
	var h *HTTPError
	if errors.As(err, &h) && h.Status == http.StatusUnauthorized && !h.Challenged && !errors.Is(err, ErrCredential) {
		return i18n.Errorf("%w (%w)", "%w（%w）", ErrCredential, err)
	}
	return err
}

func (c *Client) Asset(ctx context.Context, permit Permit, track Track, format Format, album bool) (Asset, error) {
	var out Asset
	var path string
	var params any
	switch track.Source {
	case Deezer:
		path = "/asset"
		params = map[string]any{
			"url":             track.URL,
			"title":           track.Title,
			"artist":          track.Artist,
			"format":          string(format.ID),
			"accept_fallback": false,
		}
	case Qobuz, Tidal:
		path = "/" + string(track.Source) + "-asset"
		params = assetParams(track, format, album)
	default:
		return out, ErrDelivery
	}
	err := c.json(ctx, mainURL, http.MethodPost, path, path, nil, permit.Token, params, &out)
	if err != nil {
		return out, protectedError(err)
	}
	u, err := url.Parse(out.URL)
	if err != nil || !validHTTPS(u) || out.Name == "" {
		return Asset{}, ErrDelivery
	}
	if track.Source == Deezer {
		key, err := hex.DecodeString(out.Key)
		if err != nil || len(key) < 1 || len(key) > 56 {
			return Asset{}, ErrDelivery
		}
	}
	return out, nil
}

func (c *Client) Queue(ctx context.Context, permit Permit, track Track, format Format) (ID, error) {
	var out struct {
		ID    ID `json:"id"`
		JobID ID `json:"job_id"`
	}
	path := "/api/" + string(track.Source) + "/queue"
	var params any = assetParams(track, format, false)
	switch track.Source {
	case Deezer:
		path = "/download"
		params = map[string]string{"url": track.URL, "title": track.Title, "artist": track.Artist, "format": string(format.ID)}
	case Qobuz, Tidal:
	default:
		return "", i18n.Error("unrecognized download source", "无法识别下载来源")
	}
	err := protectedError(c.json(ctx, mainURL, http.MethodPost, path, path, nil, permit.Token, params, &out))
	if err != nil {
		if unsent, ok := errors.AsType[unsentError](err); ok {
			return "", unsent.err
		}
		var h *HTTPError
		if errors.Is(err, ErrCredential) || (errors.As(err, &h) && (h.Challenged || h.Status >= 400 && h.Status < 500)) {
			return "", err
		}
		return "", i18n.Errorf("%w (%w); the site may have received the job", "%w（%w），站点可能已收到任务", ErrUncertain, err)
	}
	if out.JobID != "" {
		return out.JobID, nil
	}
	if out.ID != "" {
		return out.ID, nil
	}
	return "", i18n.Errorf("%w; site did not return a job ID", "%w，站点未返回任务编号", ErrUncertain)
}

func (c *Client) Job(ctx context.Context, source Source, id ID) (Job, error) {
	var job Job
	endpoint := "/api/" + string(source) + "/jobs/"
	if source == Deezer {
		endpoint = "/status/"
	}
	err := c.json(ctx, mainURL, http.MethodGet, endpoint+"{id}", endpoint+url.PathEscape(string(id)), nil, "", nil, &job)
	return job, err
}

func JobLocation(source Source, job Job) (string, error) {
	file := job.Object()
	if file == "" || file == "." || file == ".." || strings.ContainsAny(file, "/\\\x00") {
		return "", i18n.Error("queue did not provide a valid output filename", "队列未提供可用成品名")
	}
	prefix := "/" + string(source) + "/files/"
	if source == Deezer {
		prefix = "/file/"
	}
	return filesURL + prefix + url.PathEscape(file) + "?" + (url.Values{"name": {job.Name()}}).Encode(), nil
}

func Proxy(location string) string {
	return filesURL + "/cdn?" + (url.Values{"url": {location}}).Encode()
}

func IsProxy(location string) bool { return strings.HasPrefix(location, filesURL+"/cdn?") }

type Receipt struct {
	OK        bool   `json:"ok"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Quality   string `json:"quality"`
	Filename  string `json:"filename"`
	Size      int64  `json:"size"`
	Origin    string `json:"origin,omitempty"`
	Transport string `json:"transporte,omitempty"`
	From      string `json:"fuente,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (c *Client) Done(ctx context.Context, source Source, id ID, receipt Receipt) error {
	path := "/" + string(source) + "-asset-done"
	var body any = receipt
	if source == Deezer {
		if id == "" {
			path = "/asset-done"
		} else {
			path = "/api/deezer/download-done"
			body = map[string]any{"job_id": id, "ok": receipt.OK}
		}
	}
	return c.json(ctx, mainURL, http.MethodPost, path, path, nil, "", body, nil)
}

func isDirectCoverHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case "static.qobuz.com", "resources.tidal.com", "cdn-images.dzcdn.net", "e-cdns-images.dzcdn.net":
		return true
	default:
		return false
	}
}

// PreviewCover fetches a cover thumbnail for terminal preview. For known public
// streaming CDNs it connects directly via HTTP/2 without consuming the site API
// request_interval_ms rate-limit budget, falling back to the site /cover proxy
// only on transient transport/upstream failures.
func (c *Client) PreviewCover(ctx context.Context, location string) ([]byte, error) {
	u, err := url.Parse(location)
	if err != nil || !validHTTPS(u) {
		return nil, i18n.Error("invalid cover URL", "封面地址无效")
	}
	if !isDirectCoverHost(u.Hostname()) {
		return c.Cover(ctx, location)
	}
	host := budgetHost(u.Hostname())
	if c.isCooled(host) {
		return c.Cover(ctx, location)
	}
	reqCtx, cancel := context.WithTimeout(ctx, previewCoverTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, location, nil)
	if err != nil {
		return nil, i18n.Error("invalid cover URL", "封面地址无效")
	}
	req.Header.Set("Accept", "image/*")
	resp, err := c.http.Do(req)
	if err == nil {
		if resp.StatusCode == http.StatusTooManyRequests {
			c.rateLimited(host, resp.Header.Get("Retry-After"))
		}
		body, readErr := readValidCoverBody(resp)
		_ = resp.Body.Close()
		if readErr == nil {
			return body, nil
		}
		// Do not waste a /cover fallback on definitive 404/410 misses.
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			return nil, readErr
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return c.Cover(ctx, location)
}

func readValidCoverBody(resp *http.Response) ([]byte, error) {
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
		return nil, &HTTPError{Status: resp.StatusCode, Endpoint: "/cover"}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCover+1))
	if err != nil || len(body) == 0 || len(body) > maxCover {
		return nil, i18n.Error("failed to fetch a cover image of valid size", "未取得有效大小的封面图像")
	}
	return body, nil
}

func (c *Client) Cover(ctx context.Context, location string) ([]byte, error) {
	u, err := url.Parse(location)
	if err != nil || !validHTTPS(u) {
		return nil, i18n.Error("invalid cover URL", "封面地址无效")
	}
	ctx, cancel := context.WithTimeout(ctx, coverTimeout)
	defer cancel()
	resp, err := c.media(ctx, mainURL+"/cover?"+(url.Values{"url": {location}}).Encode(), nil, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return readValidCoverBody(resp)
}
