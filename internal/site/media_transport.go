package site

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
)

func IsSiteHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "flacdownloader.com" || strings.HasSuffix(host, ".flacdownloader.com")
}

type mediaTransport struct {
	base         http.RoundTripper
	waitCooldown func(context.Context, string) error
	isCooled     func(string) bool
	slots        mediaSlots
}

type mediaSlots struct {
	mu     sync.Mutex
	limit  int
	active int
	waiter chan struct{}
}

type DownloadSlots struct {
	Active int
	Limit  int
}

func (c *Client) DownloadActivity() DownloadSlots {
	return c.transfers.slots.activity()
}

func (c *Client) SetDownloadLimit(limit int) {
	c.transfers.slots.setLimit(limit)
}

func (s *mediaSlots) activity() DownloadSlots {
	s.mu.Lock()
	out := DownloadSlots{Active: s.active, Limit: s.limit}
	s.mu.Unlock()
	return out
}

func (s *mediaSlots) setLimit(limit int) {
	limit = max(1, limit)
	s.mu.Lock()
	increased := limit > s.limit
	s.limit = limit
	if increased && s.waiter != nil {
		close(s.waiter)
		s.waiter = nil
	}
	s.mu.Unlock()
}

func (s *mediaSlots) acquire(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.active < s.limit {
			s.active++
			s.mu.Unlock()
			return nil
		}
		ch := s.waiter
		if ch == nil {
			ch = make(chan struct{})
			s.waiter = ch
		}
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *mediaSlots) release() {
	s.mu.Lock()
	if s.active > 0 {
		s.active--
	}
	if s.waiter != nil {
		close(s.waiter)
		s.waiter = nil
	}
	s.mu.Unlock()
}

func (t *mediaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	slots := &t.slots
	ctx := req.Context()
	bHost := budgetHost(host)

	// Wait for any 429 cooldown before acquiring a concurrency permit so a cooled host
	// does not starve other hosts sharing the same slot pool.
	for {
		if err := t.waitCooldown(ctx, bHost); err != nil {
			return nil, err
		}
		if err := slots.acquire(ctx); err != nil {
			return nil, err
		}

		// A redirect closes its previous response and starts a new RoundTrip.
		if !t.isCooled(bHost) {
			break
		}
		slots.release()
	}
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
