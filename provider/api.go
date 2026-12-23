package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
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
	httpClient    *http.Client
	now           func() time.Time
	minPause      time.Duration
	defaultPause  time.Duration
	retryBuffer   time.Duration
	maxInlineWait time.Duration

	mu            sync.Mutex
	userAgent     string
	apiKey        string
	limiter       *rate.Limiter
	customLimiter bool
	pauseUntil    time.Time

	eventsByID    *cachedFlight[*Event]
	searchByKey   *cachedFlight[[]Event]
	seasonEvents  *cachedFlight[[]Event]
	leaguesByID   *cachedFlight[*League]
	leagueSeasons *cachedFlight[[]SeasonEntry]
	allLeagues    *cachedFlight[[]LeagueSummary]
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
			cp := *hc
			c.httpClient = &cp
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

// withRetryTiming lets tests exercise short inline retries deterministically.
func withRetryTiming(minPause, defaultPause, buffer time.Duration) APIOption {
	return func(c *APIClient) {
		if minPause > 0 {
			c.minPause = minPause
		}
		if defaultPause > 0 {
			c.defaultPause = defaultPause
		}
		if buffer >= 0 {
			c.retryBuffer = buffer
		}
	}
}

// NewAPIClient creates a TheSportsDB API v1 client configured for the free key by default.
func NewAPIClient(opts ...APIOption) *APIClient {
	c := &APIClient{
		baseURL:       DefaultBaseURL,
		userAgent:     "silo-plugin-metadata-thesportsdb",
		httpClient:    &http.Client{Timeout: defaultHTTPTimeout},
		now:           time.Now,
		minPause:      minRateLimitPause,
		defaultPause:  defaultRateLimitPause,
		retryBuffer:   retryAfterBuffer,
		maxInlineWait: defaultMaxInlineWait,
		apiKey:        FreeAPIKey,
		limiter:       rate.NewLimiter(rate.Every(freeKeyInterval), freeKeyBurst),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.installRedirectGuard()
	c.eventsByID = newCachedFlight[*Event](eventCacheMaxSize, c.now)
	c.searchByKey = newCachedFlight[[]Event](searchCacheMaxSize, c.now)
	c.seasonEvents = newCachedFlight[[]Event](seasonCacheMaxSize, c.now)
	c.leaguesByID = newCachedFlight[*League](leagueCacheMaxSize, c.now)
	c.leagueSeasons = newCachedFlight[[]SeasonEntry](seasonsCacheMaxSize, c.now)
	c.allLeagues = newCachedFlight[[]LeagueSummary](4, c.now)
	return c
}

// installRedirectGuard prevents Go's http.Client from following 3xx redirects
// off the configured API host, ensuring the API key path can never be sent to
// an untrusted third-party host.
func (c *APIClient) installRedirectGuard() {
	if c.httpClient.CheckRedirect != nil {
		return
	}
	base, err := url.Parse(c.baseURL)
	if err != nil || base.Host == "" || base.Scheme == "" {
		c.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("refusing redirect without valid base url")
		}
		return
	}
	allowedHost := strings.ToLower(base.Host)
	allowedScheme := strings.ToLower(base.Scheme)
	c.httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		if req.URL == nil || req.URL.User != nil ||
			strings.ToLower(req.URL.Host) != allowedHost ||
			strings.ToLower(req.URL.Scheme) != allowedScheme {
			return errors.New("refusing cross-host redirect")
		}
		return nil
	}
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

// SetUserAgent updates the User-Agent header sent on outbound requests.
func (c *APIClient) SetUserAgent(ua string) {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return
	}
	c.mu.Lock()
	c.userAgent = trimmed
	c.mu.Unlock()
}

