package download

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"flacdownloader/internal/config"
	"flacdownloader/internal/metadata"
	"flacdownloader/internal/site"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

type listener struct {
	yes    bool
	paths  []string
	events []Event
}

func (c *listener) Progress(event Event) { c.events = append(c.events, event) }

func (c *listener) Overwrite(_ context.Context, path string) (bool, error) {
	c.paths = append(c.paths, path)
	return c.yes, nil
}

func response(status int, headers http.Header, data []byte, length int64) *http.Response {
	return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: length}
}

func jsonResponse(status int, payload string) *http.Response {
	return response(status, nil, []byte(payload), int64(len(payload)))
}

func fixture(t *testing.T) []byte {
	t.Helper()
	sample, err := os.ReadFile("../metadata/testdata/silence.flac")
	if err != nil {
		t.Fatal(err)
	}
	return sample
}

func exampleTask(source site.Source) Task {
	return Task{
		Track:  site.Track{Source: source, ID: "12", URL: "https://listen.example/track/12", Title: "曲名", Artist: "Art"},
		Format: site.Format{ID: "6", Label: "FLAC"},
	}
}

func testManager(t *testing.T, callback transport) *Manager {
	t.Helper()
	now := time.Now().Add(time.Minute).Unix()
	cfg := config.Defaults()
	cfg.FDSP = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(now, 10)+":192.0.2.1:example")) + ".fake"
	base := t.TempDir()
	return &Manager{Site: site.New(&http.Client{Transport: callback}, 0), Cfg: cfg,
		StateDir: filepath.Join(base, "state"), OutputDir: filepath.Join(base, "output")}
}

func TestQobuzDownloadResumesAndPreservesExistingFile(t *testing.T) {
	sample := fixture(t)
	const location = "https://media.example/file?signature=fictional"
	asset := fmt.Sprintf(`{"u":%q,"n":"Art - 曲名.flac","q":"FLAC CD","s":%d,"m":{"title":"已标记"}}`, location, len(sample))
	partSize := len(sample) / 2
	mediaRequests, acked := 0, 0
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prepare":
			return jsonResponse(200, `{"t":"permit","quedan":8}`), nil
		case "/qobuz-asset":
			if r.Header.Get("X-DL-Token") != "permit" {
				t.Fatal("missing permit")
			}
			return jsonResponse(200, asset), nil
		case "/file":
			if r.URL.String() != location {
				t.Fatal(r.URL)
			}
			mediaRequests++
			h := http.Header{"Etag": {`"stable"`}}
			if mediaRequests == 1 {
				if r.Header.Get("Range") != "" {
					t.Fatal("unexpected initial range")
				}
				return response(200, h, sample[:partSize], int64(len(sample))), nil
			}
			if mediaRequests == 2 {
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", partSize) || r.Header.Get("If-Range") != `"stable"` {
					t.Fatal(r.Header)
				}
				h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", partSize, len(sample)-1, len(sample)))
				return response(206, h, sample[partSize:], int64(len(sample)-partSize)), nil
			}
			return response(200, h, sample, int64(len(sample))), nil
		case "/qobuz-asset-done":
			acked++
			return jsonResponse(204, ""), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	task := exampleTask(site.Qobuz)
	obs := &listener{}
	got, err := m.Download(t.Context(), task, obs)
	if err != nil || got.Skipped || filepath.Base(got.Path) != "Art - 曲名.flac" || mediaRequests != 2 || acked != 1 {
		t.Fatalf("got %+v, err %v, media %d, ack %d", got, err, mediaRequests, acked)
	}
	var received int64
	for _, event := range obs.events {
		received += event.Received
	}
	if received != int64(len(sample)) {
		t.Fatalf("speed accounting counted %d bytes, want %d including the resumed request", received, len(sample))
	}
	tagged, err := os.ReadFile(got.Path)
	if err != nil || !bytes.Contains(tagged, []byte("TITLE=已标记")) {
		t.Fatalf("saved tags invalid: %v", err)
	}
	if ext, err := metadata.Detect(bytes.NewReader(tagged)); err != nil || ext != ".flac" {
		t.Fatalf("%q %v", ext, err)
	}
	skip := &listener{}
	skipped, err := m.Download(t.Context(), task, skip)
	if err != nil || !skipped.Skipped || mediaRequests != 2 || len(skip.paths) != 1 {
		t.Fatalf("got %+v, err %v, media %d, prompts %v", skipped, err, mediaRequests, skip.paths)
	}
	preserved, err := os.ReadFile(got.Path)
	if err != nil || !bytes.Equal(preserved, tagged) {
		t.Fatal("skip modified existing file")
	}
	if err := os.WriteFile(got.Path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	overwrite := &listener{yes: true}
	again, err := m.Download(t.Context(), task, overwrite)
	if err != nil || again.Skipped || mediaRequests != 3 || len(overwrite.paths) != 1 {
		t.Fatalf("got %+v, err %v, media %d, prompts %v", again, err, mediaRequests, overwrite.paths)
	}
	updated, err := os.ReadFile(got.Path)
	if err != nil || !bytes.Equal(updated, tagged) {
		t.Fatal("overwrite failed")
	}
}

