package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	// DefaultBaseURL is TheSportsDB API v1 JSON base URL.
	DefaultBaseURL = "https://www.thesportsdb.com/api/v1/json"

	defaultHTTPTimeout = 20 * time.Second
	maxResponseBytes   = 16 << 20 // 16 MiB

	// Free key ("123") conservative pacing: ~14 req/min, burst 1, staying below
	// TheSportsDB's Cloudflare free-tier WAF window.
	freeKeyInterval = 4200 * time.Millisecond
	freeKeyBurst    = 1

	// Personal / Patreon API v1 pacing: ~90 req/min, burst 3.
	customKeyInterval = 670 * time.Millisecond
	customKeyBurst    = 3

	defaultRateLimitPause = 65 * time.Second
	minRateLimitPause     = 5 * time.Second
	maxRateLimitPause     = 10 * time.Minute
	retryAfterBuffer      = 2 * time.Second
	defaultMaxInlineWait  = 135 * time.Second

	eventCacheTTL       = 30 * time.Minute
	searchCacheTTL      = 15 * time.Minute
	seasonCacheTTL      = 60 * time.Minute
	leagueCacheTTL      = 60 * time.Minute
	allLeaguesCacheTTL  = 24 * time.Hour
	eventCacheMaxSize   = 4000
	searchCacheMaxSize  = 2000
	seasonCacheMaxSize  = 500
	leagueCacheMaxSize  = 500
	seasonsCacheMaxSize = 500
)

// APIClient performs paced, cached, secret-safe requests against TheSportsDB API v1.
type APIClient struct {
	baseURL       string
	userAgent     string
	httpClient    *http.Client
	now           func() time.Time
	maxInlineWait time.Duration

	mu              sync.Mutex
	apiKey          string
	limiter         *rate.Limiter
	customLimiter   bool
	pauseUntil      time.Time
	eventsByID      *ttlCache[string, *Event]
	searchByKey     *ttlCache[string, []Event]
	seasonEvents    *ttlCache[string, []Event]
	leaguesByID     *ttlCache[string, *League]
	leagueSeasons   *ttlCache[string, []SeasonEntry]
	allLeagues      *ttlCache[string, []LeagueSummary]
	eventFlight     singleFlight[*Event]
	searchFlight    singleFlight[[]Event]
	seasonFlight    singleFlight[[]Event]
	leagueFlight    singleFlight[*League]
	seasonsFlight   singleFlight[[]SeasonEntry]
	allLeagueFlight singleFlight[[]LeagueSummary]
}

// APIOption customizes an APIClient (mainly for testing).
type APIOption func(*APIClient)

// WithBaseURL overrides the TheSportsDB API v1 base URL.
func WithBaseURL(baseURL string) APIOption {
	return func(c *APIClient) {
		if trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/"); trimmed != "" {
			c.baseURL = trimmed
		}
	}
}

