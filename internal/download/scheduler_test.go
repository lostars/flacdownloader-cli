package download

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"flacdownloader/internal/config"
	"flacdownloader/internal/site"
)

func testGrantToken(exp time.Time) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(exp.Unix(), 10)+":192.0.2.1:test")) + ".sig"
}

func TestSchedulerClassifyErrorAndGrantRefresh(t *testing.T) {
	now := time.Now()
	// Stale grant credential rejection requeues instead of blocking.
	stale := ClassifyError(site.ErrCredential, "old-grant", "new-grant", false, now)
	if stale.State != StateQueued || stale.GrantRejected {
		t.Fatalf("stale grant ErrCredential = %+v, want StateQueued", stale)
	}
	// Current grant credential rejection pauses with StateNeedsGrant.
	current := ClassifyError(site.ErrCredential, "cur", "cur", false, now)
	if current.State != StateNeedsGrant || !current.GrantRejected {
		t.Fatalf("current grant ErrCredential = %+v, want StateNeedsGrant+GrantRejected", current)
	}
	// Future 429 preserves host & RetryAt; expired 429 requeues.
	future := now.Add(30 * time.Second)
	rl := ClassifyError(&site.HTTPError{Status: http.StatusTooManyRequests, Host: "api.tidal.com", RetryAt: future}, "", "", false, now)
	if rl.State != StateRateLimited || rl.RetryHost != "api.tidal.com" || !rl.RetryAt.Equal(future) {
		t.Fatalf("future 429 = %+v", rl)
	}
	expired := ClassifyError(&site.HTTPError{Status: http.StatusTooManyRequests, Host: "api.tidal.com", RetryAt: now.Add(-time.Second)}, "", "", false, now)
	if expired.State != StateQueued {
		t.Fatalf("expired 429 = %+v, want StateQueued", expired)
	}

	// Progress event with refreshed grant updates scheduler config and resumes needs_grant tracks.
	cfg := config.Defaults()
	cfg.FDSP = testGrantToken(now.Add(-time.Minute))
	fresh := testGrantToken(now.Add(time.Hour))
	sched := NewScheduler(nil, t.TempDir(), cfg, nil)
	sched.GrantRejected = true
	sched.Jobs = []Job{{
		ID: 1,
		Tracks: []TrackState{
			{State: StateDownloading, Task: Task{Track: site.Track{Source: site.Qobuz, ID: "1"}}},
			{State: StateNeedsGrant, Issue: "expired", Task: Task{Track: site.Track{Source: site.Qobuz, ID: "2"}}},
		},
	}}
	sched.Runs = map[TrackKey]Run{{Job: 1, Track: 0}: {ID: 1, Grant: cfg.FDSP}}
	sched.RunID = 1

	remain := 9
	out := sched.HandleEvent(WorkerEvent{
		Key:      TrackKey{Job: 1, Track: 0},
		RunID:    1,
		Progress: &Event{Phase: PhaseResolve(), Grant: fresh, Remaining: &remain, Received: 1024},
	}, now)
	if !out.GrantRefreshed || out.NewGrant != fresh || sched.Cfg.FDSP != fresh || sched.GrantRejected {
		t.Fatalf("grant refresh failed: out=%+v cfg=%q rejected=%v", out, sched.Cfg.FDSP, sched.GrantRejected)
	}
	if sched.Jobs[0].Tracks[1].State != StateQueued {
		t.Fatalf("needs_grant sibling was not resumed: state=%v", sched.Jobs[0].Tracks[1].State)
	}
	if out.Remaining == nil || *out.Remaining != 9 {
		t.Fatalf("expected remaining=9, got %v", out.Remaining)
	}
	sched.Speed.SampledAt = now
	if got := sched.Speed.Sample(true, now.Add(time.Second)); got != 1024 {
		t.Fatalf("speed sample = %v, want 1024", got)
	}
}