func TestCanceledTransferKeepsPartialAndCanResume(t *testing.T) {
	sample := fixture(t)
	partSize := len(sample) / 2
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	requests := 0
	manager := testManager(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prepare":
			return jsonResponse(200, `{"t":"permit"}`), nil
		case "/qobuz-asset":
			return jsonResponse(200, fmt.Sprintf(`{"u":"https://media.example/audio","n":"Title.flac","s":%d}`, len(sample))), nil
		case "/audio":
			requests++
			headers := http.Header{"Etag": {`"stable"`}}
			if requests == 1 {
				resp := response(200, headers, nil, int64(len(sample)))
				resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(sample[:partSize]), readFunc(func([]byte) (int, error) {
					cancel()
					return 0, r.Context().Err()
				})))
				return resp, nil
			}
			if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", partSize) {
				t.Fatalf("resume request did not use preserved bytes: %v", r.Header)
			}
			headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", partSize, len(sample)-1, len(sample)))
			return response(206, headers, sample[partSize:], int64(len(sample)-partSize)), nil
		case "/qobuz-asset-done":
			return jsonResponse(204, ""), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	task := exampleTask(site.Qobuz)
	if _, err := manager.Download(ctx, task, &listener{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel returned %v", err)
	}
	parts, err := filepath.Glob(filepath.Join(manager.OutputDir, ".flacdownloader-*.part"))
	if err != nil || len(parts) != 1 {
		t.Fatalf("partial file was lost: %v %v", parts, err)
	}
	data, err := os.ReadFile(parts[0])
	if err != nil || !bytes.Equal(data, sample[:partSize]) {
		t.Fatalf("partial file was changed: %d bytes, %v", len(data), err)
	}
	results, err := manager.Download(t.Context(), task, &listener{})
	if err != nil || results.Path == "" || requests != 2 {
		t.Fatalf("resume result %+v, requests %d, err %v", results, requests, err)
	}
}

func TestDeezerQueueResumesWithoutNewGrant(t *testing.T) {
	sample := fixture(t)
	submits := 0
	polls := 0
	rateLimited := true
	request := transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prepare":
			return jsonResponse(200, `{"t":"permit"}`), nil
		case "/asset":
			return jsonResponse(503, ""), nil
		case "/download":
			submits++
			return jsonResponse(200, `{"job_id":"q1"}`), nil
		case "/status/q1":
			polls++
			if rateLimited {
				return jsonResponse(429, ""), nil
			}
			return jsonResponse(200, fmt.Sprintf(`{"status":"done","filename":"temp.flac","pretty_name":"Track.flac","quality":"FLAC","size_bytes":%d}`, len(sample))), nil
		case "/file/temp.flac":
			if r.URL.Query().Get("name") != "Track.flac" {
				t.Fatal(r.URL)
			}
			return response(200, nil, sample, int64(len(sample))), nil
		case "/api/deezer/download-done":
			return jsonResponse(204, ""), nil
		default:
			t.Fatal(r.URL)
			return nil, nil
		}
	})
	m := testManager(t, request)
	task := exampleTask(site.Deezer)
	task.Format.ID = "flac"
	if _, err := m.Download(t.Context(), task, &listener{}); err == nil {
		t.Fatal("expected site cooldown")
	}
	rateLimited = false
	m.Cfg.FDSP = ""
	// Restarting the process uses a new client but the existing filesystem checkpoint.
	m.Site = site.New(&http.Client{Transport: request}, 0)
	got, err := m.Download(t.Context(), task, &listener{})
	if err != nil || filepath.Base(got.Path) != "Art - 曲名.flac" || submits != 1 || polls != 2 || got.Warning != "" {
		t.Fatalf("got %+v, err %v, submits %d, polls %d", got, err, submits, polls)
	}
}