// WithHTTPClient overrides the underlying HTTP client.
func WithHTTPClient(hc *http.Client) APIOption {
	return func(c *APIClient) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithAPIUserAgent sets the User-Agent header sent to TheSportsDB.
func WithAPIUserAgent(ua string) APIOption {
	return func(c *APIClient) {
		if trimmed := strings.TrimSpace(ua); trimmed != "" {
			c.userAgent = trimmed
		}
	}
}

// WithRateLimit sets a fixed rate limit, bypassing automatic free/custom key pacing.
func WithRateLimit(limit rate.Limit, burst int) APIOption {
	return func(c *APIClient) {
		c.limiter = rate.NewLimiter(limit, burst)
		c.customLimiter = true
	}
}

// WithClock overrides the clock used for caches and rate-limit pauses.
func WithClock(now func() time.Time) APIOption {
	return func(c *APIClient) {
		if now != nil {
			c.now = now
		}
	}
}

// WithMaxInlineWait controls the longest rate-limit pause the client will wait
// out inline (respecting ctx) before retrying once; 0 returns ErrRateLimited
// immediately.
func WithMaxInlineWait(d time.Duration) APIOption {
	return func(c *APIClient) {
		if d < 0 {
			d = 0
		}
		c.maxInlineWait = d
	}
}

// NewAPIClient creates a TheSportsDB API v1 client configured for the free key by default.
func NewAPIClient(opts ...APIOption) *APIClient {
	c := &APIClient{
		baseURL:       DefaultBaseURL,
		userAgent:     "silo-plugin-metadata-thesportsdb",
		httpClient:    &http.Client{Timeout: defaultHTTPTimeout},
		now:           time.Now,
		maxInlineWait: defaultMaxInlineWait,
		apiKey:        FreeAPIKey,
		limiter:       rate.NewLimiter(rate.Every(freeKeyInterval), freeKeyBurst),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.eventsByID = newTTLCache[string, *Event](eventCacheMaxSize, c.now)
	c.searchByKey = newTTLCache[string, []Event](searchCacheMaxSize, c.now)
	c.seasonEvents = newTTLCache[string, []Event](seasonCacheMaxSize, c.now)
	c.leaguesByID = newTTLCache[string, *League](leagueCacheMaxSize, c.now)
	c.leagueSeasons = newTTLCache[string, []SeasonEntry](seasonsCacheMaxSize, c.now)
	c.allLeagues = newTTLCache[string, []LeagueSummary](4, c.now)
	return c
}

// SetAPIKey updates the active API key, adjusting the rate limiter and clearing
// tier-dependent caches when the key changes.
func (c *APIClient) SetAPIKey(key string) {
	effective := strings.TrimSpace(key)
	if effective == "" {
		effective = FreeAPIKey
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.apiKey == effective {
		return
	}
	c.apiKey = effective
	c.pauseUntil = time.Time{}
	if !c.customLimiter {
		if effective == FreeAPIKey {
			c.limiter = rate.NewLimiter(rate.Every(freeKeyInterval), freeKeyBurst)
		} else {
			c.limiter = rate.NewLimiter(rate.Every(customKeyInterval), customKeyBurst)
		}
	}
	// Clear caches so switching between free key (truncated seasons) and a
	// Patreon key takes effect immediately.
	c.searchByKey.Clear()
	c.seasonEvents.Clear()
	c.leagueSeasons.Clear()
}

// CachedEvent returns an event from the in-memory cache without making any HTTP call.
func (c *APIClient) CachedEvent(eventID string) (*Event, bool) {
	return c.eventsByID.Get(eventID)
}

// CachedSeasonEvents returns season events from the in-memory cache if present.
func (c *APIClient) CachedSeasonEvents(leagueID, season string) ([]Event, bool) {
	return c.seasonEvents.Get(leagueID + ":" + season)
}

// SearchEvents queries searchevents.php?e=<query>[&s=<season>].
func (c *APIClient) SearchEvents(ctx context.Context, query, season string) ([]Event, error) {
	q := strings.TrimSpace(query)
	s := strings.TrimSpace(season)
	if q == "" {
		return nil, nil
	}
	cacheKey := strings.ToLower(q) + "|" + s
	if cached, ok := c.searchByKey.Get(cacheKey); ok {
		return cloneEvents(cached), nil
	}

	events, err := c.searchFlight.Do(cacheKey, func() ([]Event, error) {
		if cached, ok := c.searchByKey.Get(cacheKey); ok {
			return cached, nil
		}
		params := url.Values{}
		params.Set("e", q)
		if s != "" {
			params.Set("s", s)
		}
		body, err := c.doGet(ctx, "searchevents.php", params)
		if err != nil {
			return nil, err
		}
		parsed, err := decodeEventList(body, "event")
		if err != nil {
			return nil, err
		}
		c.cacheEvents(parsed)
		c.searchByKey.Set(cacheKey, parsed, searchCacheTTL)
		return parsed, nil
	})
	if err != nil {
		return nil, err
	}
	return cloneEvents(events), nil
}

// LookupEvent queries lookupevent.php?id=<eventID>.
func (c *APIClient) LookupEvent(ctx context.Context, eventID string) (*Event, error) {
	id := strings.TrimSpace(eventID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	if cached, ok := c.eventsByID.Get(id); ok {
		return cloneEvent(cached), nil
	}

	ev, err := c.eventFlight.Do(id, func() (*Event, error) {
		if cached, ok := c.eventsByID.Get(id); ok {
			return cached, nil
		}
		params := url.Values{}
		params.Set("id", id)
		body, err := c.doGet(ctx, "lookupevent.php", params)
		if err != nil {
			return nil, err
		}
		events, err := decodeEventList(body, "events")
		if err != nil {
			return nil, err
		}
		if len(events) == 0 {
			c.eventsByID.Set(id, nil, searchCacheTTL)
			return nil, nil
		}
		c.cacheEvents(events)
		return &events[0], nil
	})
	if err != nil {
		return nil, err
	}
	return cloneEvent(ev), nil
}

// EventsSeason queries eventsseason.php?id=<leagueID>&s=<season>.
func (c *APIClient) EventsSeason(ctx context.Context, leagueID, season string) ([]Event, error) {
	id := strings.TrimSpace(leagueID)
	s := strings.TrimSpace(season)
	if !isDigitsOnly(id) || s == "" {
		return nil, nil
	}
	cacheKey := id + ":" + s
	if cached, ok := c.seasonEvents.Get(cacheKey); ok {
		return cloneEvents(cached), nil
	}

	events, err := c.seasonFlight.Do(cacheKey, func() ([]Event, error) {
		if cached, ok := c.seasonEvents.Get(cacheKey); ok {
			return cached, nil
		}
		params := url.Values{}
		params.Set("id", id)
		params.Set("s", s)
		body, err := c.doGet(ctx, "eventsseason.php", params)
		if err != nil {
			return nil, err
		}
		parsed, err := decodeEventList(body, "events")
		if err != nil {
			return nil, err
		}
		c.cacheEvents(parsed)
		c.seasonEvents.Set(cacheKey, parsed, seasonCacheTTL)
		return parsed, nil
	})
	if err != nil {
		return nil, err
	}
	return cloneEvents(events), nil
}

// LookupLeague queries lookupleague.php?id=<leagueID>.
func (c *APIClient) LookupLeague(ctx context.Context, leagueID string) (*League, error) {
	id := strings.TrimSpace(leagueID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	if cached, ok := c.leaguesByID.Get(id); ok {
		return cloneLeague(cached), nil
	}

	league, err := c.leagueFlight.Do(id, func() (*League, error) {
		if cached, ok := c.leaguesByID.Get(id); ok {
			return cached, nil
		}
		params := url.Values{}
		params.Set("id", id)
		body, err := c.doGet(ctx, "lookupleague.php", params)
		if err != nil {
			return nil, err
		}
		leagues, err := decodeLeagueList(body)
		if err != nil {
			return nil, err
		}
		if len(leagues) == 0 {
			c.leaguesByID.Set(id, nil, searchCacheTTL)
			return nil, nil
		}
		found := leagues[0]
		c.leaguesByID.Set(id, &found, leagueCacheTTL)
		return &found, nil
	})
	if err != nil {
		return nil, err
	}
	return cloneLeague(league), nil
}

// LeagueSeasons queries search_all_seasons.php?id=<leagueID>.
func (c *APIClient) LeagueSeasons(ctx context.Context, leagueID string) ([]SeasonEntry, error) {
	id := strings.TrimSpace(leagueID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	if cached, ok := c.leagueSeasons.Get(id); ok {
		return append([]SeasonEntry(nil), cached...), nil
	}

	seasons, err := c.seasonsFlight.Do(id, func() ([]SeasonEntry, error) {
		if cached, ok := c.leagueSeasons.Get(id); ok {
			return cached, nil
		}
		params := url.Values{}
		params.Set("id", id)
		body, err := c.doGet(ctx, "search_all_seasons.php", params)
		if err != nil {
			return nil, err
		}
		parsed, err := decodeSeasonList(body)
		if err != nil {
			return nil, err
		}
		c.leagueSeasons.Set(id, parsed, leagueCacheTTL)
		return parsed, nil
	})
	if err != nil {
		return nil, err
	}
	return append([]SeasonEntry(nil), seasons...), nil
}

// AllLeagues queries all_leagues.php and caches the result for 24 hours.
func (c *APIClient) AllLeagues(ctx context.Context) ([]LeagueSummary, error) {
	const key = "all"
	if cached, ok := c.allLeagues.Get(key); ok {
		return append([]LeagueSummary(nil), cached...), nil
	}

	leagues, err := c.allLeagueFlight.Do(key, func() ([]LeagueSummary, error) {
		if cached, ok := c.allLeagues.Get(key); ok {
			return cached, nil
		}
		body, err := c.doGet(ctx, "all_leagues.php", nil)
		if err != nil {
			return nil, err
		}
		parsed, err := decodeLeagueSummaries(body)
		if err != nil {
			return nil, err
		}
		c.allLeagues.Set(key, parsed, allLeaguesCacheTTL)
		return parsed, nil
	})
	if err != nil {
		return nil, err
	}
	return append([]LeagueSummary(nil), leagues...), nil
}

func (c *APIClient) cacheEvents(events []Event) {
	for i := range events {
		if id := strings.TrimSpace(events[i].IDEvent); isDigitsOnly(id) {
			ev := events[i]
			c.eventsByID.Set(id, &ev, eventCacheTTL)
		}
	}
}

func (c *APIClient) doGet(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		body, retryPause, err := c.doGetOnce(ctx, endpoint, params)
		if err == nil {
			return body, nil
		}
		if attempt == 0 && retryPause > 0 && c.maxInlineWait > 0 && retryPause <= c.maxInlineWait {
			if waitErr := c.waitInline(ctx, retryPause); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("%w: exhausted retries on %s", ErrRateLimited, endpoint)
}

func (c *APIClient) doGetOnce(ctx context.Context, endpoint string, params url.Values) ([]byte, time.Duration, error) {
	c.mu.Lock()
	apiKey := c.apiKey
	limiter := c.limiter
	pauseUntil := c.pauseUntil
	c.mu.Unlock()

	if now := c.now(); !pauseUntil.IsZero() && now.Before(pauseUntil) {
		remaining := pauseUntil.Sub(now)
		if c.maxInlineWait > 0 && remaining <= c.maxInlineWait {
			if err := c.waitInline(ctx, remaining); err != nil {
				return nil, 0, err
			}
		} else {
			return nil, 0, fmt.Errorf("%w: paused for %s", ErrRateLimited, remaining.Round(time.Second))
		}
	}

	if err := limiter.Wait(ctx); err != nil {
		return nil, 0, err
	}

	// Re-check pause after waiting on the limiter in case another request hit 429.
	c.mu.Lock()
	pauseUntil = c.pauseUntil
	c.mu.Unlock()
	if now := c.now(); !pauseUntil.IsZero() && now.Before(pauseUntil) {
		remaining := pauseUntil.Sub(now)
		if c.maxInlineWait > 0 && remaining <= c.maxInlineWait {
			if err := c.waitInline(ctx, remaining); err != nil {
				return nil, 0, err
			}
		} else {
			return nil, 0, fmt.Errorf("%w: paused for %s", ErrRateLimited, remaining.Round(time.Second))
		}
	}

	reqURL := c.baseURL + "/" + url.PathEscape(apiKey) + "/" + endpoint
	if len(params) > 0 {
		reqURL += "?" + params.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: build %s request", ErrUnavailable, endpoint)
	}
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, ctx.Err()
		}
		// Never expose the raw *url.Error URL because the API key lives in the path.
		return nil, 0, fmt.Errorf("%w: %s request failed: %v", ErrUnavailable, endpoint, sanitizeHTTPError(err, apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests {
		pause := parseRetryAfter(resp.Header.Get("Retry-After"), c.now()) + retryAfterBuffer
		pause = c.setPause(pause)
		return nil, pause, fmt.Errorf("%w: HTTP 429 on %s (retry after %s)", ErrRateLimited, endpoint, pause.Round(time.Second))
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, 0, fmt.Errorf("%w: HTTP %d on %s", ErrKeyRejected, resp.StatusCode, endpoint)
	}

	if resp.StatusCode == http.StatusNotFound {
		// TheSportsDB returns 404 when a custom API key path is invalid; inspect
		// the body gently and otherwise treat 404 as empty.
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if looksLikeInvalidKey(snippet) {
			return nil, 0, fmt.Errorf("%w: HTTP 404 on %s", ErrKeyRejected, endpoint)
		}
		if apiKey != FreeAPIKey && len(snippet) > 0 && !json.Valid(snippet) {
			return nil, 0, fmt.Errorf("%w: HTTP 404 on %s", ErrKeyRejected, endpoint)
		}
		return []byte(`{}`), 0, nil
	}

	if resp.StatusCode >= 500 {
		return nil, 0, fmt.Errorf("%w: HTTP %d on %s", ErrUnavailable, resp.StatusCode, endpoint)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("%w: unexpected HTTP %d on %s", ErrUnavailable, resp.StatusCode, endpoint)
	}

	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("%w: read %s response: %v", ErrUnavailable, endpoint, sanitizeHTTPError(err, apiKey))
	}
	if len(body) > maxResponseBytes {
		return nil, 0, fmt.Errorf("%w: %s response exceeded %d bytes", ErrUnusableAnswer, endpoint, maxResponseBytes)
	}
	if looksLikeInvalidKey(body) {
		return nil, 0, fmt.Errorf("%w: invalid api key on %s", ErrKeyRejected, endpoint)
	}
	return body, 0, nil
}

func (c *APIClient) waitInline(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if deadline, ok := ctx.Deadline(); ok && c.now().Add(d).After(deadline) {
		return fmt.Errorf("%w: paused for %s (exceeds request deadline)", ErrRateLimited, d.Round(time.Second))
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *APIClient) setPause(d time.Duration) time.Duration {
	if d < minRateLimitPause {
		d = minRateLimitPause
	}
	if d > maxRateLimitPause {
		d = maxRateLimitPause
	}
	until := c.now().Add(d)
	c.mu.Lock()
	if until.After(c.pauseUntil) {
		c.pauseUntil = until
	}
	c.mu.Unlock()
	return d
}

func parseRetryAfter(header string, now time.Time) time.Duration {
	raw := strings.TrimSpace(header)
	if raw == "" {
		return defaultRateLimitPause
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return minRateLimitPause
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := when.Sub(now)
		if d <= 0 {
			return minRateLimitPause
		}
		return d
	}
	return defaultRateLimitPause
}

func sanitizeHTTPError(err error, apiKey string) string {
	var ue *url.Error
	msg := err.Error()
	if errors.As(err, &ue) && ue.Err != nil {
		msg = ue.Err.Error()
	}
	if apiKey != "" && apiKey != FreeAPIKey {
		msg = strings.ReplaceAll(msg, apiKey, "<redacted>")
		msg = strings.ReplaceAll(msg, url.PathEscape(apiKey), "<redacted>")
	}
	return msg
}

func looksLikeInvalidKey(body []byte) bool {
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "invalid api key") || strings.Contains(lower, "invalid key")
}

func decodeEventList(body []byte, key string) ([]Event, error) {
	raw, ok, err := extractJSONField(body, key)
	if err != nil {
		return nil, err
	}
	if !ok || isNullOrStringMessage(raw) {
		return nil, nil
	}
	var events []Event
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %v", ErrUnusableAnswer, key, err)
	}
	return events, nil
}

func decodeLeagueList(body []byte) ([]League, error) {
	raw, ok, err := extractJSONField(body, "leagues")
	if err != nil {
		return nil, err
	}
	if !ok || isNullOrStringMessage(raw) {
		return nil, nil
	}
	var leagues []League
	if err := json.Unmarshal(raw, &leagues); err != nil {
		return nil, fmt.Errorf("%w: decode leagues: %v", ErrUnusableAnswer, err)
	}
	return leagues, nil
}

func decodeLeagueSummaries(body []byte) ([]LeagueSummary, error) {
	raw, ok, err := extractJSONField(body, "leagues")
	if err != nil {
		return nil, err
	}
	if !ok || isNullOrStringMessage(raw) {
		return nil, nil
	}
	var leagues []LeagueSummary
	if err := json.Unmarshal(raw, &leagues); err != nil {
		return nil, fmt.Errorf("%w: decode all leagues: %v", ErrUnusableAnswer, err)
	}
	return leagues, nil
}

func decodeSeasonList(body []byte) ([]SeasonEntry, error) {
	raw, ok, err := extractJSONField(body, "seasons")
	if err != nil {
		return nil, err
	}
	if !ok || isNullOrStringMessage(raw) {
		return nil, nil
	}
	var seasons []SeasonEntry
	if err := json.Unmarshal(raw, &seasons); err != nil {
		return nil, fmt.Errorf("%w: decode seasons: %v", ErrUnusableAnswer, err)
	}
	return seasons, nil
}

func extractJSONField(body []byte, key string) (json.RawMessage, bool, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, false, fmt.Errorf("%w: invalid json: %v", ErrUnusableAnswer, err)
	}
	if msgRaw, hasMsg := envelope["message"]; hasMsg && looksLikeInvalidKey(msgRaw) {
		return nil, false, fmt.Errorf("%w: upstream reported invalid api key", ErrKeyRejected)
	}
	raw, ok := envelope[key]
	return raw, ok, nil
}

func isNullOrStringMessage(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return true
	}
	// TheSportsDB occasionally returns a string like "no data found" instead of null.
	return strings.HasPrefix(trimmed, `"`)
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func cloneEvent(ev *Event) *Event {
	if ev == nil {
		return nil
	}
	cp := *ev
	return &cp
}

func cloneEvents(events []Event) []Event {
	if len(events) == 0 {
		return nil
	}
	out := make([]Event, len(events))
	copy(out, events)
	return out
}

func cloneLeague(l *League) *League {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}
