package site

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAsset(t *testing.T) {
	for _, source := range []Source{Qobuz, Tidal} {
		t.Run(source.String(), func(t *testing.T) {
			format := Format{ID: "6", Label: "FLAC CD"}
			if source == Tidal {
				format = Format{ID: "LOSSLESS", Label: "FLAC"}
			}
			host := mainURL + "/" + string(source) + "-asset"
			raw := "https://media.example/asset?arg=%2f%2B"
			track := Track{Source: source, ID: "42", URL: "https://listen.example/42", Title: "Title", Artist: "Artist", Album: "Album",
				AlbumArtist: "Album artist", DurationMS: 2500, TrackNumber: 2, TrackTotal: 10}
			c := script(t, exchange{method: "POST", address: host, token: "permit",
				reply: `{"u":"` + raw + `","n":"Title.flac","q":"FLAC CD","s":17,"m":{"title":"Tagged title","track":2}}`,
				check: func(r *http.Request) {
					input := body(t, r)
					if input["url"] != track.URL || input["title"] != track.Title || input["duration"] != float64(3) || input["trackNumber"] != float64(2) {
						t.Fatalf("body = %v", input)
					}
					if source == Qobuz {
						if input["formatId"] != float64(6) || input["fuente"] != "album" || input["trackTotal"] != float64(10) || input["albumArtist"] != "Album artist" {
							t.Fatalf("Qobuz body = %v", input)
						}
					} else if input["formatId"] != "LOSSLESS" || input["id"] != float64(42) || input["fuente"] != nil {
						t.Fatalf("TIDAL body = %v", input)
					}
				}})
			got, err := c.Asset(t.Context(), Permit{Token: "permit"}, track, format, source == Qobuz)
			if err != nil || got.URL != raw || got.Size != 17 || got.Metadata.Track != "2" || got.Metadata.Title != "Tagged title" {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
	t.Run("Deezer direct asset", func(t *testing.T) {
		raw := "https://e-cdns-proxy-a.dzcdn.net/mobile/1/example"
		keyHex := "0123456789abcdef0123456789abcdef"
		track := Track{Source: Deezer, ID: "42", URL: "https://www.deezer.com/track/42", Title: "Title", Artist: "Artist"}
		c := script(t, exchange{method: "POST", address: mainURL + "/asset", token: "permit",
			reply: `{"u":"` + raw + `","k":"` + keyHex + `","n":"Artist - Title.flac","q":"FLAC","fmt":"flac","s":"1234","m":{"title":"Tagged","genre":["Pop","Dance"],"composer":["A","B"],"explicit":1,"duration":230.5,"bpm":186.23,"source_id":42}}`,
			check: func(r *http.Request) {
				input := body(t, r)
				if input["url"] != track.URL || input["title"] != "Title" || input["artist"] != "Artist" ||
					input["format"] != "flac" || input["accept_fallback"] != false {
					t.Fatalf("Deezer asset body = %v", input)
				}
			}})
		got, err := c.Asset(t.Context(), Permit{Token: "permit"}, track, Format{ID: "flac", Label: "FLAC"}, false)
		if err != nil || got.URL != raw || got.Key != keyHex || got.Format != "flac" || got.Size != 1234 ||
			got.Metadata.SourceID != "42" || got.Metadata.Genre != "Pop, Dance" || got.Metadata.Composer != "A, B" ||
			got.Metadata.Explicit == nil || !*got.Metadata.Explicit {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("Deezer missing key rejected", func(t *testing.T) {
		c := script(t, exchange{method: "POST", address: mainURL + "/asset", reply: `{"u":"https://media.example/a","n":"Track.flac"}`})
		if _, err := c.Asset(t.Context(), Permit{}, Track{Source: Deezer}, Format{ID: "flac"}, false); !errors.Is(err, ErrDelivery) {
			t.Fatal(err)
		}
	})
	t.Run("Deezer 409 quality unavailable", func(t *testing.T) {
		c := script(t,
			exchange{method: "POST", address: mainURL + "/asset", status: 409, reply: `{"error":"flac_unavailable"}`},
			exchange{method: "POST", address: mainURL + "/asset", status: 409, reply: `{"error":"quality_unavailable","asked":"flac","available":"mp3_320"}`},
		)
		_, err := c.Asset(t.Context(), Permit{}, Track{Source: Deezer}, Format{ID: "flac"}, false)
		var h *HTTPError
		if !errors.As(err, &h) || h.Status != 409 || h.Code != "flac_unavailable" {
			t.Fatalf("got %v", err)
		}
		_, err = c.Asset(t.Context(), Permit{}, Track{Source: Deezer}, Format{ID: "flac"}, false)
		if !errors.As(err, &h) || h.Status != 409 || h.Code != "quality_unavailable" || h.Asked != "flac" || h.Available != "mp3_320" {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("Qobuz 404 region unavailable", func(t *testing.T) {
		c := script(t, exchange{method: "POST", address: mainURL + "/qobuz-asset", status: 404, reply: `{"error":"not_found","motivo":"region"}`})
		_, err := c.Asset(t.Context(), Permit{}, Track{Source: Qobuz}, Format{ID: "6"}, true)
		var h *HTTPError
		if !errors.As(err, &h) || !h.IsRegionUnavailable() || h.Reason != "region" {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("missing asset", func(t *testing.T) {
		c := script(t, exchange{method: "POST", address: mainURL + "/qobuz-asset", reply: `{"n":"Track.flac"}`})
		if _, err := c.Asset(t.Context(), Permit{}, Track{Source: Qobuz}, Format{}, false); !errors.Is(err, ErrDelivery) {
			t.Fatal(err)
		}
	})
}

func TestQueue(t *testing.T) {
	for _, tc := range []struct {
		source             Source
		endpoint, response string
	}{
		{Deezer, "/download", `{"job_id":"job42"}`},
		{Qobuz, "/api/qobuz/queue", `{"id":"job42"}`},
		{Tidal, "/api/tidal/queue", `{"id":"job42"}`},
	} {
		t.Run(tc.source.String(), func(t *testing.T) {
			c := script(t, exchange{method: "POST", address: mainURL + tc.endpoint, token: "permit", reply: tc.response, check: func(r *http.Request) {
				input := body(t, r)
				if input["url"] != "https://listen.example/9" || input["title"] != "song" {
					t.Fatalf("body = %v", input)
				}
				key := "formatId"
				if tc.source == Deezer {
					key = "format"
				}
				if input[key] != "flac" || input["fuente"] != nil {
					t.Fatalf("body = %v", input)
				}
			}})
			got, err := c.Queue(t.Context(), Permit{Token: "permit"}, Track{Source: tc.source, URL: "https://listen.example/9", Title: "song"}, Format{ID: "flac"})
			if err != nil || got != "job42" {
				t.Fatalf("%q %v", got, err)
			}
		})
	}
	t.Run("ambiguous submit is not retried", func(t *testing.T) {
		c := script(t, exchange{method: "POST", address: mainURL + "/api/tidal/queue", status: 503})
		if _, err := c.Queue(t.Context(), Permit{}, Track{Source: Tidal}, Format{}); !errors.Is(err, ErrUncertain) {
			t.Fatal(err)
		}
	})
}

func TestJobs(t *testing.T) {
	for _, tc := range []struct {
		source            Source
		endpoint, fileKey string
	}{
		{Deezer, "/status/", "filename"}, {Qobuz, "/api/qobuz/jobs/", "file"}, {Tidal, "/api/tidal/jobs/", "file"},
	} {
		t.Run(tc.source.String(), func(t *testing.T) {
			location := mainURL + tc.endpoint + "a%2Fb"
			c := script(t,
				exchange{method: "GET", address: location, reply: `{"status":"waiting","progress":12}`},
				exchange{method: "GET", address: location, reply: `{"status":"done","` + tc.fileKey + `":"file.flac","pretty_name":"音乐.flac","size_bytes":42,"quality":"flac"}`},
				exchange{method: "GET", address: location, reply: `{"status":"error","error":"no_disponible","error_type":"structural"}`})
			got, err := c.Job(t.Context(), tc.source, "a/b")
			if err != nil || got.Status != "waiting" {
				t.Fatalf("%+v %v", got, err)
			}
			got, err = c.Job(t.Context(), tc.source, "a/b")
			if err != nil || got.Status != "done" || got.Object() != "file.flac" || got.Name() != "音乐.flac" || got.Size != 42 {
				t.Fatalf("%+v %v", got, err)
			}
			got, err = c.Job(t.Context(), tc.source, "a/b")
			if err != nil || got.Status != "error" || got.Error != "no_disponible" || got.ErrorType != "structural" {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestQueueMedia(t *testing.T) {
	for _, tc := range []struct {
		source Source
		path   string
	}{
		{Deezer, "/file/"}, {Qobuz, "/qobuz/files/"}, {Tidal, "/tidal/files/"},
	} {
		t.Run(tc.source.String(), func(t *testing.T) {
			file := "obj #1.flac"
			j := Job{Filename: file, PrettyName: "艺术家 + 曲名.flac"}
			location, err := JobLocation(tc.source, j)
			if err != nil {
				t.Fatal(err)
			}
			expect := withQuery(filesURL+tc.path+"obj%20%231.flac", url.Values{"name": {j.PrettyName}})
			c := script(t, exchange{method: "GET", address: expect, reply: "fLaC"})
			resp, err := c.Media(t.Context(), location, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			payload, err := io.ReadAll(resp.Body)
			if err != nil || string(payload) != "fLaC" {
				t.Fatalf("%q %v", payload, err)
			}
			if _, err := JobLocation(tc.source, Job{File: "../secret"}); err == nil {
				t.Fatal("accepted traversal")
			}
		})
	}
}

func TestReceipts(t *testing.T) {
	for _, tc := range []struct {
		source   Source
		endpoint string
	}{
		{Deezer, "/api/deezer/download-done"}, {Qobuz, "/qobuz-asset-done"}, {Tidal, "/tidal-asset-done"},
	} {
		t.Run(tc.source.String(), func(t *testing.T) {
			c := script(t, exchange{method: "POST", address: mainURL + tc.endpoint, status: 204, check: func(r *http.Request) {
				input := body(t, r)
				if input["ok"] != true {
					t.Fatal(input)
				}
				if tc.source == Deezer {
					if input["job_id"] != "job-9" || len(input) != 2 {
						t.Fatal(input)
					}
				} else if input["quality"] != "FLAC" || input["size"] != float64(27) || input["filename"] != "曲.flac" {
					t.Fatal(input)
				}
			}})
			if err := c.Done(t.Context(), tc.source, "job-9", Receipt{OK: true, Quality: "FLAC", Filename: "曲.flac", Size: 27}); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("Deezer direct asset-done", func(t *testing.T) {
		c := script(t, exchange{method: "POST", address: mainURL + "/asset-done", status: 204, check: func(r *http.Request) {
			input := body(t, r)
			if input["ok"] != true || input["url"] != "https://www.deezer.com/track/42" ||
				input["quality"] != "FLAC" || input["filename"] != "曲.flac" || input["size"] != float64(27) {
				t.Fatal(input)
			}
		}})
		if err := c.Done(t.Context(), Deezer, "", Receipt{
			OK: true, URL: "https://www.deezer.com/track/42", Title: "曲", Artist: "艺人",
			Quality: "FLAC", Filename: "曲.flac", Size: 27,
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDirectAndProxy(t *testing.T) {
	const signed = "https://media.example/a?value=%2B%2f"
	for _, tc := range []struct {
		name, location string
		status         int
	}{
		{"direct partial", signed, 206}, {"direct expired", signed, 403}, {"direct exhausted", signed, 416},
		{"proxy", Proxy(signed), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.location
			if tc.name == "proxy" {
				want = withQuery(filesURL+"/cdn", url.Values{"url": {signed}})
			}
			c := script(t, exchange{method: "GET", address: want, status: tc.status, reply: "payload", check: func(r *http.Request) {
				if r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Range") != "bytes=12-" || r.Header.Get("If-Range") != `"strong"` || r.Header.Get("Authorization") != "" {
					t.Fatalf("headers = %v", r.Header)
				}
			}})
			resp, err := c.Media(t.Context(), tc.location, http.Header{"Range": {"bytes=12-"}, "If-Range": {`"strong"`}, "Authorization": {"private"}})
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatal(resp.StatusCode)
			}
		})
	}
	t.Run("unsafe redirect", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: signed, status: 302, headers: http.Header{"Location": {"http://localhost/file"}}})
		resp, err := c.Media(t.Context(), signed, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusFound {
			t.Fatal(resp.StatusCode)
		}
	})
}

func TestCover(t *testing.T) {
	const location = "https://covers.example/a?size=1200"
	address := withQuery(mainURL+"/cover", url.Values{"url": {location}})
	c := script(t, exchange{method: "GET", address: address, reply: "image"}, exchange{method: "GET", address: address, status: 404})
	data, err := c.Cover(t.Context(), location)
	if err != nil || string(data) != "image" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := c.Cover(t.Context(), location); err == nil {
		t.Fatal("accepted 404")
	}
}

func TestPreviewCoverDirectCDNAndFallback(t *testing.T) {
	const directURL = "https://static.qobuz.com/images/covers/oc/tl/aaxbhau9jtloc_300.jpg"
	proxyURL := withQuery(mainURL+"/cover", url.Values{"url": {directURL}})

	t.Run("direct CDN bypasses site request_interval_ms rate limit", func(t *testing.T) {
		var hits int
		c := New(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != directURL {
				t.Fatalf("expected direct CDN request %s, got %s", directURL, req.URL.String())
			}
			hits++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("jpeg"))}, nil
		})}, 5*time.Second)

		start := time.Now()
		for range 2 {
			data, err := c.PreviewCover(t.Context(), directURL)
			if err != nil || string(data) != "jpeg" {
				t.Fatalf("PreviewCover failed: %q %v", data, err)
			}
		}
		if elapsed := time.Since(start); elapsed > time.Second || hits != 2 {
			t.Fatalf("expected direct preview covers without 5s rate-limit wait, elapsed=%v hits=%d", elapsed, hits)
		}
	})

	t.Run("404 on direct CDN does not waste /cover fallback", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: directURL, status: 404})
		if _, err := c.PreviewCover(t.Context(), directURL); err == nil {
			t.Fatal("expected error for 404")
		}
	})

	t.Run("502 on direct CDN falls back to /cover proxy", func(t *testing.T) {
		c := script(t,
			exchange{method: "GET", address: directURL, status: 502},
			exchange{method: "GET", address: proxyURL, reply: "proxied"},
		)
		data, err := c.PreviewCover(t.Context(), directURL)
		if err != nil || string(data) != "proxied" {
			t.Fatalf("expected fallback to /cover proxy, got %q %v", data, err)
		}
	})

	t.Run("cooled direct cover CDN skips direct fetch and uses /cover proxy", func(t *testing.T) {
		var directHits, proxyHits int
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Hostname() == "static.qobuz.com" {
				directHits++
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"60"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			proxyHits++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("proxy-img"))}, nil
		})}, 0)
		if got, err := c.PreviewCover(t.Context(), directURL); err != nil || string(got) != "proxy-img" {
			t.Fatalf("first PreviewCover = (%q, %v)", got, err)
		}
		if got, err := c.PreviewCover(t.Context(), directURL); err != nil || string(got) != "proxy-img" {
			t.Fatalf("second PreviewCover = (%q, %v)", got, err)
		}
		if directHits != 1 || proxyHits != 2 {
			t.Fatalf("expected cooled CDN to skip second direct fetch: direct=%d proxy=%d", directHits, proxyHits)
		}
	})
}
