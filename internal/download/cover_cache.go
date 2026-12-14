package download

import (
	"context"
	"errors"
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
	for {
		c.mu.Lock()
		if idx, ok := c.index[location]; ok {
			cover := c.order[idx].cover
			c.mu.Unlock()
			return cover, nil
		}
		if call, ok := c.inflight[location]; ok {
			c.mu.Unlock()
			select {
			case <-call.done:
				if call.err != nil && ctx.Err() == nil &&
					(errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) {
					continue
				}
				return call.cover, call.err
			case <-ctx.Done():
				return metadata.Cover{}, ctx.Err()
			}
		}
		call := &coverCall{done: make(chan struct{})}
		c.inflight[location] = call
		c.mu.Unlock()

		cover, err := fetch(ctx)
		c.mu.Lock()
		call.cover, call.err = cover, err
		delete(c.inflight, location)
		if err == nil && len(cover.Data) > 0 && int64(len(cover.Data)) <= c.maxBytes {
			c.putLocked(location, cover)
		}
		close(call.done)
		c.mu.Unlock()
		return cover, err
	}
}

func (c *CoverCache) putLocked(location string, cover metadata.Cover) {
	if _, exists := c.index[location]; exists {
		return
	}
	size := int64(len(cover.Data))
	for len(c.order) > 0 && (len(c.order) >= c.maxEntries || c.totalBytes+size > c.maxBytes) {
		oldest := c.order[0]
		c.order = c.order[1:]
		c.totalBytes -= int64(len(oldest.cover.Data))
		delete(c.index, oldest.url)
		for k, v := range c.index {
			c.index[k] = v - 1
		}
	}
	c.index[location] = len(c.order)
	c.order = append(c.order, coverEntry{url: location, cover: cover})
	c.totalBytes += size
}
