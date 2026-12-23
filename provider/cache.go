package provider

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ttlCache is a bounded, concurrency-safe cache that shares one lookup between
// concurrent callers of the same key.
//
// Entries live in two generations. Inserts go to the current one; when it is
// full it becomes the previous one and the oldest entries are dropped together.
// Reading an entry moves it to the current generation. The cache therefore keeps
// at least the maxSize most recently used entries, holds at most twice that, and
// never scans itself to evict.
type ttlCache[V any] struct {
	maxSize int
	ttl     time.Duration
	now     func() time.Time

	mu       sync.Mutex
	current  map[string]cacheEntry[V]
	previous map[string]cacheEntry[V]
	calls    map[string]*flightCall[V]
}

type cacheEntry[V any] struct {
	value     V
	expiresAt time.Time
}

type flightCall[V any] struct {
	done chan struct{}
	val  V
	err  error
}

func newTTLCache[V any](maxSize int, ttl time.Duration, now func() time.Time) *ttlCache[V] {
	return &ttlCache[V]{
		maxSize: maxSize,
		ttl:     ttl,
		now:     now,
		current: make(map[string]cacheEntry[V]),
		calls:   make(map[string]*flightCall[V]),
	}
}

func (c *ttlCache[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(key)
}

func (c *ttlCache[V]) Set(key string, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(key, cacheEntry[V]{value: value, expiresAt: c.now().Add(c.ttl)})
}

// Clear drops every entry and disowns lookups in flight: their callers still get
// an answer, but it is not cached.
func (c *ttlCache[V]) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.current)
	clear(c.previous)
	clear(c.calls)
}

// Load returns the cached value for key, or runs fetch once across concurrent
// callers and caches its result unless it failed. fetch runs under the context
// of the caller that started it, so a caller that joined and saw that other
// context end starts over instead of failing with someone else's cancellation.
func (c *ttlCache[V]) Load(ctx context.Context, key string, fetch func() (V, error)) (V, error) {
	for {
		c.mu.Lock()
		if value, ok := c.getLocked(key); ok {
			c.mu.Unlock()
			return value, nil
		}
		call, joined := c.calls[key]
		if !joined {
			call = &flightCall[V]{done: make(chan struct{})}
			c.calls[key] = call
		}
		c.mu.Unlock()

		if !joined {
			call.val, call.err = fetch()
			c.finish(key, call)
			return call.val, call.err
		}

		select {
		case <-call.done:
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err()
		}
		if ctx.Err() == nil && (errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) {
			continue
		}
		return call.val, call.err
	}
}

func (c *ttlCache[V]) finish(key string, call *flightCall[V]) {
	c.mu.Lock()
	if c.calls[key] == call {
		delete(c.calls, key)
		if call.err == nil {
			c.putLocked(key, cacheEntry[V]{value: call.val, expiresAt: c.now().Add(c.ttl)})
		}
	}
	c.mu.Unlock()
	close(call.done)
}

func (c *ttlCache[V]) getLocked(key string) (V, bool) {
	entry, ok := c.current[key]
	aged := false
	if !ok {
		entry, aged = c.previous[key]
	}
	if (!ok && !aged) || c.now().After(entry.expiresAt) {
		var zero V
		return zero, false
	}
	if aged {
		c.putLocked(key, entry)
	}
	return entry.value, true
}

func (c *ttlCache[V]) putLocked(key string, entry cacheEntry[V]) {
	if _, exists := c.current[key]; !exists && len(c.current) >= c.maxSize {
		c.previous = c.current
		c.current = make(map[string]cacheEntry[V])
	}
	c.current[key] = entry
}
