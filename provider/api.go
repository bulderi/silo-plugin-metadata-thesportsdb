package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"
)

const (
	// DefaultBaseURL is TheSportsDB API v1 JSON base URL.
	DefaultBaseURL = "https://www.thesportsdb.com/api/v1/json"

	defaultHTTPTimeout = 20 * time.Second
	maxResponseBytes   = 16 << 20 // 16 MiB
	// maxListItems bounds what a response can expand to in memory: "{}" takes 3
	// bytes to send and several hundred to hold. The longest real lists have a
	// few thousand items.
	maxListItems = 20_000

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
	minPause      time.Duration
	defaultPause  time.Duration
	retryBuffer   time.Duration
	maxInlineWait time.Duration

	mu            sync.Mutex
	apiKey        string
	limiter       *rate.Limiter
	customLimiter bool
	pauseUntil    time.Time

	eventsByID    *ttlCache[*Event]
	searchByKey   *ttlCache[[]*matchEvent]
	seasonEvents  *ttlCache[[]*matchEvent]
	leaguesByID   *ttlCache[*League]
	leagueSeasons *ttlCache[[]SeasonEntry]
	allLeagues    *ttlCache[[]matchLeague]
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

// WithUserAgent sets the User-Agent header sent on outbound requests.
func WithUserAgent(userAgent string) APIOption {
	return func(c *APIClient) { c.userAgent = userAgent }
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
		opt(c)
	}
	c.installRedirectGuard()
	c.eventsByID = newTTLCache[*Event](eventCacheMaxSize, eventCacheTTL, c.now)
	c.searchByKey = newTTLCache[[]*matchEvent](searchCacheMaxSize, searchCacheTTL, c.now)
	c.seasonEvents = newTTLCache[[]*matchEvent](seasonCacheMaxSize, seasonCacheTTL, c.now)
	c.leaguesByID = newTTLCache[*League](leagueCacheMaxSize, leagueCacheTTL, c.now)
	c.leagueSeasons = newTTLCache[[]SeasonEntry](seasonsCacheMaxSize, leagueCacheTTL, c.now)
	c.allLeagues = newTTLCache[[]matchLeague](1, allLeaguesCacheTTL, c.now)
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
	effective := effectiveAPIKey(key)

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

// Lookups return cached values shared between callers, which must not modify
// them.

// SearchEvents queries searchevents.php?e=<query>[&s=<season>].
func (c *APIClient) SearchEvents(ctx context.Context, query, season string) ([]*matchEvent, error) {
	q := strings.TrimSpace(query)
	s := strings.TrimSpace(season)
	if q == "" {
		return nil, nil
	}
	return c.searchByKey.Load(ctx, strings.ToLower(q)+"|"+s, func() ([]*matchEvent, error) {
		params := url.Values{"e": {q}}
		if s != "" {
			params.Set("s", s)
		}
		events, err := fetchEvents(ctx, c, "searchevents.php", params, "event")
		for _, ev := range events {
			if id := strings.TrimSpace(ev.IDEvent); isDigitsOnly(id) {
				c.eventsByID.Set(id, &ev.Event)
			}
		}
		return events, err
	})
}

// LookupEvent queries lookupevent.php?id=<eventID>.
func (c *APIClient) LookupEvent(ctx context.Context, eventID string) (*Event, error) {
	id := strings.TrimSpace(eventID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	return c.eventsByID.Load(ctx, id, func() (*Event, error) {
		return first(fetchList[Event](ctx, c, "lookupevent.php", url.Values{"id": {id}}, "events"))
	})
}

// EventsSeason queries eventsseason.php?id=<leagueID>&s=<season>. Its rows are
// good for matching but incomplete: they omit the description, city, fanart,
// square art, banner, and result that searchevents.php and lookupevent.php
// return, so they never enter the event cache.
func (c *APIClient) EventsSeason(ctx context.Context, leagueID, season string) ([]*matchEvent, error) {
	id := strings.TrimSpace(leagueID)
	s := strings.TrimSpace(season)
	if !isDigitsOnly(id) || s == "" {
		return nil, nil
	}
	return c.seasonEvents.Load(ctx, id+":"+s, func() ([]*matchEvent, error) {
		return fetchEvents(ctx, c, "eventsseason.php", url.Values{"id": {id}, "s": {s}}, "events")
	})
}

// LookupLeague queries lookupleague.php?id=<leagueID>.
func (c *APIClient) LookupLeague(ctx context.Context, leagueID string) (*League, error) {
	id := strings.TrimSpace(leagueID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	return c.leaguesByID.Load(ctx, id, func() (*League, error) {
		return first(fetchList[League](ctx, c, "lookupleague.php", url.Values{"id": {id}}, "leagues"))
	})
}

// LeagueSeasons queries search_all_seasons.php?id=<leagueID>.
func (c *APIClient) LeagueSeasons(ctx context.Context, leagueID string) ([]SeasonEntry, error) {
	id := strings.TrimSpace(leagueID)
	if !isDigitsOnly(id) {
		return nil, nil
	}
	return c.leagueSeasons.Load(ctx, id, func() ([]SeasonEntry, error) {
		return fetchList[SeasonEntry](ctx, c, "search_all_seasons.php", url.Values{"id": {id}}, "seasons")
	})
}

// AllLeagues queries all_leagues.php and caches the result for 24 hours.
func (c *APIClient) AllLeagues(ctx context.Context) ([]matchLeague, error) {
	return c.allLeagues.Load(ctx, "all", func() ([]matchLeague, error) {
		leagues, err := fetchList[LeagueSummary](ctx, c, "all_leagues.php", nil, "leagues")
		out := make([]matchLeague, len(leagues))
		for i, l := range leagues {
			out[i] = newMatchLeague(l)
		}
		return out, err
	})
}

func fetchEvents(ctx context.Context, c *APIClient, endpoint string, params url.Values, field string) ([]*matchEvent, error) {
	events, err := fetchList[Event](ctx, c, endpoint, params, field)
	out := make([]*matchEvent, len(events))
	for i, ev := range events {
		out[i] = newMatchEvent(ev)
	}
	return out, err
}

func fetchList[T any](ctx context.Context, c *APIClient, endpoint string, params url.Values, field string) ([]T, error) {
	body, err := c.doGet(ctx, endpoint, params)
	if err != nil {
		return nil, err
	}
	return decodeList[T](body, field)
}

func first[T any](items []T, err error) (*T, error) {
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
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
	req.Header.Set("User-Agent", c.userAgent)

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
	if apiKey == "" || apiKey == FreeAPIKey {
		return err.Error()
	}
	if len(apiKey) > 1024 || !utf8.ValidString(apiKey) { // No real key.
		return "details withheld"
	}
	return keyPattern(apiKey).ReplaceAllLiteralString(err.Error(), "<redacted>")
}

// keyPattern matches apiKey with any of its characters percent-encoded or
// escaped by %q, in any letter case. Go's HTTP errors quote what the server
// sent, so the server decides how a key it echoes is written.
func keyPattern(apiKey string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?i)")
	for _, r := range apiKey {
		char := string(r)
		b.WriteString(`(?:\\?` + regexp.QuoteMeta(char) + "|")
		if r == ' ' {
			b.WriteString(`\+|`)
		}
		for _, octet := range []byte(char) {
			fmt.Fprintf(&b, "%%%02x", octet)
		}
		b.WriteByte(')')
	}
	return regexp.MustCompile(b.String())
}

func looksLikeInvalidKey(body []byte) bool {
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "invalid api key") || strings.Contains(lower, "invalid key")
}

func decodeList[T any](body []byte, key string) ([]T, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("%w: invalid json: %w", ErrUnusableAnswer, err)
	}
	if looksLikeInvalidKey(envelope["message"]) {
		return nil, fmt.Errorf("%w: upstream reported invalid api key", ErrKeyRejected)
	}
	raw := envelope[key]
	// TheSportsDB occasionally returns a string like "no data found" instead of null.
	if len(raw) == 0 || raw[0] == '"' {
		return nil, nil
	}
	if tooManyItems(raw) {
		return nil, fmt.Errorf("%w: %s has more than %d items", ErrUnusableAnswer, key, maxListItems)
	}
	var items []T
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrUnusableAnswer, key, err)
	}
	return items, nil
}

// tooManyItems reports whether list, a valid JSON array, exceeds maxListItems.
func tooManyItems(list []byte) bool {
	if len(list) < 3*maxListItems { // The shortest object and its comma take 3 bytes.
		return false
	}
	depth, commas := 0, 0
	for i := 0; i < len(list); i++ {
		switch list[i] {
		case '"':
			for i++; list[i] != '"'; i++ {
				if list[i] == '\\' {
					i++
				}
			}
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 1 {
				commas++
			}
		}
	}
	return commas >= maxListItems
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