func TestSchedulerRestoreJobsNormalizationAndCooldownIsolation(t *testing.T) {
	now := time.Now()
	cfg := config.Defaults()
	cfg.DownloadConcurrency = 2
	cfg.FDSP = testGrantToken(now.Add(time.Hour))
	client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}, 0)

	sched := NewScheduler(client, t.TempDir(), cfg, nil)
	sched.RestoreJobs([]Job{{
		ID:        1,
		OutputDir: t.TempDir(),
		Tracks:    []TrackState{{State: StateNeedsGrant, Issue: "old"}},
	}}, 1, now)
	if sched.Jobs[0].Tracks[0].State != StateFailed {
		t.Fatalf("expected restored needs_grant with valid fd_sp normalized to StateFailed, got %v", sched.Jobs[0].Tracks[0].State)
	}

	// Non-site 429 cooldown blocks only its source; another source dispatches freely.
	sched.Jobs = []Job{
		{ID: 1, OutputDir: t.TempDir(), Tracks: []TrackState{{State: StateRateLimited, RetryAt: now.Add(time.Minute), RetryHost: "api.tidal.com", Task: Task{Track: site.Track{Source: site.Tidal, ID: "t1"}}}}},
		{ID: 2, OutputDir: t.TempDir(), Tracks: []TrackState{{State: StateQueued, Task: Task{Track: site.Track{Source: site.Tidal, ID: "t2"}, Format: site.Format{ID: "LOSSLESS", Label: "FLAC"}}}}},
		{ID: 3, OutputDir: t.TempDir(), Tracks: []TrackState{{State: StateQueued, Task: Task{Track: site.Track{Source: site.Qobuz, ID: "q1"}, Format: site.Format{ID: "6", Label: "FLAC"}}}}},
	}
	started, wakeAt, _ := sched.Dispatch(t.Context(), DispatchOptions{})
	defer func() {
		sched.CancelAll()
		for _, s := range started {
			for range s.Run.Events {
			}
		}
	}()
	if len(started) != 1 || started[0].Key.Job != 3 {
		t.Fatalf("expected only healthy Qobuz job 3 to start, got %+v", started)
	}
	if wakeAt.IsZero() {
		t.Fatal("expected wakeAt set for cooled TIDAL job")
	}
}

func TestRunBatchGrantRejectedFailsPromptlyAndCancelDrains(t *testing.T) {
	t.Run("grant rejected fails remaining tracks without hanging", func(t *testing.T) {
		cfg := config.Defaults()
		cfg.DownloadConcurrency = 1
		cfg.FDSP = testGrantToken(time.Now().Add(time.Minute))
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusForbidden, `{"error":"invalid_sp"}`), nil
		})}, 0)
		sched := NewScheduler(client, t.TempDir(), cfg, nil)
		sched.AddJob(Job{
			Title:     "Album",
			OutputDir: filepath.Join(t.TempDir(), "out"),
			Tracks: []TrackState{
				{State: StateQueued, Task: Task{Track: site.Track{Source: site.Qobuz, ID: "1", Title: "One"}, Format: site.Format{ID: "6", Label: "FLAC"}}},
				{State: StateQueued, Task: Task{Track: site.Track{Source: site.Qobuz, ID: "2", Title: "Two"}, Format: site.Format{ID: "6", Label: "FLAC"}}},
			},
		}, false)

		err := RunBatch(t.Context(), sched, false, BatchHooks{})
		if !errors.Is(err, site.ErrCredential) {
			t.Fatalf("RunBatch err = %v, want ErrCredential", err)
		}
		if sched.Jobs[0].Tracks[1].State != StateFailed {
			t.Fatalf("second queued track should be failed after unrecoverable credential rejection, got %v", sched.Jobs[0].Tracks[1].State)
		}
	})

	t.Run("context cancel drains active workers cleanly", func(t *testing.T) {
		startedCh := make(chan struct{}, 1)
		ctx, cancel := context.WithCancel(t.Context())
		cfg := config.Defaults()
		cfg.FDSP = testGrantToken(time.Now().Add(time.Minute))
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			select {
			case startedCh <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}, 0)
		sched := NewScheduler(client, t.TempDir(), cfg, nil)
		sched.AddJob(Job{
			Title:     "CancelTest",
			OutputDir: filepath.Join(t.TempDir(), "out"),
			Tracks: []TrackState{
				{State: StateQueued, Task: Task{Track: site.Track{Source: site.Qobuz, ID: "1", Title: "One"}, Format: site.Format{ID: "6", Label: "FLAC"}}},
			},
		}, false)

		go func() {
			<-startedCh
			cancel()
		}()
		err := RunBatch(ctx, sched, false, BatchHooks{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunBatch err = %v, want context.Canceled", err)
		}
		if len(sched.Runs) != 0 {
			t.Fatalf("expected all active runs drained before RunBatch returned, got %d", len(sched.Runs))
		}
	})
}

