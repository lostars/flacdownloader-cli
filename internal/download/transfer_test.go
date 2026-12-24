package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"flacdownloader/internal/metadata"
	"flacdownloader/internal/site"
)

func TestTransferRestartsWhenObjectOrValidatorChanges(t *testing.T) {
	for _, tc := range []struct {
		name, url  string
		initialTag string
		wantRange  bool
	}{
		{"new URL", "https://media.example/new", `"first"`, false},
		{"strong validation", "https://media.example/old", `"first"`, true},
		{"weak validation", "https://media.example/old", `W/"first"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			old, new := []byte("AAAAAAAAAA"), []byte("ZZZZZZZZZZ")
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return response(200, http.Header{"Etag": {tc.initialTag}}, old[:5], 10), nil
				}
				if (r.Header.Get("Range") != "") != tc.wantRange {
					t.Fatalf("Range header = %q", r.Header.Get("Range"))
				}
				return response(200, http.Header{"Etag": {`"second"`}}, new, 10), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			progress := func(Event) {}
			record := filepath.Join(dir, "checkpoint.json")
			if err := m.transferOnce(t.Context(), "https://media.example/old", 10, root, ".part", record, &state, progress); !errors.Is(err, errMedia) {
				t.Fatalf("short read = %v", err)
			}
			if err := m.transferOnce(t.Context(), tc.url, 10, root, ".part", record, &state, progress); err != nil {
				t.Fatal(err)
			}
			part, err := root.ReadFile(".part")
			if err != nil || !bytes.Equal(part, new) || !state.Complete {
				t.Fatalf("part = %q, err = %v, state = %+v", part, err, state)
			}
		})
	}
}

func TestResetPartPreservesDecryptionKey(t *testing.T) {
	calls := 0
	payload := []byte("0123456789")
	m := testManager(t, func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			// Short read writes partial file + ETag.
			return response(200, http.Header{"Etag": {`"v1"`}}, payload[:4], int64(len(payload))), nil
		case 2:
			// Mismatched 206 ETag triggers resetPart and retry inside transfer().
			return response(206, http.Header{
				"Etag":          {`"v2"`},
				"Content-Range": {"bytes 4-9/10"},
			}, payload[4:], 6), nil
		default:
			return response(200, http.Header{"Etag": {`"v2"`}}, payload, int64(len(payload))), nil
		}
	})
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	const wantKey = "0123456789abcdef0123456789abcdef"
	statePath := filepath.Join(dir, "checkpoint.json")
	state := checkpoint{Key: wantKey}
	d := delivery{locations: []string{"https://media.example/deezer"}, size: int64(len(payload)), key: wantKey}
	if err := m.transfer(t.Context(), d, root, ".part", statePath, &state, func(Event) {}); err != nil {
		t.Fatalf("transfer failed: %v", err)
	}
	saved, err := readCheckpoint(statePath)
	if err != nil {
		t.Fatalf("readCheckpoint failed: %v", err)
	}
	if !saved.Complete || saved.Key != wantKey {
		t.Fatalf("checkpoint after resetPart retry = %+v, want Complete=true Key=%q", saved, wantKey)
	}
}

func TestTransferRejectsWrongRange(t *testing.T) {
	for _, tc := range []struct{ name, rangeHeader, etag string }{
		{"wrong offset", "bytes 3-9/10", `"same"`},
		{"wrong total", "bytes 5-10/11", `"same"`},
		{"weak response ETag", "bytes 5-9/10", `W/"same"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hits := 0
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				hits++
				if hits == 1 {
					return response(200, http.Header{"Etag": {`"same"`}}, []byte("12345"), 10), nil
				}
				return response(206, http.Header{"Etag": {tc.etag}, "Content-Range": {tc.rangeHeader}}, []byte("67890"), 5), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			record := filepath.Join(dir, "recover.json")
			ctx := t.Context()
			loc := "https://media.example/track"
			if err := m.transferOnce(ctx, loc, 10, root, "part", record, &state, func(Event) {}); !errors.Is(err, errMedia) {
				t.Fatal(err)
			}
			if err := m.transferOnce(ctx, loc, 10, root, "part", record, &state, func(Event) {}); !errors.Is(err, errChanged) {
				t.Fatal(err)
			}
			if _, err := root.Stat("part"); !errors.Is(err, os.ErrNotExist) || state.Complete {
				t.Fatalf("part not reset: %v %+v", err, state)
			}
		})
	}
}

