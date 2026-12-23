package provider

import (
	"errors"
	"strconv"
	"testing"
	"time"
)

func TestTTLCacheKeepsRecentlyUsedAndStaysBounded(t *testing.T) {
	t.Parallel()

	const size = 10
	cache := newTTLCache[int](size, time.Hour, time.Now)
	cache.Set("hot", -1)
	for i := range 20 * size {
		cache.Set(strconv.Itoa(i), i)
		if i%(size/2) == 0 {
			if v, ok := cache.Get("hot"); !ok || v != -1 {
				t.Fatalf("after %d inserts Get(hot) = (%d, %v), want it kept", i+1, v, ok)
			}
		}
		for j := max(0, i-size/2); j <= i; j++ {
			if v, ok := cache.Get(strconv.Itoa(j)); !ok || v != j {
				t.Fatalf("after %d inserts Get(%d) = (%d, %v), want it kept", i+1, j, v, ok)
			}
		}
		if n := len(cache.current) + len(cache.previous); n > 2*size {
			t.Fatalf("cache holds %d entries, want at most %d", n, 2*size)
		}
	}
	if _, ok := cache.Get("0"); ok {
		t.Error("Get(0) found an entry that should have been evicted")
	}
}

func TestTTLCacheExpires(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)
	cache := newTTLCache[int](1, time.Minute, func() time.Time { return now })
	cache.Set("a", 1)
	cache.Set("b", 2) // Moves "a" to the previous generation.
	now = now.Add(time.Minute)
	if v, ok := cache.Get("a"); !ok || v != 1 {
		t.Errorf("Get(a) at its TTL = (%d, %v), want (1, true)", v, ok)
	}
	// Reading an entry keeps it from eviction but does not extend its life.
	now = now.Add(time.Nanosecond)
	for _, key := range []string{"a", "b"} {
		if v, ok := cache.Get(key); ok {
			t.Errorf("Get(%s) past its TTL = %d, want a miss", key, v)
		}
	}
}

func TestTTLCacheLoadCachesOnlySuccess(t *testing.T) {
	t.Parallel()

	cache := newTTLCache[int](4, time.Minute, time.Now)
	boom := errors.New("boom")
	if _, err := cache.Load(t.Context(), "k", func() (int, error) { return 0, boom }); !errors.Is(err, boom) {
		t.Errorf("Load() err = %v, want boom", err)
	}
	for range 2 {
		if v, err := cache.Load(t.Context(), "k", func() (int, error) { return 7, nil }); err != nil || v != 7 {
			t.Errorf("Load() = (%d, %v), want (7, nil)", v, err)
		}
	}
}

// A lookup that began before Clear (an API key change) must not repopulate the
// cache with an answer for the old key.
func TestTTLCacheClearDisownsLookupInFlight(t *testing.T) {
	t.Parallel()

	cache := newTTLCache[string](4, time.Minute, time.Now)
	got, err := cache.Load(t.Context(), "k", func() (string, error) {
		cache.Clear()
		return "old", nil
	})
	if err != nil || got != "old" {
		t.Errorf("Load() = (%q, %v), want (old, nil)", got, err)
	}
	if v, ok := cache.Get("k"); ok {
		t.Errorf("Get(k) = %q, want nothing cached", v)
	}
}