func TestGrantRejectedResetsWhenNoNeedsGrantRemains(t *testing.T) {
	newSched := func() (*Scheduler, func()) {
		cfg := config.Defaults()
		cfg.FDSP = testGrantToken(time.Now().Add(time.Minute))
		client := site.New(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}, 0)
		sched := NewScheduler(client, t.TempDir(), cfg, nil)
		cleanup := func() {
			sched.CancelAll()
			for _, run := range sched.Runs {
				for range run.Events {
				}
			}
		}
		return sched, cleanup
	}

	t.Run("deleting last needs_grant job unblocks subsequent queued jobs", func(t *testing.T) {
		sched, cleanup := newSched()
		defer cleanup()

		idA := sched.AddJob(Job{
			Title:     "A",
			OutputDir: t.TempDir(),
			Tracks:    []TrackState{{State: StateNeedsGrant, Task: Task{Track: site.Track{ID: "1", Source: site.Qobuz}, Format: site.Format{ID: "6", Label: "FLAC"}}}},
		}, false)
		sched.GrantRejected = true

		removed, _, _ := sched.DeleteJob(idA)
		if !removed || sched.GrantRejected {
			t.Fatalf("DeleteJob should remove job and clear GrantRejected: removed=%v rejected=%v", removed, sched.GrantRejected)
		}

		sched.AddJob(Job{
			Title:     "B",
			OutputDir: t.TempDir(),
			Tracks:    []TrackState{{State: StateQueued, Task: Task{Track: site.Track{ID: "2", Source: site.Qobuz}, Format: site.Format{ID: "6", Label: "FLAC"}}}},
		}, false)
		started, _, _ := sched.Dispatch(t.Context(), DispatchOptions{})
		if len(started) != 1 {
			t.Fatalf("expected new queued job to dispatch after deleting needs_grant job, started=%d", len(started))
		}
	})

	t.Run("canceling needs_grant job then retrying dispatches immediately", func(t *testing.T) {
		sched, cleanup := newSched()
		defer cleanup()

		sched.AddJob(Job{
			Title:     "A",
			OutputDir: t.TempDir(),
			Tracks:    []TrackState{{State: StateNeedsGrant, Task: Task{Track: site.Track{ID: "1", Source: site.Qobuz}, Format: site.Format{ID: "6", Label: "FLAC"}}}},
		}, false)
		sched.GrantRejected = true

		sched.CancelJob(0)
		if sched.GrantRejected {
			t.Fatal("CancelJob should clear GrantRejected when no needs_grant track remains")
		}
		if !sched.RetryJob(0) {
			t.Fatal("RetryJob should re-queue canceled job")
		}
		started, _, _ := sched.Dispatch(t.Context(), DispatchOptions{})
		if len(started) != 1 {
			t.Fatalf("expected canceled-then-retried job to dispatch, started=%d", len(started))
		}
	})

	t.Run("deleting one needs_grant job keeps GrantRejected while another needs_grant remains", func(t *testing.T) {
		sched, cleanup := newSched()
		defer cleanup()

		idA := sched.AddJob(Job{
			Title:     "A",
			OutputDir: t.TempDir(),
			Tracks:    []TrackState{{State: StateNeedsGrant, Task: Task{Track: site.Track{ID: "1", Source: site.Qobuz}, Format: site.Format{ID: "6", Label: "FLAC"}}}},
		}, false)
		sched.AddJob(Job{
			Title:     "B",
			OutputDir: t.TempDir(),
			Tracks:    []TrackState{{State: StateNeedsGrant, Task: Task{Track: site.Track{ID: "2", Source: site.Qobuz}, Format: site.Format{ID: "6", Label: "FLAC"}}}},
		}, false)
		sched.GrantRejected = true

		sched.DeleteJob(idA)
		if !sched.GrantRejected {
			t.Fatal("GrantRejected should stay true while another job still has StateNeedsGrant")
		}
	})
}