func TestAmbiguousQueueIsNotSubmittedAgain(t *testing.T) {
	submits := 0
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/prepare" {
			return jsonResponse(200, `{"t":"permit"}`), nil
		}
		if r.URL.Path == "/asset" {
			return jsonResponse(503, ""), nil
		}
		if r.URL.Path != "/download" {
			t.Fatal(r.URL)
		}
		submits++
		return nil, errors.New("connection closed after body")
	})
	task := exampleTask(site.Deezer)
	for range 2 {
		if _, err := m.Download(t.Context(), task, &listener{}); !errors.Is(err, site.ErrUncertain) {
			t.Fatal(err)
		}
	}
	if submits != 1 {
		t.Fatalf("got %d submissions", submits)
	}
}

func largeFLACFixture(t *testing.T) []byte {
	t.Helper()
	base := fixture(t)
	tmp := filepath.Join(t.TempDir(), "large.flac")
	f, err := os.Create(tmp)
	if err != nil {
		t.Fatal(err)
	}
	err = metadata.Write(t.Context(), bytes.NewReader(base), f, ".flac",
		site.Metadata{Title: strings.Repeat("x", 2600)}, metadata.Cover{})
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) <= deezerChunkSize {
		t.Fatalf("fixture too small for Blowfish chunk encryption: %d", len(data))
	}
	return data
}

func TestDeezerDirectDownloadsDecryptsAndReportsAssetDone(t *testing.T) {
	plain := largeFLACFixture(t)
	const keyHex = "0123456789abcdef0123456789abcdef"
	const mediaURL = "https://e-cdns-proxy-a.dzcdn.net/mobile/1/example?exp=1"
	encrypted := encryptDeezerBytes(t, plain, keyHex)
	if bytes.HasPrefix(encrypted, []byte("fLaC")) {
		t.Fatal("encrypted stream still starts with fLaC")
	}

	var doneBody map[string]any
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prepare":
			return jsonResponse(200, `{"t":"permit"}`), nil
		case "/asset":
			if r.Header.Get("X-DL-Token") != "permit" {
				t.Fatalf("missing token: %q", r.Header.Get("X-DL-Token"))
			}
			return jsonResponse(200, fmt.Sprintf(
				`{"u":%q,"k":%q,"n":"Art - 曲名.flac","q":"FLAC","fmt":"flac","s":%d,"m":{"title":"Tagged","artist":"Art","source_id":"12"}}`,
				mediaURL, keyHex, len(encrypted),
			)), nil
		case "/cdn":
			if r.URL.Host != "dl.flacdownloader.com" || r.URL.Query().Get("url") != mediaURL {
				t.Fatalf("unexpected proxy URL: %s", r.URL)
			}
			return response(200, http.Header{"Etag": {`"dz1"`}}, encrypted, int64(len(encrypted))), nil
		case "/asset-done":
			if err := json.NewDecoder(r.Body).Decode(&doneBody); err != nil {
				t.Fatal(err)
			}
			return jsonResponse(204, ""), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL)
			return nil, nil
		}
	})
	task := exampleTask(site.Deezer)
	task.Format = site.Format{ID: "flac", Label: "FLAC"}
	got, err := m.Download(t.Context(), task, &listener{})
	if err != nil {
		t.Fatalf("Deezer direct download failed: %v", err)
	}
	if filepath.Base(got.Path) != "Art - 曲名.flac" || got.Warning != "" {
		t.Fatalf("got %+v", got)
	}
	f, err := os.Open(got.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if ext, err := metadata.Detect(f); err != nil || ext != ".flac" {
		t.Fatalf("decrypted output is not valid FLAC: ext=%q err=%v", ext, err)
	}
	if doneBody["ok"] != true || doneBody["url"] != "https://www.deezer.com/track/12" ||
		doneBody["title"] != "Tagged" || doneBody["quality"] != "FLAC" || doneBody["filename"] != "Art - 曲名.flac" {
		t.Fatalf("unexpected /asset-done payload: %v", doneBody)
	}
	// Verify no leftover .part or .tmp staging files remain.
	leftovers, _ := filepath.Glob(filepath.Join(m.OutputDir, ".flacdownloader-*"))
	if len(leftovers) != 0 {
		t.Fatalf("leftover staging files: %v", leftovers)
	}
}

