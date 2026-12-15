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

func TestMediaDownloadLimitsAreIndependent(t *testing.T) {
	client := NewWithDownloadLimits(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 0, 2, 2)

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
			t.Fatalf("request did not wait for its group's slot: %v", err)
		}
	}

	siteBody := open("https://dl.flacdownloader.com/cdn")
	open("https://files.flacdownloader.com/queue")
	sourceBody := open("https://media.example.com/track")
	open("https://audio.example.net/track")
	expectWaiting("https://flacdownloader.com/third")
	expectWaiting("https://other.example.com/third")

	if data, err := client.Cover(t.Context(), "https://art.example.com/image"); err != nil || string(data) != "audio" {
		t.Fatalf("cover occupied an audio slot: %q, %v", data, err)
	}
	_ = siteBody.Body.Close()
	open("https://dl.flacdownloader.com/replacement")
	expectWaiting("https://other.example.com/still-waiting")
	_ = sourceBody.Body.Close()
	open("https://other.example.com/replacement")
}

func TestMediaRedirectAcquiresDestinationGroup(t *testing.T) {
	redirect := make(chan struct{}, 1)
	client := NewWithDownloadLimits(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/redirect" {
			redirect <- struct{}{}
			return &http.Response{
				StatusCode: 302, Header: http.Header{"Location": {"https://dl.flacdownloader.com/final"}},
				Body: io.NopCloser(strings.NewReader("")),
			}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 0, 1, 1)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	held, err := client.Media(ctx, "https://dl.flacdownloader.com/held", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Body.Close() }()
	done := make(chan error, 1)
	go func() {
		resp, err := client.Media(ctx, "https://upstream.example.com/redirect", nil)
		if resp != nil {
			if resp.Request.URL.Hostname() != "dl.flacdownloader.com" {
				_ = resp.Body.Close()
				done <- errors.New("unexpected redirect target")
				return
			}
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-redirect:
	case <-ctx.Done():
		t.Fatal("redirect was not attempted")
	}

	// The upstream slot must be reusable while the redirected request waits on the site slot.
	extra, err := client.Media(ctx, "https://other.example.com/audio", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = extra.Body.Close() }()
	select {
	case err := <-done:
		t.Fatalf("redirect completed before a site slot was free: %v", err)
	default:
	}
	_ = held.Body.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("redirect did not continue when the site slot was released")
	}
}

func TestMediaTransportErrorReleasesSlot(t *testing.T) {
	calls := 0
	client := NewWithDownloadLimits(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("network disconnected")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}, 0, 1, 1)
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
	client := NewWithDownloadLimits(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})}, 0, 1, 1)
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
	client := NewWithDownloadLimits(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})}, 0, 0, 0)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	resp, err := client.Media(ctx, "https://media.example.com/ok", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}