// SearchEvents queries searchevents.php?e=<query>[&s=<season>].
func (c *APIClient) SearchEvents(ctx context.Context, query, season string) ([]Event, error) {
	q := strings.TrimSpace(query)
	s := strings.TrimSpace(season)
	if q == "" {
		return nil, nil
	}
	cacheKey := strings.ToLower(q) + "|" + s
	events, err := c.searchByKey.Load(ctx, cacheKey, searchCacheTTL, func() ([]Event, error) {
		params := url.Values{"e": {q}}
		if s != "" {
			params.Set("s", s)
		}
		parsed, err := fetchList[Event](ctx, c, "searchevents.php", params, "event")
		if err != nil {
			return nil, err
		}
		c.cacheEvents(parsed)
		return parsed, nil
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(events), nil
}

// LookupEvent queries lookupevent.php?id=<eventID>.
func (c *APIClient) LookupEvent(ctx context.Context, eventID string) (*Event, error) {
	id := strings.TrimSpace(eventID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	ev, err := c.eventsByID.Load(ctx, id, eventCacheTTL, func() (*Event, error) {
		events, err := fetchList[Event](ctx, c, "lookupevent.php", url.Values{"id": {id}}, "events")
		if err != nil || len(events) == 0 {
			return nil, err
		}
		c.cacheEvents(events)
		return &events[0], nil
	})
	if err != nil {
		return nil, err
	}
	return clonePtr(ev), nil
}

// EventsSeason queries eventsseason.php?id=<leagueID>&s=<season>. Its rows are
// good for matching but incomplete: they omit the description, city, fanart,
// square art, banner, and result that searchevents.php and lookupevent.php
// return, so they never enter the event cache.
func (c *APIClient) EventsSeason(ctx context.Context, leagueID, season string) ([]Event, error) {
	id := strings.TrimSpace(leagueID)
	s := strings.TrimSpace(season)
	if !isDigitsOnly(id) || s == "" {
		return nil, nil
	}
	cacheKey := id + ":" + s
	events, err := c.seasonEvents.Load(ctx, cacheKey, seasonCacheTTL, func() ([]Event, error) {
		return fetchList[Event](ctx, c, "eventsseason.php", url.Values{"id": {id}, "s": {s}}, "events")
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(events), nil
}

// LookupLeague queries lookupleague.php?id=<leagueID>.
func (c *APIClient) LookupLeague(ctx context.Context, leagueID string) (*League, error) {
	id := strings.TrimSpace(leagueID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	league, err := c.leaguesByID.Load(ctx, id, leagueCacheTTL, func() (*League, error) {
		leagues, err := fetchList[League](ctx, c, "lookupleague.php", url.Values{"id": {id}}, "leagues")
		if err != nil || len(leagues) == 0 {
			return nil, err
		}
		return &leagues[0], nil
	})
	if err != nil {
		return nil, err
	}
	return clonePtr(league), nil
}

// LeagueSeasons queries search_all_seasons.php?id=<leagueID>.
func (c *APIClient) LeagueSeasons(ctx context.Context, leagueID string) ([]SeasonEntry, error) {
	id := strings.TrimSpace(leagueID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	seasons, err := c.leagueSeasons.Load(ctx, id, leagueCacheTTL, func() ([]SeasonEntry, error) {
		return fetchList[SeasonEntry](ctx, c, "search_all_seasons.php", url.Values{"id": {id}}, "seasons")
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(seasons), nil
}

// AllLeagues queries all_leagues.php and caches the result for 24 hours.
func (c *APIClient) AllLeagues(ctx context.Context) ([]LeagueSummary, error) {
	leagues, err := c.allLeagues.Load(ctx, "all", allLeaguesCacheTTL, func() ([]LeagueSummary, error) {
		return fetchList[LeagueSummary](ctx, c, "all_leagues.php", nil, "leagues")
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(leagues), nil
}

func fetchList[T any](ctx context.Context, c *APIClient, endpoint string, params url.Values, field string) ([]T, error) {
	body, err := c.doGet(ctx, endpoint, params)
	if err != nil {
		return nil, err
	}
	return decodeList[T](body, field)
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
	waitBudget := c.maxInlineWait
	body, retryPause, err := c.doGetOnce(ctx, endpoint, params, &waitBudget)
	if err == nil || retryPause <= 0 || retryPause > waitBudget {
		return body, err
	}
	if waitErr := c.waitInline(ctx, retryPause); waitErr != nil {
		return nil, waitErr
	}
	waitBudget -= retryPause
	body, _, err = c.doGetOnce(ctx, endpoint, params, &waitBudget)
	return body, err
}

func (c *APIClient) waitIfPaused(ctx context.Context, waitBudget *time.Duration) error {
	c.mu.Lock()
	pauseUntil := c.pauseUntil
	c.mu.Unlock()

	if now := c.now(); !pauseUntil.IsZero() && now.Before(pauseUntil) {
		remaining := pauseUntil.Sub(now)
		if *waitBudget > 0 && remaining <= *waitBudget {
			if err := c.waitInline(ctx, remaining); err != nil {
				return err
			}
			*waitBudget -= remaining
			return nil
		}
		return fmt.Errorf("%w: paused for %s", ErrRateLimited, remaining.Round(time.Second))
	}
	return nil
}

func (c *APIClient) doGetOnce(ctx context.Context, endpoint string, params url.Values, waitBudget *time.Duration) ([]byte, time.Duration, error) {
	if err := c.waitIfPaused(ctx, waitBudget); err != nil {
		return nil, 0, err
	}

	c.mu.Lock()
	apiKey := c.apiKey
	userAgent := c.userAgent
	limiter := c.limiter
	c.mu.Unlock()

	if err := limiter.Wait(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("%w: %w", ErrRateLimited, err)
	}

	// Re-check pause after waiting on the limiter in case another request hit 429.
	if err := c.waitIfPaused(ctx, waitBudget); err != nil {
		return nil, 0, err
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
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		// Never expose the raw *url.Error URL because the API key lives in the path.
		return nil, 0, fmt.Errorf("%w: %s request failed: %v", ErrUnavailable, endpoint, sanitizeHTTPError(err, apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests {
		pause := parseRetryAfter(resp.Header.Get("Retry-After"), c.now(), c.minPause, c.defaultPause)
		pause = c.setPause(pause + c.retryBuffer)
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
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("%w: read %s response: %v", ErrUnavailable, endpoint, sanitizeHTTPError(err, apiKey))
	}
	if len(body) > maxResponseBytes {
		return nil, 0, fmt.Errorf("%w: %s response exceeded %d bytes", ErrUnusableAnswer, endpoint, maxResponseBytes)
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
	if d < c.minPause {
		d = c.minPause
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

func parseRetryAfter(header string, now time.Time, floor, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(header)
	if raw == "" {
		return fallback
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return floor
		}
		if int64(secs) >= int64(maxRateLimitPause/time.Second) {
			return maxRateLimitPause
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := when.Sub(now)
		if d <= 0 {
			return floor
		}
		if d > maxRateLimitPause {
			return maxRateLimitPause
		}
		return d
	}
	return fallback
}

func sanitizeHTTPError(err error, apiKey string) string {
	if err == nil {
		return ""
	}
	for {
		var ue *url.Error
		if !errors.As(err, &ue) || ue.Err == nil {
			break
		}
		err = ue.Err
	}
	msg := err.Error()
	if apiKey != "" && apiKey != FreeAPIKey {
		// Redact longest encoded forms first so keys containing '%', '+', or
		// spaces cannot leave partial escape sequences behind.
		variants := []string{url.PathEscape(apiKey), url.QueryEscape(apiKey), apiKey}
		slices.SortFunc(variants, func(a, b string) int {
			return len(b) - len(a)
		})
		for _, v := range variants {
			if v != "" {
				msg = strings.ReplaceAll(msg, v, "<redacted>")
			}
		}
	}
	return msg
}

func looksLikeInvalidKey(body []byte) bool {
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "invalid api key") || strings.Contains(lower, "invalid key")
}

func decodeList[T any](body []byte, key string) ([]T, error) {
	raw, ok, err := extractJSONField(body, key)
	if err != nil {
		return nil, err
	}
	if !ok || isNullOrStringMessage(raw) {
		return nil, nil
	}
	var items []T
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrUnusableAnswer, key, err)
	}
	return items, nil
}

func extractJSONField(body []byte, key string) (json.RawMessage, bool, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, false, fmt.Errorf("%w: invalid json: %w", ErrUnusableAnswer, err)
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

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}
