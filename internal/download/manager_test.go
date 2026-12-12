package download

import (
	"bytes"
	"context"
	"encoding/base64"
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
	if err != nil || filepath.Base(got.Path) != "Track.flac" || submits != 1 || polls != 2 || got.Warning != "" {
		t.Fatalf("got %+v, err %v, submits %d, polls %d", got, err, submits, polls)
	}
}

func TestAmbiguousQueueIsNotSubmittedAgain(t *testing.T) {
	submits := 0
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/prepare" {
			return jsonResponse(200, `{"t":"permit"}`), nil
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