func TestTransfer416RequiresProof(t *testing.T) {
	for _, valid := range []bool{false, true} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			hits := 0
			payload := fixture(t)
			length := int64(len(payload))
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				hits++
				header := http.Header{"Etag": {`"same"`}}
				if hits == 1 {
					return response(200, header, payload, length), nil
				}
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", length) {
					t.Fatal(r.Header)
				}
				header.Set("Content-Range", fmt.Sprintf("bytes */%d", length))
				if !valid {
					header.Del("Etag")
				}
				return response(416, header, nil, 0), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			record := filepath.Join(dir, "record.json")
			loc := "https://media.example/fixture"
			if err := m.transferOnce(t.Context(), loc, length, root, "part", record, &state, func(Event) {}); err != nil {
				t.Fatal(err)
			}
			state.Complete = false
			err = m.transferOnce(t.Context(), loc, length, root, "part", record, &state, func(Event) {})
			if valid && (err != nil || !state.Complete) {
				t.Fatalf("failed valid completion: %+v %v", state, err)
			}
			if !valid && (!errors.Is(err, errChanged) || state.Complete) {
				t.Fatalf("accepted unverified completion: %+v %v", state, err)
			}
		})
	}
}

func TestTransferResumesAcrossSignedQueryRefresh(t *testing.T) {
	for _, tc := range []struct {
		name, firstURL, secondURL string
	}{
		{"direct signed URL", "https://media.example/track/1?exp=100&sig=aaa", "https://media.example/track/1?exp=200&sig=bbb"},
		{"proxy signed URL", site.Proxy("https://media.example/track/1?exp=100&sig=aaa"), site.Proxy("https://media.example/track/1?exp=200&sig=bbb")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hits := 0
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				hits++
				if hits == 1 {
					return response(200, http.Header{"Etag": {`"same"`}}, []byte("12345"), 10), nil
				}
				if r.Header.Get("Range") != "bytes=5-" || r.Header.Get("If-Range") != `"same"` {
					t.Fatalf("expected resume headers, got %v", r.Header)
				}
				return response(206, http.Header{"Etag": {`"same"`}, "Content-Range": {"bytes 5-9/10"}}, []byte("67890"), 5), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			record := filepath.Join(dir, "record.json")
			if err := m.transferOnce(t.Context(), tc.firstURL, 10, root, "part", record, &state, func(Event) {}); !errors.Is(err, errMedia) {
				t.Fatalf("first transfer err = %v", err)
			}
			if err := m.transferOnce(t.Context(), tc.secondURL, 10, root, "part", record, &state, func(Event) {}); err != nil {
				t.Fatalf("second transfer err = %v", err)
			}
			got, err := root.ReadFile("part")
			if err != nil || string(got) != "1234567890" || !state.Complete {
				t.Fatalf("part = %q, err = %v, state = %+v", got, err, state)
			}
		})
	}
}

func TestCoverCacheDeduplicatesConcurrentFetches(t *testing.T) {
	cache := NewCoverCache(2, 1024)
	var fetches atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]metadata.Cover, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = cache.Get(t.Context(), "https://cover.example/1.jpg", func(context.Context) (metadata.Cover, error) {
				if fetches.Add(1) == 1 {
					close(started)
					<-release
				}
				return metadata.Cover{Data: []byte("img"), MIME: "image/jpeg", Width: 10, Height: 10, Depth: 24}, nil
			})
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1", fetches.Load())
	}
	for i := range 4 {
		if errs[i] != nil || string(results[i].Data) != "img" {
			t.Fatalf("result[%d] = (%+v, %v)", i, results[i], errs[i])
		}
	}
}

func sampleJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 120, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEmbedCoverURLs(t *testing.T) {
	base := "https://resources.tidal.com/images/33d8b62e/570d/4777/8728/112778c76230/"
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "TIDAL 640 upgrades to origin then 1280 then 640",
			in:   base + "640x640.jpg",
			want: []string{base + "origin.jpg", base + "1280x1280.jpg", base + "640x640.jpg"},
		},
		{
			name: "TIDAL 1280 upgrades to origin then 1280",
			in:   base + "1280x1280.jpg",
			want: []string{base + "origin.jpg", base + "1280x1280.jpg"},
		},
		{
			name: "TIDAL origin keeps 1280 fallback",
			in:   base + "origin.jpg",
			want: []string{base + "origin.jpg", base + "1280x1280.jpg"},
		},
		{
			name: "Qobuz unchanged",
			in:   "https://static.qobuz.com/images/covers/oc/tl/aaxbhau9jtloc_org.jpg",
			want: []string{"https://static.qobuz.com/images/covers/oc/tl/aaxbhau9jtloc_org.jpg"},
		},
		{
			name: "Deezer unchanged",
			in:   "https://cdn-images.dzcdn.net/images/cover/52d6ddaa83895df737960adbe8966f13/1000x1000-000000-80-0-0.jpg",
			want: []string{"https://cdn-images.dzcdn.net/images/cover/52d6ddaa83895df737960adbe8966f13/1000x1000-000000-80-0-0.jpg"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := embedCoverURLs(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("embedCoverURLs(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestFetchEmbedCoverUpgradesAndFallsBackForTidal(t *testing.T) {
	base := "https://resources.tidal.com/images/33d8b62e/570d/4777/8728/112778c76230/"
	url640 := base + "640x640.jpg"
	url1280 := base + "1280x1280.jpg"
	urlOrigin := base + "origin.jpg"

	imgOrigin := sampleJPEG(t, 32, 32)
	img1280 := sampleJPEG(t, 16, 16)
	img640 := sampleJPEG(t, 8, 8)

	t.Run("prefers origin.jpg even when 640x640 preview is cached", func(t *testing.T) {
		var requested []string
		m := testManager(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/cover" {
				t.Fatalf("unexpected path %s", r.URL.Path)
			}
			target := r.URL.Query().Get("url")
			requested = append(requested, target)
			if target == urlOrigin {
				return response(200, nil, imgOrigin, int64(len(imgOrigin))), nil
			}
			return response(404, nil, nil, 0), nil
		})
		m.Covers = NewCoverCache(8, 1<<20)
		// Seed UI preview 640x640 cache entry first.
		if _, err := m.Covers.Get(t.Context(), url640, func(context.Context) (metadata.Cover, error) {
			return metadata.ReadCover(img640)
		}); err != nil {
			t.Fatal(err)
		}

		cov, err := m.fetchEmbedCover(t.Context(), url640)
		if err != nil {
			t.Fatalf("fetchEmbedCover failed: %v", err)
		}
		if cov.Width != 32 || cov.Height != 32 {
			t.Fatalf("expected origin cover 32x32, got %dx%d", cov.Width, cov.Height)
		}
		if !slices.Equal(requested, []string{urlOrigin}) {
			t.Fatalf("requested = %v, want [%s]", requested, urlOrigin)
		}
	})

	t.Run("falls back origin -> 1280 and caches winner for subsequent tracks", func(t *testing.T) {
		var requested []string
		m := testManager(t, func(r *http.Request) (*http.Response, error) {
			target := r.URL.Query().Get("url")
			requested = append(requested, target)
			if target == url1280 {
				return response(200, nil, img1280, int64(len(img1280))), nil
			}
			return response(404, nil, nil, 0), nil
		})
		m.Covers = NewCoverCache(8, 1<<20)

		cov1, err := m.fetchEmbedCover(t.Context(), url640)
		if err != nil || cov1.Width != 16 {
			t.Fatalf("first fetch = (%dx%d, %v), want 16x16", cov1.Width, cov1.Height, err)
		}
		cov2, err := m.fetchEmbedCover(t.Context(), url640)
		if err != nil || cov2.Width != 16 {
			t.Fatalf("second fetch = (%dx%d, %v), want cached 16x16", cov2.Width, cov2.Height, err)
		}
		if !slices.Equal(requested, []string{urlOrigin, url1280}) {
			t.Fatalf("requested = %v, want [%s %s] (cached on second call)", requested, urlOrigin, url1280)
		}
	})

	t.Run("reuses cached 640 preview when origin and 1280 both fail", func(t *testing.T) {
		var requested []string
		m := testManager(t, func(r *http.Request) (*http.Response, error) {
			requested = append(requested, r.URL.Query().Get("url"))
			return response(404, nil, nil, 0), nil
		})
		m.Covers = NewCoverCache(8, 1<<20)
		if _, err := m.Covers.Get(t.Context(), url640, func(context.Context) (metadata.Cover, error) {
			return metadata.ReadCover(img640)
		}); err != nil {
			t.Fatal(err)
		}

		cov, err := m.fetchEmbedCover(t.Context(), url640)
		if err != nil || cov.Width != 8 {
			t.Fatalf("fallback fetch = (%dx%d, %v), want cached 8x8", cov.Width, cov.Height, err)
		}
		if !slices.Equal(requested, []string{urlOrigin, url1280}) {
			t.Fatalf("requested = %v, want only origin and 1280 before reusing cached 640", requested)
		}
	})
}

func samplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 40, G: 160, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAlbumDownloadSavesHighestResCoverFile(t *testing.T) {
	sample := fixture(t)
	jpgOrigin := sampleJPEG(t, 32, 32)
	pngOrigin := samplePNG(t, 24, 24)

	t.Run("TIDAL album saves upgraded origin.jpg as cover.jpg", func(t *testing.T) {
		base := "https://resources.tidal.com/images/33d8b62e/570d/4777/8728/112778c76230/"
		url640 := base + "640x640.jpg"
		urlOrigin := base + "origin.jpg"
		const audioURL = "https://audio.example/tidal.flac"
		m := testManager(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/prepare":
				return jsonResponse(200, `{"t":"permit","quedan":5}`), nil
			case "/tidal-asset":
				return jsonResponse(200, fmt.Sprintf(`{"u":%q,"n":"01. Track.flac","q":"LOSSLESS","s":%d}`, audioURL, len(sample))), nil
			case "/cdn":
				return response(200, nil, sample, int64(len(sample))), nil
			case "/cover":
				if r.URL.Query().Get("url") == urlOrigin {
					return response(200, nil, jpgOrigin, int64(len(jpgOrigin))), nil
				}
				return response(404, nil, nil, 0), nil
			case "/tidal-asset-done":
				return jsonResponse(204, ""), nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})
		m.Covers = NewCoverCache(8, 1<<20)
		album := site.Album{ID: "337502805", Source: site.Tidal, Title: "Chopin", Artist: "Jay Chou", Cover: url640}
		task := Task{
			Track:  site.Track{ID: "1", Source: site.Tidal, URL: "https://tidal.com/browse/track/1", Title: "Nocturne", Artist: "Jay Chou", TrackNumber: 1, Cover: url640},
			Format: site.Format{ID: "LOSSLESS", Label: "FLAC CD"},
			Album:  &album,
		}
		res, err := m.Download(t.Context(), task, &listener{})
		if err != nil {
			t.Fatalf("Download failed: %v", err)
		}
		coverPath := filepath.Join(filepath.Dir(res.Path), "cover.jpg")
		got, err := os.ReadFile(coverPath)
		if err != nil {
			t.Fatalf("expected cover.jpg in album folder: %v", err)
		}
		if !bytes.Equal(got, jpgOrigin) {
			t.Fatalf("cover.jpg bytes mismatch: got %d bytes, want %d bytes", len(got), len(jpgOrigin))
		}
	})

	t.Run("Qobuz album with PNG cover saves cover.png and does not overwrite existing", func(t *testing.T) {
		const coverURL = "https://static.qobuz.com/images/covers/ab/cd/test_org.jpg"
		const audioURL = "https://media.example/qobuz.flac"
		m := testManager(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/prepare":
				return jsonResponse(200, `{"t":"permit","quedan":5}`), nil
			case "/qobuz-asset":
				return jsonResponse(200, fmt.Sprintf(`{"u":%q,"n":"01. Track.flac","q":"FLAC","s":%d}`, audioURL, len(sample))), nil
			case "/qobuz.flac":
				return response(200, nil, sample, int64(len(sample))), nil
			case "/cover":
				return response(200, nil, pngOrigin, int64(len(pngOrigin))), nil
			case "/qobuz-asset-done":
				return jsonResponse(204, ""), nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})
		m.Covers = NewCoverCache(8, 1<<20)
		album := site.Album{ID: "abcd", Source: site.Qobuz, Title: "Discovery", Artist: "Daft Punk", Cover: coverURL}
		task := Task{
			Track:  site.Track{ID: "1", Source: site.Qobuz, URL: "https://open.qobuz.com/track/1", Title: "One", Artist: "Daft Punk", TrackNumber: 1, Cover: coverURL},
			Format: site.Format{ID: "6", Label: "FLAC CD"},
			Album:  &album,
		}
		res, err := m.Download(t.Context(), task, &listener{})
		if err != nil {
			t.Fatalf("Download failed: %v", err)
		}
		coverPath := filepath.Join(filepath.Dir(res.Path), "cover.png")
		got, err := os.ReadFile(coverPath)
		if err != nil {
			t.Fatalf("expected cover.png in album folder: %v", err)
		}
		if !bytes.Equal(got, pngOrigin) {
			t.Fatalf("cover.png bytes mismatch")
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(res.Path), "cover.jpg")); !os.IsNotExist(err) {
			t.Fatalf("unexpected cover.jpg alongside cover.png")
		}
	})

	t.Run("single track download does not create cover file in output dir", func(t *testing.T) {
		const coverURL = "https://static.qobuz.com/images/covers/ab/cd/single_org.jpg"
		const audioURL = "https://media.example/single.flac"
		m := testManager(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/prepare":
				return jsonResponse(200, `{"t":"permit","quedan":5}`), nil
			case "/qobuz-asset":
				return jsonResponse(200, fmt.Sprintf(`{"u":%q,"n":"Single.flac","q":"FLAC","s":%d}`, audioURL, len(sample))), nil
			case "/single.flac":
				return response(200, nil, sample, int64(len(sample))), nil
			case "/cover":
				return response(200, nil, jpgOrigin, int64(len(jpgOrigin))), nil
			case "/qobuz-asset-done":
				return jsonResponse(204, ""), nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})
		m.Covers = NewCoverCache(8, 1<<20)
		task := Task{
			Track:  site.Track{ID: "1", Source: site.Qobuz, URL: "https://open.qobuz.com/track/1", Title: "Single", Artist: "Art", Cover: coverURL},
			Format: site.Format{ID: "6", Label: "FLAC CD"},
		}
		res, err := m.Download(t.Context(), task, &listener{})
		if err != nil {
			t.Fatalf("Download failed: %v", err)
		}
		for _, name := range []string{"cover.jpg", "cover.png"} {
			if _, err := os.Stat(filepath.Join(filepath.Dir(res.Path), name)); !os.IsNotExist(err) {
				t.Fatalf("single track download should not write %s", name)
			}
		}
	})
}
