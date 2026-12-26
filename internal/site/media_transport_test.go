package site

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMediaDownloadLimitEnforcedAcrossHosts(t *testing.T) {
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 0, 2)

	open := func(location string) *http.Response {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		t.Cleanup(cancel)
		resp, err := client.Media(ctx, location, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}
	expectWaiting := func(location string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		resp, err := client.Media(ctx, location, nil)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("request did not wait for a download slot: %v", err)
		}
	}

	siteBody := open("https://dl.flacdownloader.com/cdn")
	sourceBody := open("https://media.example.com/track")
	expectWaiting("https://flacdownloader.com/third")
	expectWaiting("https://other.example.com/third")

	if data, err := client.Cover(t.Context(), "https://art.example.com/image"); err != nil || string(data) != "audio" {
		t.Fatalf("cover occupied an audio slot: %q, %v", data, err)
	}
	_ = siteBody.Body.Close()
	open("https://other.example.com/replacement")
	expectWaiting("https://dl.flacdownloader.com/still-waiting")
	_ = sourceBody.Body.Close()
	open("https://dl.flacdownloader.com/replacement")
}

func TestMediaRedirectReacquiresSlot(t *testing.T) {
	redirect := make(chan struct{}, 1)
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/redirect" {
			redirect <- struct{}{}
			return &http.Response{
				StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://dl.flacdownloader.com/final"}},
				Body: io.NopCloser(strings.NewReader("")),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 0, 2)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	held, err := client.Media(ctx, "https://dl.flacdownloader.com/held", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Body.Close() }()
	resp, err := client.Media(ctx, "https://upstream.example.com/redirect", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Request.URL.Hostname() != "dl.flacdownloader.com" {
		_ = resp.Body.Close()
		t.Fatalf("unexpected redirect target: %s", resp.Request.URL)
	}
	_ = resp.Body.Close()
	select {
	case <-redirect:
	default:
		t.Fatal("redirect was not attempted")
	}
}

func TestMediaTransportErrorReleasesSlot(t *testing.T) {
	calls := 0
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("network disconnected")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 0, 1)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := client.Media(ctx, "https://media.example.com/broken", nil); err == nil {
		t.Fatal("expected a connection error")
	}
	resp, err := client.Media(ctx, "https://media.example.com/retry", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

func TestMediaCooldownDoesNotBlockOtherHostSlots(t *testing.T) {
	waitStarted := make(chan struct{}, 1)
	unblockWait := make(chan struct{})
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})}, 0, 1)
	client.wait = func(ctx context.Context, d time.Duration) error {
		select {
		case waitStarted <- struct{}{}:
		default:
		}
		select {
		case <-unblockWait:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	client.rateLimited("cooled.example.com", "60")

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	cooledDone := make(chan error, 1)
	go func() {
		resp, err := client.Media(ctx, "https://cooled.example.com/file", nil)
		if resp != nil {
			_ = resp.Body.Close()
		}
		cooledDone <- err
	}()
	select {
	case <-waitStarted:
	case <-ctx.Done():
		t.Fatal("cooled host did not enter cooldown wait")
	}

	// Another source host must still acquire the single source slot immediately.
	resp, err := client.Media(ctx, "https://healthy.example.com/file", nil)
	if err != nil {
		t.Fatalf("healthy host blocked by cooled host: %v", err)
	}
	_ = resp.Body.Close()
	cancel()
	close(unblockWait)
	if err := <-cooledDone; err == nil {
		t.Fatal("expected error from canceled cooled host")
	}
}

func TestZeroDownloadLimitsDoNotDeadlock(t *testing.T) {
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})}, 0, 0)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	resp, err := client.Media(ctx, "https://media.example.com/ok", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

func TestRequestIntervalOnlyPacesSiteAPIs(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	var waits []time.Duration
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/maintenance" {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"enabled":false}`))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 300*time.Millisecond, 2)
	client.now = func() time.Time { return now }
	client.wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		now = now.Add(d)
		return nil
	}

	// Audio downloads (both dl.flacdownloader.com and third-party CDN) and covers must not wait on request_interval_ms.
	for _, loc := range []string{
		"https://dl.flacdownloader.com/track1",
		"https://dl.flacdownloader.com/track2",
		"https://cdn.example.com/track3",
		"https://cdn.example.com/track4",
	} {
		resp, err := client.Media(t.Context(), loc, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if _, err := client.Cover(t.Context(), "https://art.example.com/1.jpg"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Cover(t.Context(), "https://art.example.com/2.jpg"); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 0 {
		t.Fatalf("media/cover requests should not be throttled by request_interval_ms, got waits=%v", waits)
	}

	// FlacDownloader site API requests are paced by request_interval_ms.
	if _, err := client.Maintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Maintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 1 || waits[0] != 300*time.Millisecond {
		t.Fatalf("expected single 300ms site API pacing wait, got %v", waits)
	}

	// Setting interval=0 disables site API pacing cleanly.
	waits = nil
	client.interval = 0
	if _, err := client.Maintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Maintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 0 {
		t.Fatalf("interval=0 should not wait, got %v", waits)
	}
}

func TestSetDownloadLimitWakesWaiters(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{})
	client := NewWithDownloadLimit(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/first" {
			close(firstStarted)
			<-releaseFirst
		} else {
			close(secondStarted)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})}, 0, 1)

	done1 := make(chan error, 1)
	go func() {
		resp, err := client.Media(t.Context(), "https://cdn.example.com/first", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		done1 <- err
	}()
	<-firstStarted

	done2 := make(chan error, 1)
	go func() {
		resp, err := client.Media(t.Context(), "https://cdn.example.com/second", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		done2 <- err
	}()

	// Increasing limit from 1 to 2 wakes the waiting second download immediately.
	client.SetDownloadLimit(2)
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("SetDownloadLimit(2) did not wake blocked download")
	}
	if err := <-done2; err != nil {
		t.Fatalf("second download failed: %v", err)
	}
	close(releaseFirst)
	if err := <-done1; err != nil {
		t.Fatalf("first download failed: %v", err)
	}
	if got := client.DownloadActivity(); got.Active != 0 || got.Limit != 2 {
		t.Fatalf("unexpected DownloadActivity = %+v", got)
	}
}
