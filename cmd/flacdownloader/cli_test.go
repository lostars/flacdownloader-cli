package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/site"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestParseCLIArgsOrder(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseCLI([]string{"https://open.qobuz.com/track/123", "-q", "FLAC_CD", "-o", "./out", "--overwrite"}, &stderr)
	if err != nil {
		t.Fatalf("parseCLI failed: %v", err)
	}
	if opts.url != "https://open.qobuz.com/track/123" || opts.quality != "flac_cd" || opts.outputDir != "./out" || !opts.overwrite {
		t.Fatalf("unexpected opts: %+v", opts)
	}

	opts2, err := parseCLI([]string{"-q=flac_high", "-d", "https://tidal.com/browse/album/456"}, &stderr)
	if err != nil {
		t.Fatalf("parseCLI flag-first failed: %v", err)
	}
	if opts2.url != "https://tidal.com/browse/album/456" || opts2.quality != "flac_high" || !opts2.debug {
		t.Fatalf("unexpected opts2: %+v", opts2)
	}

	if _, err := parseCLI([]string{"https://open.qobuz.com/track/1", "-q", "flac"}, &stderr); err == nil {
		t.Fatal("expected legacy flac policy to be rejected")
	}
	if _, err := parseCLI([]string{"https://open.qobuz.com/track/1", "https://open.qobuz.com/track/2"}, &stderr); err == nil {
		t.Fatal("expected error for multiple URLs")
	}

	// Unknown flag returns error without printing duplicate text to stderr.
	stderr.Reset()
	if _, err := parseCLI([]string{"--no-such-flag"}, &stderr); err == nil {
		t.Fatal("expected error for unknown flag")
	} else if stderr.Len() != 0 {
		t.Fatalf("parseCLI should not write error to stderr (main prints it once), got %q", stderr.String())
	}

	// --help writes usage to stderr and returns flag.ErrHelp.
	stderr.Reset()
	if _, err := parseCLI([]string{"--help"}, &stderr); !errors.Is(err, flag.ErrHelp) || stderr.Len() == 0 {
		t.Fatalf("--help = (%v, %q), want flag.ErrHelp and usage output", err, stderr.String())
	}

	// Whitespace-only positional URL argument must error instead of silently launching TUI.
	if _, err := parseCLI([]string{"   "}, &stderr); err == nil {
		t.Fatal("expected error for whitespace-only URL argument")
	}

	// Direct-mode context.Canceled reports clean message and exit code 130.
	stderr.Reset()
	if code := reportRunError(&stderr, true, context.Canceled); code != 130 || strings.Contains(stderr.String(), "context canceled") {
		t.Fatalf("reportRunError(direct, Canceled) = (%d, %q), want code 130 without raw context canceled", code, stderr.String())
	}
}

