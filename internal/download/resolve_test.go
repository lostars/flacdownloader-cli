package download

import (
	"net/http"
	"strings"
	"testing"

	"flacdownloader/internal/site"
)

func TestResolveDirectURLAlbumTrackAndErrors(t *testing.T) {
	t.Run("unsupported URL fails cleanly", func(t *testing.T) {
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected network call: %s", r.URL)
			return nil, nil
		})}, 0)
		if _, err := ResolveDirectURL(t.Context(), client, "https://example.com/song/1", "max"); err == nil {
			t.Fatal("expected error for unsupported URL")
		}
	})

	t.Run("Qobuz album filters unavailable tracks and selects policy format", func(t *testing.T) {
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/qobuz/album/alb1" {
				body := `{"album":{"id":"alb1","title":"Discovery","artist":"Daft Punk","hires":true,"samplingRate":96},"tracks":[` +
					`{"id":1,"title":"One More Time","artist":"Daft Punk","trackNumber":1,"streamable":true},` +
					`{"id":2,"title":"Blocked","artist":"Daft Punk","trackNumber":2,"streamable":false}]}`
				return jsonResponse(200, body), nil
			}
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		})}, 0)

		target, err := ResolveDirectURL(t.Context(), client, "https://open.qobuz.com/album/alb1", "flac_high")
		if err != nil {
			t.Fatalf("ResolveDirectURL failed: %v", err)
		}
		if len(target.Tasks) != 1 || target.Tasks[0].Track.Title != "One More Time" ||
			target.Format.ID != "7" || target.Label != "Daft Punk - Discovery" || target.SkippedUnavailable != 1 {
			t.Fatalf("unexpected DirectTarget: %+v", target)
		}
	})

	t.Run("TIDAL album probes lossless formats and falls back when probe fails", func(t *testing.T) {
		var formatsHits int
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/tidal/keys":
				return jsonResponse(200, `{"token":"tok","countryCode":"US"}`), nil
			case "/v1/albums/456":
				return jsonResponse(200, `{"id":456,"title":"Random Access Memories","artist":{"name":"Daft Punk"}}`), nil
			case "/v1/albums/456/tracks":
				return jsonResponse(200, `{"items":[{"id":10,"title":"Give Life Back to Music","trackNumber":1,"volumeNumber":1,"audioQuality":"LOSSLESS","mediaMetadata":{"tags":["HIRES_LOSSLESS"]},"allowStreaming":true,"artist":{"name":"Daft Punk"}}],"totalNumberOfItems":1}`), nil
			case "/api/tidal/formats":
				formatsHits++
				return jsonResponse(400, `{}`), nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})}, 0)

		target, err := ResolveDirectURL(t.Context(), client, "https://tidal.com/browse/album/456", "max")
		if err != nil {
			t.Fatalf("ResolveDirectURL TIDAL album failed: %v", err)
		}
		if formatsHits != 1 {
			t.Fatalf("expected 1 formats probe, got %d", formatsHits)
		}
		if len(target.Tasks) != 1 || target.Format.ID != "LOSSLESS" || !strings.Contains(target.Label, "Random Access Memories") {
			t.Fatalf("unexpected TIDAL DirectTarget: %+v", target)
		}
	})

	t.Run("Deezer album URL returns explicit unsupported error", func(t *testing.T) {
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("Deezer album URL should fail before hitting server: %s", r.URL)
			return nil, nil
		})}, 0)
		if _, err := ResolveDirectURL(t.Context(), client, "https://www.deezer.com/us/album/302127", "max"); err == nil {
			t.Fatal("expected error for Deezer album URL")
		}
	})

	t.Run("all-unavailable album returns clear error", func(t *testing.T) {
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			body := `{"album":{"id":"alb2","title":"Blocked","artist":"Art"},"tracks":[{"id":1,"title":"Gone","artist":"Art","streamable":false}]}`
			return jsonResponse(200, body), nil
		})}, 0)
		if _, err := ResolveDirectURL(t.Context(), client, "https://open.qobuz.com/album/alb2", "max"); err == nil {
			t.Fatal("expected error when all album tracks are unavailable")
		}
	})
}
