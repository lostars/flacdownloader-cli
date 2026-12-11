package site

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

func IsSiteHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "flacdownloader.com" || strings.HasSuffix(host, ".flacdownloader.com")
}

type mediaTransport struct {
	base         http.RoundTripper
	waitCooldown func(context.Context, string) error
	tryTake      func(context.Context, string) (bool, error)
	site, source mediaSlots
}

type mediaSlots struct {
	permits chan struct{}
	active  atomic.Int64
}

type DownloadSlots struct {
	Active int
	Limit  int
}

func (c *Client) DownloadActivity() (site, source DownloadSlots) {
	return c.transfers.site.activity(), c.transfers.source.activity()
}

func (s *mediaSlots) activity() DownloadSlots {
	return DownloadSlots{Active: int(s.active.Load()), Limit: cap(s.permits)}
}

func (s *mediaSlots) release() {
	s.active.Add(-1)
	<-s.permits
}

func (t *mediaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	slots := &t.source
	if IsSiteHost(host) {
		slots = &t.site
	}
	ctx := req.Context()
	bHost := budgetHost(host)

	// Wait for any 429 cooldown before acquiring a concurrency permit so a cooled host
	// does not starve other hosts sharing the same slot pool.
	for {
		if err := t.waitCooldown(ctx, bHost); err != nil {
			return nil, err
		}
		select {
		case slots.permits <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}

		// A redirect closes its previous response and starts a new RoundTrip.
		ok, err := t.tryTake(ctx, bHost)
		if err != nil {
			<-slots.permits
			return nil, err
		}
		if ok {
			break
		}
		<-slots.permits
	}
	slots.active.Add(1)
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		slots.release()
		return resp, err
	}
	if resp.Request == nil {
		resp.Request = req
	}
	resp.Body = &mediaBody{ReadCloser: resp.Body, slots: slots}
	return resp, nil
}

type mediaBody struct {
	io.ReadCloser
	slots *mediaSlots
	once  sync.Once
	err   error
}

func (b *mediaBody) Close() error {
	b.once.Do(func() {
		b.err = b.ReadCloser.Close()
		b.slots.release()
	})
	return b.err
}