func TestRunDirectDownloadDefaultsOverridesAndConflict(t *testing.T) {
	sample, err := os.ReadFile("../../internal/metadata/testdata/silence.flac")
	if err != nil {
		t.Fatal(err)
	}
	var gotFormatID string
	client := site.New(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/qobuz/track":
			body := `{"id":"123","url":"https://open.qobuz.com/track/123","title":"Hello","artist":"Adele"}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/api/qobuz/formats":
			body := `{"formats":[{"id":"27","label":"FLAC 24-bit / 192 kHz"},{"id":"7","label":"FLAC 24-bit / 96 kHz"},{"id":"6","label":"FLAC CD"},{"id":"5","label":"MP3 320"}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/prepare":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"permit","quedan":5}`))}, nil
		case "/qobuz-asset":
			raw, _ := io.ReadAll(r.Body)
			switch {
			case strings.Contains(string(raw), `"formatId":6`) || strings.Contains(string(raw), `"formatId":"6"`):
				gotFormatID = "6"
			case strings.Contains(string(raw), `"formatId":7`) || strings.Contains(string(raw), `"formatId":"7"`):
				gotFormatID = "7"
			case strings.Contains(string(raw), `"formatId":27`) || strings.Contains(string(raw), `"formatId":"27"`):
				gotFormatID = "27"
			}
			body := fmt.Sprintf(`{"u":"https://media.example/audio.flac","n":"Adele - Hello.flac","q":"FLAC CD","s":%d}`, len(sample))
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/audio.flac":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(sample)), ContentLength: int64(len(sample))}, nil
		case "/qobuz-asset-done":
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil, nil
		}
	})}, 0)

	root := t.TempDir()
	cfg := config.Defaults()
	cfg.OutputDir = filepath.Join(root, "cfg-out")
	cfg.PreferPolicy = "flac_cd"
	cfg.FDSP = base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:192.0.2.1:example", time.Now().Add(time.Hour).Unix()))) + ".sig"
	paths := config.Paths{Config: filepath.Join(root, "config.yaml"), State: filepath.Join(root, "state")}

	var out bytes.Buffer
	// 1. Uses config output_dir & prefer_policy ("flac_cd" -> formatId 6) and default "%artist - %title".
	if err := runDirectDownload(t.Context(), client, cfg, paths, cliOptions{url: "https://open.qobuz.com/track/123"}, &out); err != nil {
		t.Fatalf("first direct download failed: %v", err)
	}
	if gotFormatID != "6" {
		t.Fatalf("expected prefer_policy flac_cd -> formatId 6, got %q", gotFormatID)
	}
	target := filepath.Join(cfg.OutputDir, "Adele - Hello.flac")
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("expected downloaded file at %s: %v", target, err)
	}

	// 2. Existing file is skipped by default without prompting.
	if err := os.WriteFile(target, []byte("keep-me"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runDirectDownload(t.Context(), client, cfg, paths, cliOptions{url: "https://open.qobuz.com/track/123"}, &out); err != nil {
		t.Fatalf("skip direct download failed: %v", err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != "keep-me" {
		t.Fatalf("expected existing file to be skipped, got len=%d", len(data))
	}

	// 3. --overwrite replaces existing file, and -q flac_high / -o override config.
	overrideOut := filepath.Join(root, "cli-out")
	if err := os.MkdirAll(overrideOut, 0755); err != nil {
		t.Fatal(err)
	}
	overrideTarget := filepath.Join(overrideOut, "Adele - Hello.flac")
	if err := os.WriteFile(overrideTarget, []byte("old-file"), 0600); err != nil {
		t.Fatal(err)
	}
	gotFormatID = ""
	if err := runDirectDownload(t.Context(), client, cfg, paths, cliOptions{
		url:       "https://open.qobuz.com/track/123",
		quality:   "flac_high",
		outputDir: overrideOut,
		overwrite: true,
	}, &out); err != nil {
		t.Fatalf("overwrite direct download failed: %v", err)
	}
	if gotFormatID != "7" {
		t.Fatalf("expected -q flac_high -> formatId 7, got %q", gotFormatID)
	}
	data, _ = os.ReadFile(overrideTarget)
	if string(data) == "old-file" || len(data) < len(sample) {
		t.Fatalf("expected overwritten file, got len=%d", len(data))
	}
}

func TestRunDirectDownloadAlbumConcurrency(t *testing.T) {
	sample, err := os.ReadFile("../../internal/metadata/testdata/silence.flac")
	if err != nil {
		t.Fatal(err)
	}
	var inFlight, maxInFlight atomic.Int32
	bothRunning := make(chan struct{})
	client := site.NewWithDownloadLimit(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/qobuz/album/alb99":
			body := `{"album":{"id":"alb99","title":"Duo","artist":"Artist"},"tracks":[{"id":"1","title":"One","artist":"Artist","trackNumber":1},{"id":"2","title":"Two","artist":"Artist","trackNumber":2}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/prepare":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"permit","quedan":5}`))}, nil
		case "/qobuz-asset":
			body := fmt.Sprintf(`{"u":"https://media.example/audio.flac","n":"track.flac","q":"FLAC CD","s":%d}`, len(sample))
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/audio.flac":
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				select {
				case <-bothRunning:
				default:
					close(bothRunning)
				}
			}
			select {
			case <-bothRunning:
			case <-time.After(2 * time.Second):
			}
			inFlight.Add(-1)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(sample)), ContentLength: int64(len(sample))}, nil
		case "/qobuz-asset-done":
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil, nil
		}
	})}, 0, 2)

	root := t.TempDir()
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 2
	cfg.OutputDir = filepath.Join(root, "out")
	cfg.FDSP = base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:192.0.2.1:example", time.Now().Add(time.Hour).Unix()))) + ".sig"
	paths := config.Paths{Config: filepath.Join(root, "config.yaml"), State: filepath.Join(root, "state")}

	var out bytes.Buffer
	if err := runDirectDownload(t.Context(), client, cfg, paths, cliOptions{url: "https://open.qobuz.com/album/alb99"}, &out); err != nil {
		t.Fatalf("concurrent album download failed: %v", err)
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected 2 tracks downloading concurrently, maxInFlight=%d", maxInFlight.Load())
	}
}

