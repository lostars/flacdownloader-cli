package download

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"

	"flacdownloader/internal/metadata"
)

const (
	defaultCoverCacheEntries = 32
	defaultCoverCacheBytes   = 32 << 20
)

type coverCall struct {
	done  chan struct{}
	cover metadata.Cover
	err   error
}

type coverEntry struct {
	url   string
	cover metadata.Cover
}

// CoverCache caches validated cover artwork in memory and deduplicates
// concurrent fetches for the same URL (e.g. tracks from the same album).
type CoverCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	totalBytes int64
	order      []coverEntry
	index      map[string]int
	inflight   map[string]*coverCall
}

func NewCoverCache(maxEntries int, maxBytes int64) *CoverCache {
	if maxEntries <= 0 {
		maxEntries = defaultCoverCacheEntries
	}
	if maxBytes <= 0 {
		maxBytes = defaultCoverCacheBytes
	}
	return &CoverCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		index:      make(map[string]int),
		inflight:   make(map[string]*coverCall),
	}
}

func (c *CoverCache) Peek(location string) (metadata.Cover, bool) {
	if c == nil || location == "" {
		return metadata.Cover{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if idx, ok := c.index[location]; ok {
		return c.order[idx].cover, true
	}
	return metadata.Cover{}, false
}

func (c *CoverCache) Get(ctx context.Context, location string, fetch func(context.Context) (metadata.Cover, error)) (metadata.Cover, error) {
	if c == nil {
		return fetch(ctx)
	}
	var call *coverCall
	for {
		c.mu.Lock()
		if idx, ok := c.index[location]; ok {
			cover := c.order[idx].cover
			c.mu.Unlock()
			return cover, nil
		}
		if existing, ok := c.inflight[location]; ok {
			c.mu.Unlock()
			select {
			case <-existing.done:
				if existing.err != nil && ctx.Err() == nil &&
					(errors.Is(existing.err, context.Canceled) || errors.Is(existing.err, context.DeadlineExceeded)) {
					continue
				}
				return existing.cover, existing.err
			case <-ctx.Done():
				return metadata.Cover{}, ctx.Err()
			}
		}
		call = &coverCall{done: make(chan struct{})}
		c.inflight[location] = call
		c.mu.Unlock()
		break
	}

	var cover metadata.Cover
	var err error
	done := false
	defer func() {
		if done {
			return
		}
		// Ensure waiting goroutines are always unblocked if fetch panics.
		c.mu.Lock()
		call.err = errors.New("cover fetch panicked")
		delete(c.inflight, location)
		close(call.done)
		c.mu.Unlock()
	}()
	cover, err = fetch(ctx)
	c.mu.Lock()
	call.cover, call.err = cover, err
	delete(c.inflight, location)
	if err == nil && len(cover.Data) > 0 && int64(len(cover.Data)) <= c.maxBytes {
		c.putLocked(location, cover)
	}
	done = true
	close(call.done)
	c.mu.Unlock()
	return cover, err
}

func (c *CoverCache) putLocked(location string, cover metadata.Cover) {
	if _, exists := c.index[location]; exists {
		return
	}
	size := int64(len(cover.Data))
	for len(c.order) > 0 && (len(c.order) >= c.maxEntries || c.totalBytes+size > c.maxBytes) {
		oldest := c.order[0]
		c.order[0] = coverEntry{}
		c.order = c.order[1:]
		c.totalBytes -= int64(len(oldest.cover.Data))
		delete(c.index, oldest.url)
		for k, v := range c.index {
			c.index[k] = v - 1
		}
	}
	if len(c.order) == 0 {
		c.order = nil
	} else if cap(c.order) > 2*c.maxEntries {
		compacted := make([]coverEntry, len(c.order), c.maxEntries)
		copy(compacted, c.order)
		c.order = compacted
	}
	c.index[location] = len(c.order)
	c.order = append(c.order, coverEntry{url: location, cover: cover})
	c.totalBytes += size
}

// embedCoverURLs returns preferred cover artwork URLs for embedding into downloaded
// audio files. TIDAL search/album APIs expose 640x640 thumbnails by default, so we
// try origin.jpg and 1280x1280.jpg first and keep the original URL as final fallback.
func embedCoverURLs(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "resources.tidal.com") ||
		!strings.HasPrefix(u.Path, "/images/") || u.RawQuery != "" || u.Fragment != "" {
		return []string{raw}
	}
	slash := strings.LastIndexByte(u.Path, '/')
	if slash < len("/images/") || !strings.HasSuffix(strings.ToLower(u.Path[slash+1:]), ".jpg") {
		return []string{raw}
	}
	prefix := u.Path[:slash+1]
	makeURL := func(name string) string {
		copyURL := *u
		copyURL.Path = prefix + name
		copyURL.RawPath = ""
		return copyURL.String()
	}
	candidates := []string{makeURL("origin.jpg"), makeURL("1280x1280.jpg")}
	if !slices.Contains(candidates, raw) {
		candidates = append(candidates, raw)
	}
	return candidates
}