func TestDeezerDirect409StopsWithoutQueueFallback(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantCode string
	}{
		{"flac unavailable", `{"error":"flac_unavailable"}`, "flac_unavailable"},
		{"quality unavailable", `{"error":"quality_unavailable","asked":"flac","available":"mp3_320"}`, "quality_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queueCalls := 0
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/prepare":
					return jsonResponse(200, `{"t":"permit"}`), nil
				case "/asset":
					return jsonResponse(409, tc.body), nil
				case "/download":
					queueCalls++
					return jsonResponse(200, `{"job_id":"should-not-run"}`), nil
				default:
					t.Fatalf("unexpected request: %s", r.URL)
					return nil, nil
				}
			})
			task := exampleTask(site.Deezer)
			task.Format = site.Format{ID: "flac", Label: "FLAC"}
			_, err := m.Download(t.Context(), task, &listener{})
			var h *site.HTTPError
			if !errors.As(err, &h) || h.Status != 409 || h.Code != tc.wantCode {
				t.Fatalf("got err=%v, want 409 %s", err, tc.wantCode)
			}
			if queueCalls != 0 {
				t.Fatalf("409 %s fell back to queue %d times", tc.wantCode, queueCalls)
			}
		})
	}
}

func TestDeezerDirectCorruptFallsBackToQueueAndReportsFailedTransfer(t *testing.T) {
	const keyHex = "0123456789abcdef0123456789abcdef"
	const mediaURL = "https://e-cdns-proxy-a.dzcdn.net/mobile/1/corrupt"
	garbage := bytes.Repeat([]byte("not-audio!"), 300)
	var reportedOK *bool
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prepare":
			return jsonResponse(200, `{"t":"permit"}`), nil
		case "/asset":
			return jsonResponse(200, fmt.Sprintf(`{"u":%q,"k":%q,"n":"Track.flac","q":"FLAC","s":%d}`, mediaURL, keyHex, len(garbage))), nil
		case "/cdn":
			return response(200, nil, garbage, int64(len(garbage))), nil
		case "/download":
			return jsonResponse(200, `{"job_id":"q9"}`), nil
		case "/status/q9":
			return jsonResponse(200, `{"status":"done","filename":"q9.flac","pretty_name":"Track.flac","size_bytes":165}`), nil
		case "/file/q9.flac":
			return response(502, nil, nil, 0), nil
		case "/api/deezer/download-done":
			var body struct {
				JobID string `json:"job_id"`
				OK    bool   `json:"ok"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.JobID != "q9" {
				t.Fatalf("job_id = %q", body.JobID)
			}
			reportedOK = &body.OK
			return jsonResponse(204, ""), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL)
			return nil, nil
		}
	})
	task := exampleTask(site.Deezer)
	task.Format = site.Format{ID: "flac", Label: "FLAC"}
	if _, err := m.Download(t.Context(), task, &listener{}); err == nil {
		t.Fatal("expected queue transfer failure")
	}
	if reportedOK == nil || *reportedOK {
		t.Fatalf("expected /api/deezer/download-done ok=false, got %v", reportedOK)
	}
}

func TestNamesAndConflictBoundaries(t *testing.T) {
	task := exampleTask(site.Qobuz)
	task.Album = &site.Album{ID: "album-id", Title: " A/B ", Artist: "艺术家"}
	task.Track.Title, task.Track.Version, task.Track.TrackNumber, task.Track.DiscNumber, task.Track.DiscTotal = "Song", "Live", 3, 2, 2
	got := targetName(task, "upstream.flac", ".flac")
	want := filepath.Join("艺术家 - A_B", "2-03. Art - Song (Live).flac")
	if got != want {
		t.Fatalf("%q != %q", got, want)
	}
	task.Album = nil
	for _, tc := range []struct{ input, want string }{
		{"../AUX.flac", ".._AUX.flac"},
		{"NUL.mp3", "_NUL.mp3"},
		{"a/b:曲.mp3", "a_b_曲.mp3"},
	} {
		if got := targetName(task, tc.input, filepath.Ext(tc.input)); got != tc.want {
			t.Errorf("%q != %q", got, tc.want)
		}
	}
	if got := targetName(task, strings.Repeat("🎹", 200), ".flac"); len(got) > 255 || !utf8.ValidString(got) {
		t.Fatal("unportable truncation")
	}
	out := t.TempDir()
	root, err := os.OpenRoot(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile("stage", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("final", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := root.Lstat("final")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename("final", "other"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("final", []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	obs := &listener{}
	if err := publish(t.Context(), obs, root, out, "stage", "final", first); !errors.Is(err, errSkip) {
		t.Fatal(err)
	}
	v, err := root.ReadFile("final")
	if err != nil || string(v) != "changed" || len(obs.paths) != 1 {
		t.Fatalf("%q %v %v", v, err, obs.paths)
	}
}

func TestTemplateNamingAndEmptyFields(t *testing.T) {
	t.Run("single track omits dangling separators for missing fields", func(t *testing.T) {
		task := Task{
			Track: site.Track{
				Source:      site.Deezer,
				ID:          "1",
				Artist:      "taylor swift",
				Title:       "",
				ReleaseDate: "2014-10-27",
			},
			Format: site.Format{ID: "mp3_320", Label: "MP3 320"},
		}
		if got := targetNameWithTemplates(task, "", ".mp3", "%artist-%year-%album", ""); got != "taylor swift-2014.mp3" {
			t.Fatalf("trailing empty var = %q, want %q", got, "taylor swift-2014.mp3")
		}
		task.Track.Title = "Blank Space"
		task.Track.ReleaseDate = ""
		if got := targetNameWithTemplates(task, "", ".mp3", "%artist-%year-%title", ""); got != "taylor swift-Blank Space.mp3" {
			t.Fatalf("middle empty var = %q, want %q", got, "taylor swift-Blank Space.mp3")
		}
		if got := targetNameWithTemplates(task, "", ".mp3", "%track. %artist - %title (%year)", ""); got != "taylor swift - Blank Space.mp3" {
			t.Fatalf("leading empty var and brackets = %q", got)
		}
	})

	t.Run("album nested folders and multi-disc track number", func(t *testing.T) {
		task := Task{
			Track: site.Track{
				Source:      site.Qobuz,
				ID:          "2",
				Artist:      "Taylor Swift",
				Title:       "Style",
				TrackNumber: 3,
				DiscNumber:  2,
				DiscTotal:   2,
			},
			Album: &site.Album{
				ID:     "alb",
				Artist: "Taylor Swift",
				Title:  "1989",
				Year:   "2014",
			},
			Format: site.Format{ID: "6", Label: "FLAC CD"},
		}
		got1 := targetNameWithTemplates(task, "", ".flac", "", "%artist-%album-%year/%track.%title")
		want1 := filepath.Join("Taylor Swift-1989-2014", "2-03.Style.flac")
		if got1 != want1 {
			t.Fatalf("flat album template = %q, want %q", got1, want1)
		}
		got2 := targetNameWithTemplates(task, "", ".flac", "", "%artist/%album/%track. %title")
		want2 := filepath.Join("Taylor Swift", "1989", "2-03. Style.flac")
		if got2 != want2 {
			t.Fatalf("nested album template = %q, want %q", got2, want2)
		}
		// Missing year folder segment is skipped cleanly.
		task.Album.Year = ""
		got3 := targetNameWithTemplates(task, "", ".flac", "", "%artist/%year/%album/%track. %title")
		if got3 != want2 {
			t.Fatalf("empty folder segment = %q, want %q", got3, want2)
		}
	})
}

func TestCleanStaleCheckpoints(t *testing.T) {
	stateDir := t.TempDir()
	dlDir := filepath.Join(stateDir, "downloads")
	if err := os.MkdirAll(dlDir, 0700); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-40 * 24 * time.Hour)

	staleJSON := filepath.Join(dlDir, "stale.json")
	staleLock := filepath.Join(dlDir, "stale.lock")
	freshJSON := filepath.Join(dlDir, "fresh.json")
	lockedJSON := filepath.Join(dlDir, "locked.json")
	lockedLock := filepath.Join(dlDir, "locked.lock")
	for _, p := range []string{staleJSON, staleLock, freshJSON, lockedJSON, lockedLock} {
		if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{staleJSON, staleLock, lockedJSON, lockedLock} {
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	// Hold lock on locked.lock to simulate an active download.
	lf, err := os.OpenFile(lockedLock, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lf.Close() }()
	if err := lock(lf); err != nil {
		t.Fatal(err)
	}

	removed, err := CleanStaleCheckpoints(stateDir, DefaultStaleCheckpointAge)
	if err != nil || removed != 1 {
		t.Fatalf("CleanStaleCheckpoints = (%d, %v), want (1, nil)", removed, err)
	}
	if _, err := os.Stat(staleJSON); !os.IsNotExist(err) {
		t.Fatalf("stale checkpoint should be removed, err=%v", err)
	}
	if _, err := os.Stat(freshJSON); err != nil {
		t.Fatalf("fresh checkpoint should remain: %v", err)
	}
	if _, err := os.Stat(lockedJSON); err != nil {
		t.Fatalf("locked checkpoint should remain: %v", err)
	}
}

func TestCleanStaleCheckpointsRemovesOrphanPartSafely(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	outDir := filepath.Join(base, "out")
	dlDir := filepath.Join(stateDir, "downloads")
	if err := os.MkdirAll(dlDir, 0700); err != nil {
		t.Fatal(err)
	}
	albumDir := filepath.Join(outDir, "Artist - Album")
	if err := os.MkdirAll(albumDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Legitimate stale checkpoint pointing to its own .part file inside outDir.
	orphanPartRel := filepath.Join("Artist - Album", ".flacdownloader-orphan1.part")
	orphanPartAbs := filepath.Join(outDir, orphanPartRel)
	if err := os.WriteFile(orphanPartAbs, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	orphanJSON := filepath.Join(dlDir, "orphan1.json")
	if err := writeCheckpoint(orphanJSON, checkpoint{OutputDir: outDir, PartRel: orphanPartRel}, false); err != nil {
		t.Fatal(err)
	}

	// Tampered stale checkpoint pointing to a real user audio file must NOT delete it.
	userAudio := filepath.Join(outDir, "keep.flac")
	if err := os.WriteFile(userAudio, []byte("precious"), 0644); err != nil {
		t.Fatal(err)
	}
	tamperedJSON := filepath.Join(dlDir, "tampered.json")
	if err := writeCheckpoint(tamperedJSON, checkpoint{OutputDir: outDir, PartRel: "keep.flac"}, false); err != nil {
		t.Fatal(err)
	}

	oldTime := time.Now().Add(-40 * 24 * time.Hour)
	for _, p := range []string{orphanJSON, tamperedJSON} {
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := CleanStaleCheckpoints(stateDir, DefaultStaleCheckpointAge)
	if err != nil || removed != 2 {
		t.Fatalf("CleanStaleCheckpoints = (%d, %v), want (2, nil)", removed, err)
	}
	if _, err := os.Stat(orphanPartAbs); !os.IsNotExist(err) {
		t.Fatalf("orphan .part should be removed, err=%v", err)
	}
	if _, err := os.Stat(userAudio); err != nil {
		t.Fatalf("user audio file must not be removed: %v", err)
	}
}

func TestSingleTrackPreCheckSkipsWithoutPrepareOrAsset(t *testing.T) {
	hits := 0
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		hits++
		return response(500, nil, nil, 0), nil
	})
	m.Cfg = config.Defaults()
	existing := filepath.Join(m.OutputDir, "Daft Punk - One More Time.flac")
	if err := os.MkdirAll(m.OutputDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("existing"), 0644); err != nil {
		t.Fatal(err)
	}

	task := Task{
		Track:  site.Track{Source: site.Qobuz, ID: "1", Title: "One More Time", Artist: "Daft Punk"},
		Format: site.Format{ID: "6", Label: "FLAC"},
	}
	obs := &listener{yes: false}
	res, err := m.Download(t.Context(), task, obs)
	if err != nil {
		t.Fatalf("Download error = %v", err)
	}
	if !res.Skipped || hits != 0 {
		t.Fatalf("expected zero-network skip, got skipped=%v hits=%d", res.Skipped, hits)
	}
}

func TestCleanupTasksTempFilesPreservesUserAudio(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	outDir := filepath.Join(base, "out")
	if err := os.MkdirAll(filepath.Join(stateDir, "downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}
	resolvedOut, err := filepath.EvalSymlinks(outDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	alb := site.Album{ID: "alb1", Artist: "Taylor Swift", Title: "1989"}
	unfinished := Task{
		Track:  site.Track{ID: "2", Source: site.Qobuz, Artist: "Taylor Swift", Title: "Blank Space", TrackNumber: 2},
		Format: site.Format{ID: "6", Label: "FLAC CD"},
		Album:  &alb,
	}
	dir := filepath.Dir(targetNameWithTemplates(unfinished, "", ".flac", cfg.TrackTemplate, cfg.AlbumTemplate))
	albDir := filepath.Join(resolvedOut, dir)
	if err := os.MkdirAll(albDir, 0755); err != nil {
		t.Fatal(err)
	}
	key := taskKeyHash(resolvedOut, dir, unfinished)
	partPath := filepath.Join(albDir, ".flacdownloader-"+key+".part")
	statePath := filepath.Join(stateDir, "downloads", key+".json")
	lockPath := filepath.Join(stateDir, "downloads", key+".lock")
	doneAudio := filepath.Join(albDir, "01. Taylor Swift - Welcome To New York.flac")
	for _, p := range []string{partPath, statePath, lockPath, doneAudio} {
		if err := os.WriteFile(p, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	CleanupTasksTempFiles(stateDir, outDir, cfg, []Task{unfinished})

	for _, removed := range []string{partPath, statePath, lockPath} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected temp file %s removed, err=%v", removed, err)
		}
	}
	if _, err := os.Stat(doneAudio); err != nil {
		t.Fatalf("already downloaded user audio must NOT be removed: %v", err)
	}
}

func TestCoverCacheFetchPanicDoesNotDeadlockWaiters(t *testing.T) {
	cache := NewCoverCache(4, 1<<20)
	const coverURL = "https://example.test/cover.jpg"
	started := make(chan struct{})
	release := make(chan struct{})
	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		_, _ = cache.Get(t.Context(), coverURL, func(context.Context) (metadata.Cover, error) {
			close(started)
			<-release
			panic("boom")
		})
	}()
	<-started
	cache.mu.Lock()
	call := cache.inflight[coverURL]
	cache.mu.Unlock()
	if call == nil {
		t.Fatal("expected inflight call entry")
	}
	close(release)
	if r := <-panicked; r != "boom" {
		t.Fatalf("expected panic boom, got %v", r)
	}
	select {
	case <-call.done:
		if call.err == nil {
			t.Fatal("inflight call should record error after fetch panic")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter channel deadlocked after fetch panic")
	}
	// Subsequent fetch for the same URL must succeed cleanly.
	got, err := cache.Get(t.Context(), coverURL, func(context.Context) (metadata.Cover, error) {
		return metadata.Cover{Data: []byte("ok"), MIME: "image/jpeg"}, nil
	})
	if err != nil || string(got.Data) != "ok" {
		t.Fatalf("subsequent Get = (%+v, %v)", got, err)
	}
}

func TestPruneStaleLocksSkipsLockedFile(t *testing.T) {
	dir := t.TempDir()
	lockedPath := filepath.Join(dir, "active.lock")
	stalePath := filepath.Join(dir, "stale.lock")
	for _, p := range []string{lockedPath, stalePath} {
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	lf, err := acquireTaskLock(lockedPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lf.Close() }()

	lastLockPrune.Store(0)
	pruneStaleLocks(dir, "other.lock")
	if _, err := os.Stat(lockedPath); err != nil {
		t.Fatalf("active locked file should not be pruned: %v", err)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("unlocked stale lock file should be pruned, err=%v", err)
	}
}

func TestQueueJobFailureDetail(t *testing.T) {
	cases := []struct {
		job  site.Job
		want string
	}{
		{site.Job{Status: "error", Error: "download_timeout"}, "download_timeout"},
		{site.Job{Status: "failed", ErrorType: "upstream", Error: "token expired"}, "upstream: token expired"},
		{site.Job{Status: "expired"}, "expired"},
		{site.Job{Status: "cancelled", Message: "queue timeout"}, "cancelled: queue timeout"},
		{site.Job{Status: "error"}, "error"},
	}
	for _, tc := range cases {
		if got := queueJobFailureDetail(tc.job); got != tc.want {
			t.Fatalf("queueJobFailureDetail(%+v) = %q, want %q", tc.job, got, tc.want)
		}
	}
	if !isRegionUnavailableJob(site.Job{Status: "error", Error: "La pista no está en el catálogo de Qobuz para esta región"}) {
		t.Fatal("Spanish Qobuz catalog region error should be recognized as region unavailable")
	}
	if !isRegionUnavailableJob(site.Job{Status: "error", Error: " no_disponible "}) {
		t.Fatal("TIDAL no_disponible error should be recognized as region unavailable")
	}
}

func TestQobuzAssetRegionUnavailableSkipsQueueFallback(t *testing.T) {
	var queueHits int
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prepare":
			return jsonResponse(200, `{"t":"permit","quedan":10}`), nil
		case "/qobuz-asset":
			return jsonResponse(404, `{"error":"not_found","motivo":"region"}`), nil
		case "/api/qobuz/queue":
			queueHits++
			return jsonResponse(200, `{"id":"job1"}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	m.Cfg = config.Defaults()
	m.Cfg.FDSP = testGrantToken(time.Now().Add(time.Hour))

	task := Task{
		Track:  site.Track{Source: site.Qobuz, ID: "1", URL: "https://open.qobuz.com/track/1", Title: "Blocked", Artist: "Artist"},
		Format: site.Format{ID: "6", Label: "FLAC"},
		Album:  &site.Album{ID: "alb1", Source: site.Qobuz, Title: "Album", Artist: "Artist"},
	}
	_, err := m.Download(t.Context(), task, &listener{})
	var h *site.HTTPError
	if !errors.As(err, &h) || !h.IsRegionUnavailable() {
		t.Fatalf("expected region unavailable HTTPError, got %v", err)
	}
	if queueHits != 0 {
		t.Fatalf("404 motivo=region must not fall back to /api/qobuz/queue, got %d hits", queueHits)
	}
}

func TestCorruptCheckpointAutoResetAndFilenameBidiSanitize(t *testing.T) {
	t.Run("corrupt non-pending checkpoint resets cleanly", func(t *testing.T) {
		outDir := t.TempDir()
		root, err := os.OpenRoot(outDir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()

		part := ".flacdownloader-abc.part"
		if err := os.WriteFile(filepath.Join(outDir, part), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(t.TempDir(), "abc.json")
		if err := os.WriteFile(statePath, []byte(`{"etag":"123"`), 0600); err != nil {
			t.Fatal(err)
		}
		st, err := readCheckpointOrReset(root, part, statePath)
		if err != nil || st.ETag != "" {
			t.Fatalf("readCheckpointOrReset = (%+v, %v), want empty state and nil err", st, err)
		}
		if _, err := os.Stat(statePath); !os.IsNotExist(err) {
			t.Fatalf("corrupt checkpoint should be removed, err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(outDir, part)); !os.IsNotExist(err) {
			t.Fatalf("associated .part should be removed, err=%v", err)
		}
	})

	t.Run("corrupt checkpoint with queue_pending true stays conservative", func(t *testing.T) {
		outDir := t.TempDir()
		root, err := os.OpenRoot(outDir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		statePath := filepath.Join(t.TempDir(), "pending.json")
		if err := os.WriteFile(statePath, []byte(`{"queue_pending": true, "etag":`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readCheckpointOrReset(root, ".flacdownloader-p.part", statePath); err == nil {
			t.Fatal("expected error for corrupt checkpoint containing queue_pending:true")
		}
	})

	t.Run("component strips C1 control and BiDi override runes", func(t *testing.T) {
		got := component("Song\u0085\u202Egpj.exe", "fallback", 100)
		if strings.ContainsRune(got, '\u0085') || strings.ContainsRune(got, '\u202E') {
			t.Fatalf("component failed to strip C1/BiDi runes: %q", got)
		}
	})
}