func TestFormatCLITTYFrameNeverWraps(t *testing.T) {
	lines := []string{
		"状态：下载中 · 曲目：0/14 · 已保存 0 · 跳过 0 · 失败 0 · 0 KB/s",
		"  [1/14] ████████░░░░  65% (22.4 MB / 34.5 MB) · Mine (Taylor's Version)\nExtra",
	}
	payload1, prev1 := formatCLITTYFrame(lines, nil, 50, 0, false)
	if prev1 != 2 {
		t.Fatalf("expected prevLines=2, got %d", prev1)
	}
	if strings.Contains(payload1, "\x1b[") {
		t.Fatalf("first frame should not emit cursor-up escape: %q", payload1)
	}
	rendered := strings.Split(strings.TrimSuffix(payload1, "\n"), "\n")
	if len(rendered) != 2 {
		t.Fatalf("expected exactly 2 physical lines, got %d: %q", len(rendered), payload1)
	}
	for i, line := range rendered {
		if w := ansi.StringWidth(line); w >= 50 {
			t.Fatalf("line %d width %d should stay strictly below termWidth 50: %q", i, w, line)
		}
	}

	payload2, prev2 := formatCLITTYFrame(lines[:1], []string{"保存路径：/Users/lostars/Music/Taylor Swift - Speak Now"}, 50, prev1, true)
	if prev2 != 0 {
		t.Fatalf("final frame should reset prevLines to 0, got %d", prev2)
	}
	if !strings.HasPrefix(payload2, "\r\x1b[2A\x1b[J") {
		t.Fatalf("subsequent frame should move up exact prevLines=2: %q", payload2)
	}
	if !strings.Contains(payload2, "/Users/lostars/Music/Taylor Swift - Speak Now") {
		t.Fatalf("final frame should preserve full saved path without truncation: %q", payload2)
	}
}

func TestParseCLIPreservesDoubleDashSeparator(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseCLI([]string{"-q", "flac_cd", "--", "--help"}, &stderr)
	if err != nil {
		t.Fatalf("parseCLI with -- --help should treat --help as positional URL, got err: %v", err)
	}
	if opts.quality != "flac_cd" || opts.url != "--help" {
		t.Fatalf("unexpected opts after --: %+v", opts)
	}
}

func TestDirectDownload429WithExpiredRetryAtRequeues(t *testing.T) {
	sample, err := os.ReadFile("../../internal/metadata/testdata/silence.flac")
	if err != nil {
		t.Fatal(err)
	}
	var prepareCalls atomic.Int32
	client := site.NewWithDownloadLimit(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/qobuz/track":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"1","url":"https://open.qobuz.com/track/1","title":"Song","artist":"Art"}`))}, nil
		case "/api/qobuz/formats":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"formats":[{"id":"6","label":"FLAC CD"}]}`))}, nil
		case "/prepare":
			if prepareCalls.Add(1) == 1 {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": {"0"}},
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"permit"}`))}, nil
		case "/qobuz-asset":
			body := fmt.Sprintf(`{"u":"https://media.example/1.flac","n":"Art - Song.flac","q":"FLAC CD","s":%d}`, len(sample))
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "/1.flac":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(sample)), ContentLength: int64(len(sample))}, nil
		case "/qobuz-asset-done":
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil, nil
		}
	})}, 0, 1)

	root := t.TempDir()
	cfg := config.Defaults()
	cfg.OutputDir = filepath.Join(root, "out")
	cfg.FDSP = base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:192.0.2.1:example", time.Now().Add(time.Hour).Unix()))) + ".sig"
	paths := config.Paths{Config: filepath.Join(root, "config.yaml"), State: filepath.Join(root, "state")}

	var out bytes.Buffer
	if err := runDirectDownload(t.Context(), client, cfg, paths, cliOptions{url: "https://open.qobuz.com/track/1"}, &out); err != nil {
		t.Fatalf("expected 429 with Retry-After: 0 to requeue and succeed, got %v", err)
	}
	if prepareCalls.Load() < 2 {
		t.Fatalf("expected retry after 429, prepareCalls=%d", prepareCalls.Load())
	}
}

func TestResolveDirectTasksSkipsUnavailableAlbumTracks(t *testing.T) {
	client := site.NewWithDownloadLimit(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/qobuz/album/0825646284535" {
			body := `{"album":{"id":"0825646284535","title":"x","artist":"Ed Sheeran"},"tracks":[` +
				`{"id":1,"title":"One","artist":"Ed Sheeran","trackNumber":1,"streamable":true},` +
				`{"id":2,"title":"I See Fire","artist":"Ed Sheeran","trackNumber":2,"streamable":false}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		return nil, nil
	})}, 0, 1)

	target, err := download.ResolveDirectURL(t.Context(), client, "https://open.qobuz.com/album/0825646284535", "flac_cd")
	if err != nil {
		t.Fatalf("ResolveDirectURL failed: %v", err)
	}
	if len(target.Tasks) != 1 || target.Tasks[0].Track.Title != "One" || target.SkippedUnavailable != 1 {
		t.Fatalf("got tasks=%+v skipped=%d, want 1 task ('One') and skipped=1", target.Tasks, target.SkippedUnavailable)
	}
}
