package download

import (
	"context"
	"time"

	"flacdownloader/internal/config"
)

// BatchHooks customizes progress, completion, and credential-refresh callbacks
// during a non-interactive RunBatch execution.
type BatchHooks struct {
	OnRender         func(sched *Scheduler, final bool)
	OnTrackDone      func(trackIndex int, track TrackState)
	OnGrantRefreshed func(newGrant string, cfg config.Config)
	TickInterval     time.Duration
}

// RunBatch drives a Scheduler non-interactively until all queued tracks settle
// or ctx is canceled, handling concurrency dispatch, HTTP 429 cooldown timers,
// speed sampling, and clean cancellation draining.
func RunBatch(ctx context.Context, sched *Scheduler, overwrite bool, hooks BatchHooks) error {
	msgCh := make(chan WorkerEvent, 64)
	opts := DispatchOptions{
		Sink: msgCh,
		Overwrite: func(context.Context, string) (bool, error) {
			return overwrite, nil
		},
	}

	render := func(final bool) {
		if hooks.OnRender != nil {
			hooks.OnRender(sched, final)
		}
	}

	failRemaining := func(err error) {
		for i := range sched.Jobs {
			for j := range sched.Jobs[i].Tracks {
				t := &sched.Jobs[i].Tracks[j]
				if t.State == StateQueued || t.State == StateRateLimited {
					t.State = StateFailed
					t.Err = err
					t.Issue = err.Error()
					t.RetryHost = ""
				}
			}
		}
	}

	var wakeTimer *time.Timer
	var wakeC <-chan time.Time
	resetWake := func(at time.Time) {
		if wakeTimer != nil {
			wakeTimer.Stop()
			wakeTimer = nil
			wakeC = nil
		}
		sched.WakeAt = at
		if !at.IsZero() {
			wakeTimer = time.NewTimer(max(0, time.Until(at)))
			wakeC = wakeTimer.C
		}
	}
	defer func() {
		if wakeTimer != nil {
			wakeTimer.Stop()
		}
	}()

	dispatch := func() {
		_, wakeAt, _ := sched.Dispatch(ctx, opts)
		resetWake(wakeAt)
	}

	dispatch()
	render(false)

	var ticker *time.Ticker
	var tickC <-chan time.Time
	if hooks.TickInterval > 0 {
		ticker = time.NewTicker(hooks.TickInterval)
		tickC = ticker.C
		defer ticker.Stop()
	}

	doneCh := ctx.Done()
	var lastCredErr error
	for !sched.AllSettled() {
		select {
		case ev := <-msgCh:
			out := sched.HandleEvent(ev, time.Now())
			if out.Kind == EventIgnored {
				continue
			}
			if out.GrantRefreshed && hooks.OnGrantRefreshed != nil {
				hooks.OnGrantRefreshed(out.NewGrant, sched.Cfg)
			}
			if out.Kind == EventProgress {
				if out.GrantRefreshed && ctx.Err() == nil {
					dispatch()
				}
				continue
			}
			if out.Kind == EventDone {
				if out.GrantRejected && out.Err != nil {
					lastCredErr = out.Err
				}
				if out.JobIndex >= 0 && out.Key.Track >= 0 && out.Key.Track < len(sched.Jobs[out.JobIndex].Tracks) {
					track := sched.Jobs[out.JobIndex].Tracks[out.Key.Track]
					if hooks.OnTrackDone != nil && track.State != StateRateLimited && track.State != StateQueued {
						hooks.OnTrackDone(out.Key.Track, track)
					}
				}
				switch {
				case ctx.Err() != nil:
					failRemaining(ctx.Err())
				case sched.GrantRejected && len(sched.Runs) == 0:
					// No active worker remains to refresh the credential in non-interactive mode.
					credErr := lastCredErr
					if credErr == nil {
						credErr = out.Err
					}
					if credErr != nil {
						failRemaining(credErr)
					}
					resetWake(time.Time{})
				default:
					dispatch()
				}
				render(false)
			}

		case <-wakeC:
			sched.WakeAt = time.Time{}
			dispatch()
			render(false)

		case now := <-tickC:
			sched.Speed.Sample(len(sched.Runs) > 0, now)
			render(false)

		case <-doneCh:
			doneCh = nil
			failRemaining(ctx.Err())
			resetWake(time.Time{})
			if len(sched.Runs) == 0 {
				sched.Speed.Reset()
				render(true)
				return ctx.Err()
			}
		}
	}

	sched.Speed.Reset()
	render(true)

	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, job := range sched.Jobs {
		for _, t := range job.Tracks {
			if (t.State == StateFailed || t.State == StateNeedsGrant) && t.Err != nil {
				return t.Err
			}
		}
	}
	return nil
}
