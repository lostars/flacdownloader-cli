package site

import (
	"errors"
	"net/url"
	"testing"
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
	t.Run("Qobuz formats", func(t *testing.T) {
		location := "https://open.qobuz.com/track/42"
		p := withQuery(mainURL+"/api/qobuz/formats", url.Values{"url": {location}, "bd": {"24"}, "sr": {"192"}})
		c := script(t, exchange{method: "GET", address: p, reply: `{"formats":[{"id":27,"label":"Hi-Res"},{"id":5,"label":"MP3 320"}]}`})
		got, err := c.Formats(t.Context(), Track{Source: Qobuz, URL: location, BitDepth: 24, SamplingRate: 192})
		if err != nil || len(got) != 2 || got[0].Extension() != ".flac" || got[1].Extension() != ".mp3" {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("TIDAL formats", func(t *testing.T) {
		lossless := false
		c := script(t,
			exchange{method: "GET", address: mainURL + "/api/tidal/formats", reply: `{"formats":[{"id":"LOSSLESS","label":"FLAC"}]}`},
			exchange{method: "GET", address: mainURL + "/api/tidal/formats?lossless=0", status: 422, reply: `{"error":"solo_aac"}`})
		got, err := c.Formats(t.Context(), Track{Source: Tidal})
		if err != nil || len(got) != 1 || got[0].ID != "LOSSLESS" {
			t.Fatalf("%+v %v", got, err)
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
