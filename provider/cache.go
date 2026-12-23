package provider

import (
	"context"
	"errors"
	"sync"
	"time"
)

type cacheEntry[V any] struct {
	value     V
	expiresAt time.Time
	touchedAt time.Time
}

// ttlCache is a bounded, concurrency-safe in-memory cache with per-entry TTL.
type ttlCache[K comparable, V any] struct {
	mu      sync.Mutex
	entries map[K]cacheEntry[V]
	maxSize int
	now     func() time.Time
}

func newTTLCache[K comparable, V any](maxSize int, now func() time.Time) *ttlCache[K, V] {
	if maxSize <= 0 {
		maxSize = 512
	}
	if now == nil {
		now = time.Now
	}
	return &ttlCache[K, V]{
		entries: make(map[K]cacheEntry[V]),
		maxSize: maxSize,
		now:     now,
	}
}

func (c *ttlCache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[key]
	if !ok {
		var zero V
		return zero, false
	}
	now := c.now()
	if now.After(entry.expiresAt) {
		delete(c.entries, key)
		var zero V
		return zero, false
	}
	entry.touchedAt = now
	c.entries[key] = entry
	return entry.value, true
}

func (c *ttlCache[K, V]) Set(key K, value V, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxSize {
		c.evictLocked(now)
	}
	c.entries[key] = cacheEntry[V]{
		value:     value,
		expiresAt: now.Add(ttl),
		touchedAt: now,
	}
}

func (c *ttlCache[K, V]) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}

func (c *ttlCache[K, V]) evictLocked(now time.Time) {
	for k, e := range c.entries {
		if now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < c.maxSize {
		return
	}
	var oldestKey K
	var oldestTime time.Time
	first := true
	for k, e := range c.entries {
		if first || e.touchedAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = e.touchedAt
			first = false
		}
	}
	if !first {
		delete(c.entries, oldestKey)
	}
}

// singleFlight coalesces concurrent identical upstream lookups under one key.
type singleFlight[V any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[V]
}

type flightCall[V any] struct {
	done chan struct{}
	val  V
	err  error
}

// Do runs fn once for concurrent callers of key. fn runs under its own caller's
// context, so a caller whose shared lookup ended because that other context did
// starts over instead of failing with someone else's cancellation.
func (g *singleFlight[V]) Do(ctx context.Context, key string, fn func() (V, error)) (V, error) {
	for {
		val, shared, err := g.do(ctx, key, fn)
		if shared && ctx.Err() == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			continue
		}
		return val, err
	}
}

func (g *singleFlight[V]) do(ctx context.Context, key string, fn func() (V, error)) (val V, shared bool, err error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[V])
	}
	if existing, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-existing.done:
			return existing.val, true, existing.err
		case <-ctx.Done():
			return val, true, ctx.Err()
		}
	}
	call := &flightCall[V]{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(call.done)
	}()

	call.val, call.err = fn()
	return call.val, false, call.err
}

// cachedFlight pairs a bounded TTL cache with single-flight coalescing so
// concurrent callers for the same key share one upstream lookup.
type cachedFlight[V any] struct {
	*ttlCache[string, V]
	flight singleFlight[V]
}

func newCachedFlight[V any](maxSize int, now func() time.Time) *cachedFlight[V] {
	return &cachedFlight[V]{
		ttlCache: newTTLCache[string, V](maxSize, now),
	}
}

// Load returns the cached value for key if present, otherwise runs fetch once
// across concurrent callers and caches non-error results for ttl.
func (cf *cachedFlight[V]) Load(ctx context.Context, key string, ttl time.Duration, fetch func() (V, error)) (V, error) {
	if cached, ok := cf.Get(key); ok {
		return cached, nil
	}
	return cf.flight.Do(ctx, key, func() (V, error) {
		if cached, ok := cf.Get(key); ok {
			return cached, nil
		}
		val, err := fetch()
		if err != nil {
			var zero V
			return zero, err
		}
		cf.Set(key, val, ttl)
		return val, nil
	})
}