func TestRateLimitRetryLimitAndEscalatingBackoff(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	sched := NewScheduler(nil, t.TempDir(), config.Defaults(), nil)
	sched.AddJob(Job{
		Title:     "429Loop",
		OutputDir: t.TempDir(),
		Tracks:    []TrackState{{State: StateDownloading, Task: Task{Track: site.Track{ID: "1", Source: site.Qobuz}}}},
	}, false)
	key := TrackKey{Job: 1, Track: 0}

	// Simulate repeated 429 Retry-After: 0 responses (RetryAt == now).
	for attempt := 1; attempt <= MaxRateLimitRetries+1; attempt++ {
		sched.Runs = map[TrackKey]Run{key: {ID: attempt}}
		sched.Jobs[0].Tracks[0].State = StateDownloading
		out := sched.HandleEvent(WorkerEvent{
			Key:   key,
			RunID: attempt,
			Err:   &site.HTTPError{Status: http.StatusTooManyRequests, Host: "flacdownloader.com", RetryAt: now},
		}, now)
		track := sched.Jobs[0].Tracks[0]
		switch {
		case attempt == 1:
			if track.State != StateQueued {
				t.Fatalf("attempt 1 should requeue immediately, got %v", track.State)
			}
		case attempt <= MaxRateLimitRetries:
			if track.State != StateRateLimited || !track.RetryAt.After(now) {
				t.Fatalf("attempt %d should escalate to StateRateLimited with future RetryAt, got state=%v retryAt=%v", attempt, track.State, track.RetryAt)
			}
		default:
			if track.State != StateFailed || out.Err == nil {
				t.Fatalf("attempt %d exceeding MaxRateLimitRetries should fail track, got state=%v err=%v", attempt, track.State, out.Err)
			}
		}
	}
}

func TestSchedulerRetryNeedsGrant(t *testing.T) {
	sched := NewScheduler(nil, t.TempDir(), config.Defaults(), nil)
	sched.GrantRejected = true
	sched.AddJob(Job{
		Title: "Paused",
		Tracks: []TrackState{
			{State: StateCompleted},
			{State: StateNeedsGrant, Issue: "need grant"},
		},
	}, false)
	sched.AddJob(Job{
		Title:  "Canceled",
		Tracks: []TrackState{{State: StateCanceled}},
	}, false)

	if got := sched.RetryNeedsGrant(); got != 1 {
		t.Fatalf("RetryNeedsGrant() = %d, want 1", got)
	}
	if sched.GrantRejected {
		t.Fatal("RetryNeedsGrant should clear GrantRejected")
	}
	if sched.Jobs[0].Tracks[0].State != StateCompleted || sched.Jobs[0].Tracks[1].State != StateQueued || sched.Jobs[0].Tracks[1].Issue != "" {
		t.Fatalf("unexpected job 0 tracks after RetryNeedsGrant: %+v", sched.Jobs[0].Tracks)
	}
	if sched.Jobs[1].Tracks[0].State != StateCanceled {
		t.Fatalf("unrelated canceled job should stay canceled, got %v", sched.Jobs[1].Tracks[0].State)
	}
}
