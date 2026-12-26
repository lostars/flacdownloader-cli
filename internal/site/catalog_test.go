package site

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"flacdownloader/internal/i18n"
)

func TestCatalogStatus(t *testing.T) {
	t.Run("Qobuz status", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: mainURL + "/api/qobuz/status", reply: `{"loggedIn":true}`})
		out, err := c.Status(t.Context(), Qobuz)
		if err != nil || out.LoggedIn == nil || !*out.LoggedIn {
			t.Fatalf("%+v %v", out, err)
		}
	})
	t.Run("TIDAL status", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: mainURL + "/api/tidal/status", reply: `{"download":false,"search":true}`})
		out, err := c.Status(t.Context(), Tidal)
		if err != nil || out.Download == nil || *out.Download || out.Search == nil || !*out.Search {
			t.Fatalf("%+v %v", out, err)
		}
	})
}

func TestCatalogSearch(t *testing.T) {
	for _, source := range []Source{Qobuz, Tidal} {
		t.Run(source.String(), func(t *testing.T) {
			endpoint := mainURL + "/api/" + string(source) + "/search"
			c := script(t, exchange{method: "GET", address: withQuery(endpoint, url.Values{"q": {"巴赫 & 钢琴"}, "offset": {"20"}}),
				reply: `{"tracks":[{"id":88,"title":"Piano","artists":[{"name":"Bach"},{"name":"Player"}],"durationMs":3500,"hires":true,"bitDepth":24,"samplingRate":96}],"has_more":true}`})
			got, err := c.Search(t.Context(), source, "巴赫 & 钢琴", 20)
			if err != nil || !got.HasMore || len(got.Tracks) != 1 || got.Tracks[0].Artist != "Bach, Player" || got.Tracks[0].Source != source {
				t.Fatalf("%+v %v", got, err)
			}
			if track := got.Tracks[0]; !track.Hires || track.BitDepth != 24 || track.SamplingRate != 96 {
				t.Fatalf("lost track quality fields: %+v", track)
			}
		})
	}
	t.Run("Deezer public search", func(t *testing.T) {
		c := script(t, exchange{method: "GET",
			address: withQuery(deezerURL+"/search", url.Values{"q": {"夜 & 日"}, "index": {"40"}, "limit": {"20"}}),
			reply:   `{"data":[{"id":"9","title":"Night","artist":{"name":"Artist"},"album":{"title":"Day","cover_xl":"https://covers.example/a"},"duration":3}],"next":"https://api.deezer.com/search?index=60"}`})
		got, err := c.Search(t.Context(), Deezer, "夜 & 日", 40)
		if err != nil || !got.HasMore || len(got.Tracks) != 1 || got.Tracks[0].Album != "Day" || got.Tracks[0].DurationMS != 3000 {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("Deezer station search fallback", func(t *testing.T) {
		c := script(t,
			exchange{method: "GET", address: deezerURL + "/search?index=0&limit=20&q=Night", reply: `{"error":{"code":4}}`},
			exchange{method: "GET", address: mainURL + "/search?index=0&q=Night", reply: `{"tracks":[{"id":"12","title":"Night","artist":"Artist","link":"https://www.deezer.com/track/12"}],"has_more":false}`})
		got, err := c.Search(t.Context(), Deezer, "Night", 0)
		if err != nil || got.HasMore || len(got.Tracks) != 1 || got.Tracks[0].URL != "https://www.deezer.com/track/12" {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestResolve(t *testing.T) {
	for _, source := range []Source{Qobuz, Tidal} {
		t.Run(source.String(), func(t *testing.T) {
			const location = "https://listen.example/track/42?x=a%2Bb"
			p := mainURL + "/api/" + string(source) + "/track"
			c := script(t, exchange{method: "GET", address: withQuery(p, url.Values{"url": {location}}), reply: `{"id":42,"title":"Track","artist":"Artist","trackNumber":9}`})
			got, err := c.Resolve(t.Context(), source, location)
			if err != nil || got.Source != source || got.ID != "42" || got.TrackNumber != 9 || got.URL == "" {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
	t.Run("Deezer public track", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: deezerURL + "/track/9", reply: `{"id":9,"title":"Track","artist":{"name":"Artist"},"track_position":3,"disk_number":2}`})
		got, err := c.Resolve(t.Context(), Deezer, "https://www.deezer.com/zh/track/9")
		if err != nil || got.TrackNumber != 3 || got.DiscNumber != 2 {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("Deezer resolve short link", func(t *testing.T) {
		link := "https://deezer.page.link/example"
		c := script(t, exchange{method: "GET", address: withQuery(mainURL+"/resolve", url.Values{"url": {link}}), reply: `{"id":"9","title":"Track","artist":"Artist","link":"https://www.deezer.com/track/9"}`})
		got, err := c.Resolve(t.Context(), Deezer, link)
		if err != nil || got.ID != "9" || got.URL != "https://www.deezer.com/track/9" {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestFormats(t *testing.T) {
	t.Run("Qobuz formats cached", func(t *testing.T) {
		location := "https://open.qobuz.com/track/42"
		p := withQuery(mainURL+"/api/qobuz/formats", url.Values{"url": {location}, "bd": {"24"}, "sr": {"192"}})
		c := script(t, exchange{method: "GET", address: p, reply: `{"formats":[{"id":27,"label":"Hi-Res"},{"id":5,"label":"MP3 320"}]}`})
		track := Track{Source: Qobuz, URL: location, BitDepth: 24, SamplingRate: 192}
		got, err := c.Formats(t.Context(), track)
		if err != nil || len(got) != 2 || got[0].Extension() != ".flac" || got[1].Extension() != ".mp3" {
			t.Fatalf("%+v %v", got, err)
		}
		// Second call hits the in-memory cache without making another HTTP request.
		cached, err := c.Formats(t.Context(), track)
		if err != nil || len(cached) != 2 || cached[0].ID != "27" {
			t.Fatalf("cached = %+v, err = %v", cached, err)
		}
	})
	t.Run("TIDAL formats cached", func(t *testing.T) {
		lossless := false
		c := script(t,
			exchange{method: "GET", address: mainURL + "/api/tidal/formats", reply: `{"formats":[{"id":"LOSSLESS","label":"FLAC"}]}`},
			exchange{method: "GET", address: mainURL + "/api/tidal/formats?lossless=0", status: 422, reply: `{"error":"solo_aac"}`})
		got, err := c.Formats(t.Context(), Track{Source: Tidal})
		if err != nil || len(got) != 1 || got[0].ID != "LOSSLESS" {
			t.Fatalf("%+v %v", got, err)
		}
		// Second lossless TIDAL query reuses cached formats with zero extra requests.
		cached, err := c.Formats(t.Context(), Track{Source: Tidal, ID: "other"})
		if err != nil || len(cached) != 1 || cached[0].ID != "LOSSLESS" {
			t.Fatalf("cached = %+v, err = %v", cached, err)
		}
		_, err = c.Formats(t.Context(), Track{Source: Tidal, Lossless: &lossless})
		var h *HTTPError
		if !errors.As(err, &h) || h.Code != "solo_aac" {
			t.Fatal(err)
		}
	})
}

func TestSearchAlbums(t *testing.T) {
	c := script(t, exchange{method: "GET", address: withQuery(mainURL+"/api/qobuz/albums/search", url.Values{"q": {"专辑"}, "offset": {"25"}}),
		reply: `{"albums":[{"id":"abcd","title":"Tape","artist":"Artist","version":"Deluxe","year":"2024","tracksCount":12,"bitDepth":24,"hires":true,"samplingRate":192}],"has_more":true}`})
	got, err := c.SearchAlbums(t.Context(), "专辑", 25)
	if err != nil || !got.HasMore || len(got.Albums) != 1 || len(got.Albums[0].Formats()) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	if album := got.Albums[0]; album.Version != "Deluxe" || album.Year != "2024" || album.TrackCount != 12 || album.BitDepth != 24 {
		t.Fatalf("lost album display fields: %+v", album)
	}
}

func TestAlbum(t *testing.T) {
	c := script(t, exchange{method: "GET", address: mainURL + "/api/qobuz/album/ab",
		reply: `{"album":{"id":"ab","title":"Tape","artist":"Artist","cover":"https://cover.example/a"},"tracks":[{"id":2,"title":"Two","discNumber":2,"trackNumber":2},{"id":1,"title":"One","discNumber":1,"trackNumber":4}]}`})
	got, err := c.Album(t.Context(), "ab")
	if err != nil || len(got.Tracks) != 2 || got.Tracks[0].ID != "1" || got.Tracks[0].DiscTotal != 2 || got.Tracks[1].AlbumArtist != "Artist" || got.Tracks[1].URL == "" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestSearchTidalAlbumsAndKeyRefresh(t *testing.T) {
	searchURL := withQuery(tidalAPIURL+"/search/albums", url.Values{
		"countryCode": {"US"}, "limit": {"24"}, "offset": {"0"}, "query": {"Queen"},
	})
	c := script(t,
		exchange{method: "GET", address: mainURL + "/api/tidal/keys",
			reply: `{"token":"tok1","countryCode":"US","expiresAt":4102444800000}`},
		exchange{method: "GET", address: searchURL, status: 401, check: func(r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok1" {
				t.Fatalf("auth = %q", r.Header.Get("Authorization"))
			}
		}},
		exchange{method: "GET", address: mainURL + "/api/tidal/keys",
			reply: `{"token":"tok2","countryCode":"US","expiresAt":4102444800000}`},
		exchange{method: "GET", address: searchURL, check: func(r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok2" {
				t.Fatalf("auth = %q", r.Header.Get("Authorization"))
			}
		}, reply: `{"totalNumberOfItems":30,"items":[{"id":534099001,"title":"The Platinum Collection","releaseDate":"2001-09-18","numberOfTracks":51,"numberOfVolumes":3,"upc":"602527724171","cover":"8e6261c8-e4c2-4637-8432-66444a8eb10c","audioQuality":"LOSSLESS","mediaMetadata":{"tags":["LOSSLESS","HIRES_LOSSLESS"]},"artists":[{"id":8992,"name":"Queen"}]}]}`},
	)
	got, err := c.SearchTidalAlbums(t.Context(), "Queen", 0)
	if err != nil || !got.HasMore || len(got.Albums) != 1 {
		t.Fatalf("got = %+v, err = %v", got, err)
	}
	album := got.Albums[0]
	if album.Source != Tidal || album.ID != "534099001" || album.Artist != "Queen" || album.Year != "2001" ||
		album.TrackCount != 51 || album.DiscCount != 3 || !album.Hires || album.Lossless == nil || !*album.Lossless ||
		album.Cover != "https://resources.tidal.com/images/8e6261c8/e4c2/4637/8432/66444a8eb10c/640x640.jpg" {
		t.Fatalf("unexpected tidal album: %+v", album)
	}
}

func TestTidalAlbumDetailAndMultiPageTracks(t *testing.T) {
	albumURL := withQuery(tidalAPIURL+"/albums/534099001", url.Values{"countryCode": {"US"}})
	tracksPage1 := withQuery(tidalAPIURL+"/albums/534099001/tracks", url.Values{"countryCode": {"US"}, "limit": {"50"}, "offset": {"0"}})
	tracksPage2 := withQuery(tidalAPIURL+"/albums/534099001/tracks", url.Values{"countryCode": {"US"}, "limit": {"50"}, "offset": {"1"}})
	c := script(t,
		exchange{method: "GET", address: mainURL + "/api/tidal/keys",
			reply: `{"token":"tok","countryCode":"US","expiresAt":4102444800000}`},
		exchange{method: "GET", address: albumURL,
			reply: `{"id":534099001,"title":"The Platinum Collection","releaseDate":"2001-09-18","copyright":"(P) 2000 Queen","upc":"602527724171","numberOfVolumes":2,"numberOfTracks":2,"cover":"8e6261c8-e4c2-4637-8432-66444a8eb10c","artists":[{"id":8992,"name":"Queen"}]}`},
		exchange{method: "GET", address: tracksPage1,
			reply: `{"totalNumberOfItems":2,"items":[{"id":2,"title":"Track D2","duration":200,"trackNumber":1,"volumeNumber":2,"isrc":"ISRC2","audioQuality":"LOSSLESS","mediaMetadata":{"tags":["LOSSLESS"]},"artists":[{"id":8992,"name":"Queen"}]}]}`},
		exchange{method: "GET", address: tracksPage2,
			reply: `{"totalNumberOfItems":2,"items":[{"id":1,"title":"Track D1","duration":355,"trackNumber":1,"volumeNumber":1,"isrc":"ISRC1","audioQuality":"LOSSLESS","mediaMetadata":{"tags":["LOSSLESS","HIRES_LOSSLESS"]},"artists":[{"id":8992,"name":"Queen"}]}]}`},
	)
	got, err := c.TidalAlbum(t.Context(), "534099001")
	if err != nil || got.Source != Tidal || len(got.Tracks) != 2 {
		t.Fatalf("got = %+v, err = %v", got, err)
	}
	if got.Tracks[0].ID != "1" || got.Tracks[1].ID != "2" {
		t.Fatalf("tracks not sorted by disc/track: %+v", got.Tracks)
	}
	t0 := got.Tracks[0]
	if t0.Source != Tidal || t0.URL != "https://tidal.com/browse/track/1" || t0.Album != "The Platinum Collection" ||
		t0.AlbumArtist != "Queen" || t0.DiscTotal != 2 || t0.TrackTotal != 1 || t0.Barcode != "602527724171" ||
		t0.Copyright != "(P) 2000 Queen" || t0.DurationMS != 355000 || !t0.Hires || t0.Cover == "" {
		t.Fatalf("unexpected enriched tidal track: %+v", t0)
	}
}

func TestTidalAlbumID(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  ID
	}{
		{"534099001", "534099001"},
		{"https://tidal.com/album/534099001", "534099001"},
		{"https://tidal.com/browse/album/534099001", "534099001"},
		{"https://listen.tidal.com/album/534099001/u", "534099001"},
		{"https://tidal.com/album/speak-now/35633893", "35633893"},
		{"https://tidal.com/album/speak-now/35633893/u", "35633893"},
		{"https://tidal.com/browse/album/speak-now/35633893", "35633893"},
		{"https://tidal.com/album/1989/12345678", "12345678"},
		{"https://tidal.com/album/35633893/track/35633894", "35633893"},
	} {
		got, err := TidalAlbumID(tc.input)
		if err != nil || got != tc.want {
			t.Errorf("TidalAlbumID(%q) = (%q, %v), want %q", tc.input, got, err, tc.want)
		}
	}
	for _, invalid := range []string{"", "not-a-number", "https://open.qobuz.com/album/abc", "https://tidal.com/track/534099001", "https://tidal.com/album/speak-now/track/35633894"} {
		if got, err := TidalAlbumID(invalid); err == nil {
			t.Errorf("TidalAlbumID(%q) unexpectedly accepted %q", invalid, got)
		}
	}
}

func TestTop(t *testing.T) {
	t.Run("web chart", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: mainURL + "/api/top/web",
			reply: `{"tops":{"global":[{"id":"22","title":"Tune","source":"deezer","artists":["Artist"]}]}}`})
		got, err := c.Top(t.Context())
		if err != nil || len(got) != 1 || got[0].URL != "https://www.deezer.com/track/22" || got[0].Artist != "Artist" {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("legacy chart fallback", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: mainURL + "/api/top/web", status: 404},
			exchange{method: "GET", address: mainURL + "/api/top", reply: `{"items":[{"id":22,"title":"Tune","source":"tidal"}]}`})
		got, err := c.Top(t.Context())
		if err != nil || len(got) != 1 || got[0].Source != Tidal {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestAlbumNotFoundFriendlyMessage(t *testing.T) {
	t.Run("qobuz 404", func(t *testing.T) {
		c := script(t, exchange{method: "GET", address: mainURL + "/api/qobuz/album/missing", status: 404, reply: `{"error":"not_found"}`})
		_, err := c.Album(t.Context(), "missing")
		if err == nil {
			t.Fatal("expected error for 404 album")
		}
		var h *HTTPError
		if !errors.As(err, &h) || h.Status != 404 {
			t.Fatalf("expected wrapped 404 HTTPError, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "isn't available in our region") && !strings.Contains(msg, "此专辑在我们的地区不可用") {
			t.Fatalf("unexpected 404 album message: %q", msg)
		}
	})

	t.Run("qobuz 503", func(t *testing.T) {
		c := script(t,
			exchange{method: "GET", address: mainURL + "/api/qobuz/album/down", status: 503},
			exchange{method: "GET", address: mainURL + "/api/qobuz/album/down", status: 503},
			exchange{method: "GET", address: mainURL + "/api/qobuz/album/down", status: 503},
		)
		_, err := c.Album(t.Context(), "down")
		if err == nil {
			t.Fatal("expected error for 503 album")
		}
		var h *HTTPError
		if !errors.As(err, &h) || h.Status != 503 {
			t.Fatalf("expected wrapped 503 HTTPError, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "Qobuz is unavailable right now") && !strings.Contains(msg, "Qobuz 暂时不可用") {
			t.Fatalf("unexpected 503 album message: %q", msg)
		}
	})

	t.Run("tidal 404", func(t *testing.T) {
		c := script(t,
			exchange{method: "GET", address: mainURL + "/api/tidal/keys", reply: `{"token":"tok","countryCode":"US"}`},
			exchange{method: "GET", address: tidalAPIURL + "/albums/999?countryCode=US", status: 404},
		)
		_, err := c.TidalAlbum(t.Context(), "999")
		if err == nil {
			t.Fatal("expected error for 404 TIDAL album")
		}
		var h *HTTPError
		if !errors.As(err, &h) || h.Status != 404 {
			t.Fatalf("expected wrapped 404 HTTPError, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "isn't available in our region") && !strings.Contains(msg, "此专辑在我们的地区不可用") {
			t.Fatalf("unexpected 404 TIDAL album message: %q", msg)
		}
	})
}

func TestSearchWithCustomLimit(t *testing.T) {
	t.Run("deezer direct custom limit", func(t *testing.T) {
		c := script(t, exchange{
			method:  "GET",
			address: deezerURL + "/search?index=0&limit=36&q=daft",
			reply:   `{"data":[{"id":1,"title":"One","link":"https://www.deezer.com/track/1","artist":{"name":"Daft"}}],"next":"https://api.deezer.com/search?index=36"}`,
		})
		got, err := c.SearchWithLimit(t.Context(), Deezer, "daft", 0, 36)
		if err != nil || len(got.Tracks) != 1 || !got.HasMore {
			t.Fatalf("unexpected deezer custom limit result: %+v %v", got, err)
		}
	})

	t.Run("tidal albums custom limit clamped to 50", func(t *testing.T) {
		c := script(t,
			exchange{method: "GET", address: mainURL + "/api/tidal/keys", reply: `{"token":"tok","countryCode":"US"}`},
			exchange{
				method:  "GET",
				address: tidalAPIURL + "/search/albums?countryCode=US&limit=50&offset=0&query=queen",
				reply:   `{"items":[{"id":10,"title":"Greatest Hits","artist":{"name":"Queen"}}],"totalNumberOfItems":60}`,
			},
		)
		got, err := c.SearchTidalAlbumsWithLimit(t.Context(), "queen", 0, 80)
		if err != nil || len(got.Albums) != 1 || !got.HasMore {
			t.Fatalf("unexpected tidal custom limit result: %+v %v", got, err)
		}
	})
}

func TestTopChartsRegionsAndSources(t *testing.T) {
	c := script(t, exchange{
		method:  "GET",
		address: mainURL + "/api/top/web",
		reply: `{
			"paises":[{"iso":"us","name":"United States"},{"iso":"fr","name":"France"}],
			"tuPais":"France",
			"tops":{
				"global":[{"id":"1","title":"Global Hit","source":"qobuz","artist":"A"}],
				"United States":[{"id":"2","title":"US Hit","source":"deezer","artist":"B"}],
				"France":[{"id":"3","title":"FR Hit","source":"qobuz","artist":"C"}]
			},
			"plataformas":{
				"qobuz":[{"id":"4","title":"Qobuz Hit","source":"qobuz","artist":"D"}],
				"tidal":[{"id":"5","title":"Tidal Hit","source":"tidal","artist":"E"}],
				"deezer":[{"id":"6","title":"Deezer Hit","source":"deezer","artist":"F"}]
			}
		}`,
	})
	charts, err := c.TopCharts(t.Context())
	if err != nil {
		t.Fatalf("TopCharts error: %v", err)
	}
	tabs := charts.Tabs()
	if len(tabs) != 6 {
		t.Fatalf("expected 6 tabs (global + 2 regions + 3 sources), got %d: %+v", len(tabs), tabs)
	}
	if def := charts.DefaultTabIndex(); def != 2 || tabs[def].Key != "France" {
		t.Fatalf("expected default tab France (idx 2), got idx=%d key=%q", def, tabs[def].Key)
	}
	if !tabs[3].IsSource || tabs[3].Source != Qobuz || len(tabs[3].Tracks) != 1 || tabs[3].Tracks[0].Title != "Qobuz Hit" {
		t.Fatalf("unexpected Qobuz source tab: %+v", tabs[3])
	}
}

func TestLocalizedRegionNamePeru(t *testing.T) {
	prev := i18n.Current()
	t.Cleanup(func() { i18n.Set(prev) })

	i18n.Set(i18n.ZH)
	if got := localizedRegionName("PE", "Peru"); got != "秘鲁" {
		t.Fatalf("localizedRegionName(PE, Peru) in ZH = %q, want 秘鲁", got)
	}
	if got := localizedRegionName("", "Peru"); got != "秘鲁" {
		t.Fatalf("localizedRegionName(\"\", Peru) in ZH = %q, want 秘鲁", got)
	}
	i18n.Set(i18n.EN)
	if got := localizedRegionName("PE", "Peru"); got != "Peru" {
		t.Fatalf("localizedRegionName(PE, Peru) in EN = %q, want Peru", got)
	}
}

func TestSelectFormat(t *testing.T) {
	qobuz := []Format{
		{ID: "6", Label: "FLAC CD"},
		{ID: "5", Label: "MP3 320"},
		{ID: "7", Label: "FLAC 24-bit / 96 kHz"},
		{ID: "27", Label: "FLAC 24-bit / 192 kHz"},
	}
	tidal := []Format{
		{ID: "HI_RES_LOSSLESS", Label: "FLAC 24-bit Hi-Res"},
		{ID: "LOSSLESS", Label: "FLAC CD"},
	}
	deezer := []Format{
		{ID: "flac", Label: "FLAC"},
		{ID: "mp3_320", Label: "MP3 320"},
		{ID: "mp3_128", Label: "MP3 128"},
	}

	cases := []struct {
		name    string
		options []Format
		policy  string
		wantID  ID
	}{
		{"qobuz max", qobuz, "max", "27"},
		{"qobuz flac_high", qobuz, "flac_high", "7"},
		{"qobuz flac_cd", qobuz, "flac_cd", "6"},
		{"qobuz mp3_320", qobuz, "mp3_320", "5"},
		{"qobuz mp3_128 fallback", qobuz, "mp3_128", "5"},
		{"tidal max", tidal, "max", "HI_RES_LOSSLESS"},
		{"tidal flac_high", tidal, "flac_high", "HI_RES_LOSSLESS"},
		{"tidal flac_cd", tidal, "flac_cd", "LOSSLESS"},
		{"tidal mp3_320 fallback", tidal, "mp3_320", "LOSSLESS"},
		{"deezer max", deezer, "max", "flac"},
		{"deezer flac_high fallback", deezer, "flac_high", "flac"},
		{"deezer flac_cd", deezer, "flac_cd", "flac"},
		{"deezer mp3_320", deezer, "mp3_320", "mp3_320"},
		{"deezer mp3_128", deezer, "mp3_128", "mp3_128"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SelectFormat(tc.options, tc.policy)
			if !ok || got.ID != tc.wantID {
				t.Fatalf("SelectFormat(%s) = (%+v, %v), want ID=%q", tc.policy, got, ok, tc.wantID)
			}
		})
	}
}

func TestAlbumWithFormats(t *testing.T) {
	okJSON := func(body string) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
	}
	t.Run("TIDAL probes first available lossless track and propagates cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var formatsHits int
		client := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/tidal/keys":
				return okJSON(`{"token":"tok","countryCode":"US"}`), nil
			case "/v1/albums/777":
				return okJSON(`{"id":777,"title":"Album","artist":{"name":"Art"}}`), nil
			case "/v1/albums/777/tracks":
				body := `{"items":[` +
					`{"id":1,"title":"Unavail","trackNumber":1,"volumeNumber":1,"audioQuality":"LOSSLESS","allowStreaming":false,"artist":{"name":"Art"}},` +
					`{"id":2,"title":"Lossless","trackNumber":2,"volumeNumber":1,"audioQuality":"LOSSLESS","mediaMetadata":{"tags":["HIRES_LOSSLESS"]},"allowStreaming":true,"artist":{"name":"Art"}}` +
					`],"totalNumberOfItems":2}`
				return okJSON(body), nil
			case "/api/tidal/formats":
				formatsHits++
				cancel()
				return nil, context.Canceled
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})}, 0)

		if _, _, err := client.AlbumWithFormats(ctx, Tidal, "777"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Formats probe, got %v", err)
		}
		if formatsHits != 1 {
			t.Fatalf("expected 1 formats probe on first available lossless track, got %d", formatsHits)
		}
	})

	t.Run("Qobuz returns album and derived formats", func(t *testing.T) {
		client := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/qobuz/album/q1" {
				body := `{"album":{"id":"q1","title":"QAlb","artist":"QArt","hires":true,"samplingRate":96},"tracks":[{"id":1,"title":"T1","artist":"QArt","trackNumber":1}]}`
				return okJSON(body), nil
			}
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		})}, 0)
		alb, opts, err := client.AlbumWithFormats(t.Context(), Qobuz, "q1")
		if err != nil {
			t.Fatalf("AlbumWithFormats Qobuz failed: %v", err)
		}
		if alb.Title != "QAlb" || len(opts) != 3 {
			t.Fatalf("unexpected Qobuz result: alb=%+v opts=%+v", alb, opts)
		}
	})
}

func TestClassifyURL(t *testing.T) {
	cases := []struct {
		raw  string
		want URLTarget
	}{
		{"https://open.qobuz.com/album/abc123", URLTarget{Kind: URLAlbum, Source: Qobuz, AlbumID: "abc123"}},
		{"https://open.qobuz.com/track/998877", URLTarget{Kind: URLTrack, Source: Qobuz}},
		{"https://tidal.com/album/speak-now/35633893", URLTarget{Kind: URLAlbum, Source: Tidal, AlbumID: "35633893"}},
		{"https://tidal.com/album/35633893/track/35633894", URLTarget{Kind: URLTrack, Source: Tidal}},
		{"https://tidal.com/browse/track/534099001", URLTarget{Kind: URLTrack, Source: Tidal}},
		{"https://www.deezer.com/track/12345", URLTarget{Kind: URLTrack, Source: Deezer}},
		{"https://www.deezer.com/en/album/12345", URLTarget{Kind: URLUnsupportedAlbum, Source: Deezer}},
		{"https://example.com/album/12345", URLTarget{}},
		{"not a url", URLTarget{}},
	}
	for _, tc := range cases {
		if got := ClassifyURL(tc.raw); got != tc.want {
			t.Errorf("ClassifyURL(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
	}
}
