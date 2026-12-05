package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"flacdownloader/internal/config"
	"flacdownloader/internal/download"
	"flacdownloader/internal/site"
)

type audioTestTransport func(*http.Request) (*http.Response, error)

func (f audioTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type pendingAudio struct{ context.Context }

func (b pendingAudio) Read([]byte) (int, error) {
	<-b.Done()
	return 0, b.Err()
}

func (pendingAudio) Close() error { return nil }

func TestQueueShowsDefaultLimitAndLiveParallelConnections(t *testing.T) {
	cfg := config.Defaults()
	cfg.AlbumTrackIntervalMS = 0
	cfg.FDSP = grant(time.Now().Add(time.Minute))
	m := testModel(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m.ctx = ctx
	reached := make(chan string, 4)
	transport := audioTestTransport(func(req *http.Request) (*http.Response, error) {
		var result string
		switch {
		case req.URL.Path == "/prepare":
			result = `{"t":"concurrency-test"}`
		case req.URL.Path == "/qobuz-asset" || req.URL.Path == "/tidal-asset":
			defer func() { _ = req.Body.Close() }()
			var params struct{ URL string }
			if err := json.NewDecoder(req.Body).Decode(&params); err != nil {
				return nil, err
			}
			id := strings.TrimPrefix(params.URL, "https://catalog.example/track/")
			result = fmt.Sprintf(`{"u":"https://cdn.example/audio/%s","n":"%s.flac","s":64}`, id, id)
		case strings.HasPrefix(req.URL.Path, "/audio/") || req.URL.Path == "/cdn":
			reached <- req.URL.Hostname()
			return &http.Response{
				StatusCode: 200, ContentLength: 64, Body: pendingAudio{req.Context()},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected request to %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
	})
	m.client = site.New(&http.Client{Transport: transport}, 0)
	m.Update(key(tea.KeyTab))
	assertCounts := func(want string) {
		t.Helper()
		if content := ansi.Strip(m.View().Content); !strings.Contains(content, want) {
			t.Fatalf("queue did not show %q:\n%s", want, content)
		}
	}
	assertCounts("站点 0/2 · 源站 0/2")

	for _, source := range []site.Source{site.Qobuz, site.Tidal} {
		album := site.Album{ID: site.ID(source), Title: source.String()}
		var tasks []download.Task
		for i := range 3 {
			id := fmt.Sprintf("%s-%d", source, i+1)
			tasks = append(tasks, download.Task{
				Track:  site.Track{ID: site.ID(id), Source: source, URL: "https://catalog.example/track/" + id},
				Format: site.Format{ID: "6", Label: "FLAC"},
				Album:  &album,
			})
		}
		m.enqueue(tasks, album.Title)
	}
	requests := make(map[string]int)
	for range 4 {
		select {
		case host := <-reached:
			requests[host]++
		case <-ctx.Done():
			t.Fatalf("parallel audio requests timed out: %v", requests)
		}
	}
	if requests["cdn.example"] != 2 || requests["dl.flacdownloader.com"] != 2 {
		t.Fatalf("unexpected audio concurrency: %v", requests)
	}
	if len(m.queue.items) != 2 || len(m.queue.runs) != 4 ||
		m.queue.track(trackKey{track: 2}).state != queued ||
		m.queue.track(trackKey{job: 1, track: 2}).state != queued {
		t.Fatal("each album should be one queue entry with two active tracks and one awaiting a slot")
	}
	assertCounts("站点 2/2 · 源站 2/2")

	drain := func(key trackKey) {
		t.Helper()
		events := m.queue.runs[key].events
		for {
			select {
			case event, ok := <-events:
				if !ok {
					t.Fatal("worker closed without reporting cancellation")
				}
				m.Update(event)
				if _, active := m.queue.runs[key]; !active {
					return
				}
			case <-ctx.Done():
				t.Fatal("worker did not stop")
			}
		}
	}
	// Releasing one source slot lets the third track start while the second is still streaming.
	first := trackKey{}
	m.queue.runs[first].cancel()
	drain(first)
	select {
	case host := <-reached:
		if host != "cdn.example" {
			t.Fatalf("the wrong group advanced: %s", host)
		}
	case <-ctx.Done():
		t.Fatal("the next track did not use the freed download slot")
	}
	assertCounts("站点 2/2 · 源站 2/2")

	m.cancelJob(1)
	drain(trackKey{job: 1})
	drain(trackKey{job: 1, track: 1})
	if m.queue.items[1].state() != canceled {
		t.Fatal("canceling the album left tracks in the queue")
	}
	assertCounts("站点 0/2 · 源站 2/2")

	m.cancelJob(0)
	for _, key := range []trackKey{{track: 1}, {track: 2}} {
		drain(key)
	}
	assertCounts("站点 0/2 · 源站 0/2")
}
