package provider

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxSearchAttempts    = 4
	maxSearchResults     = 10
	externalIDMapTTL     = 24 * time.Hour
	externalIDMapMaxSize = 4000
)

// Client implements the TheSportsDB metadata and artwork provider logic for
// standalone sporting event movies and optional league TV series.
type Client struct {
	api             *APIClient
	externalToEvent *ttlCache[string, string]

	mu  sync.RWMutex
	cfg Config
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithAPIClient supplies a custom APIClient (useful for unit tests).
func WithAPIClient(api *APIClient) ClientOption {
	return func(c *Client) {
		if api != nil {
			c.api = api
		}
	}
}

// WithUserAgent sets the User-Agent header on the default APIClient.
func WithUserAgent(ua string) ClientOption {
	return func(c *Client) {
		if c.api != nil && strings.TrimSpace(ua) != "" {
			c.api.userAgent = strings.TrimSpace(ua)
		}
	}
}

// WithConfig sets the initial provider Config.
func WithConfig(cfg Config) ClientOption {
	return func(c *Client) {
		c.cfg = cfg.Normalize()
	}
}

// NewClient creates a ready-to-use TheSportsDB provider client.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		api: NewAPIClient(),
		cfg: DefaultConfig(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.externalToEvent = newTTLCache[string, string](externalIDMapMaxSize, c.api.now)
	c.api.SetAPIKey(c.cfg.EffectiveAPIKey())
	return c
}

// SetConfig atomically updates the provider configuration.
func (c *Client) SetConfig(cfg Config) {
	normalized := cfg.Normalize()
	c.mu.Lock()
	c.cfg = normalized
	c.mu.Unlock()
	c.api.SetAPIKey(normalized.EffectiveAPIKey())
}

func (c *Client) config() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// Search searches TheSportsDB for individual sporting events (movie mode) or
// sports leagues (optional series mode).
func (c *Client) Search(ctx context.Context, req SearchRequest) ([]SearchResult, error) {
	cfg := c.config()
	itemType := normalizeItemType(req.ItemType)

	if itemType == "series" {
		if !cfg.EnableSeries {
			return nil, nil
		}
		return c.searchSeries(ctx, req)
	}
	if itemType != "movie" {
		return nil, nil
	}

	if id := resolveProviderID("", req.ProviderIDs); id != "" {
		ev, err := c.api.LookupEvent(ctx, id)
		if err != nil {
			return nil, err
		}
		if ev == nil {
			return nil, nil
		}
		return []SearchResult{eventToSearchResult(*ev)}, nil
	}

	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}

	ranked, err := c.searchMovieEvents(ctx, query, req.Year, cfg, minSearchResultScore)
	if err != nil {
		return nil, err
	}
	if len(ranked) > maxSearchResults {
		ranked = ranked[:maxSearchResults]
	}
	out := make([]SearchResult, len(ranked))
	for i, item := range ranked {
		out[i] = eventToSearchResult(item.event)
	}
	return out, nil
}

// GetMetadata returns metadata for a matched event (movie) or league (series).
// When placed below TMDB in a sports movie library, a request with an empty
// own ProviderID and a non-empty FilePath resolves the event from the file and
// parent folder name and attaches the TheSportsDB event ID.
func (c *Client) GetMetadata(ctx context.Context, req MetadataRequest) (*Result, error) {
	cfg := c.config()
	itemType := normalizeItemType(req.ItemType)
	id := resolveProviderID(req.ProviderID, req.ProviderIDs)

	if itemType == "series" {
		if !cfg.EnableSeries || id == "" {
			return nil, nil
		}
		return c.getSeriesMetadata(ctx, id)
	}
	if itemType != "movie" {
		return nil, nil
	}

	if id != "" {
		ev, err := c.api.LookupEvent(ctx, id)
		if err != nil {
			return nil, err
		}
		if ev == nil {
			return nil, nil
		}
		c.recordExternalEventIDs(req.ProviderIDs, ev.IDEvent)
		return eventToMetadataResult(*ev, cfg), nil
	}

	// Enrichment/fallback below TMDB via FilePath.
	if !cfg.MatchByFilePath || strings.TrimSpace(req.FilePath) == "" {
		return nil, nil
	}
	title, year, ok := parseEventFromFilePath(req.FilePath)
	if !ok {
		return nil, nil
	}
	ranked, err := c.searchMovieEvents(ctx, title, year, cfg, minFilePathMatchScore)
	if err != nil {
		return nil, err
	}
	if len(ranked) == 0 {
		return nil, nil
	}
	c.recordExternalEventIDs(req.ProviderIDs, ranked[0].event.IDEvent)
	return eventToMetadataResult(ranked[0].event, cfg), nil
}

// GetImages returns available artwork for an identified event (movie/episode)
// or league (series). When Silo's image picker calls GetImages with only
// external lookup IDs (tmdb/imdb), it uses the in-memory mapping recorded
// during GetMetadata without issuing speculative search requests.
func (c *Client) GetImages(ctx context.Context, req ImageRequest) ([]Image, error) {
	cfg := c.config()
	itemType := normalizeItemType(req.ItemType)
	id := resolveProviderID(req.ProviderID, req.ProviderIDs)
	if id == "" && itemType == "movie" {
		id = c.resolveExternalEventID(req.ProviderIDs)
	}
	if id == "" {
		return nil, nil
	}

	if itemType == "series" {
		if !cfg.EnableSeries || req.SeasonNumber != nil {
			return nil, nil
		}
		league, err := c.api.LookupLeague(ctx, id)
		if err != nil {
			return nil, err
		}
		if league == nil {
			return nil, nil
		}
		return leagueToImages(*league), nil
	}

	if itemType != "movie" && itemType != "episode" {
		return nil, nil
	}
	ev, err := c.api.LookupEvent(ctx, id)
	if err != nil {
		return nil, err
	}
	if ev == nil {
		return nil, nil
	}
	return eventToImages(*ev, cfg), nil
}

// GetSeasons returns year-based seasons for a matched league in series mode.
func (c *Client) GetSeasons(ctx context.Context, req SeasonsRequest) ([]SeasonResult, error) {
	cfg := c.config()
	if !cfg.EnableSeries {
		return nil, nil
	}
	id := resolveProviderID(req.SeriesProviderID, req.ProviderIDs)
	if id == "" {
		return nil, nil
	}
	entries, err := c.api.LeagueSeasons(ctx, id)
	if err != nil {
		return nil, err
	}
	return seasonsToResults(id, entries), nil
}

// GetEpisodes returns chronologically ordered event episodes for one league season.
func (c *Client) GetEpisodes(ctx context.Context, req EpisodesRequest) ([]EpisodeResult, error) {
	cfg := c.config()
	if !cfg.EnableSeries {
		return nil, nil
	}
	id := resolveProviderID(req.SeriesProviderID, req.ProviderIDs)
	if id == "" || req.SeasonNumber <= 0 {
		return nil, nil
	}

	seasonLabel := strconv.Itoa(req.SeasonNumber)
	if entries, err := c.api.LeagueSeasons(ctx, id); err == nil {
		for _, entry := range entries {
			if num, ok := parseSeasonNumber(entry.StrSeason); ok && num == req.SeasonNumber {
				seasonLabel = strings.TrimSpace(entry.StrSeason)
				break
			}
		}
	}

	events, err := c.api.EventsSeason(ctx, id, seasonLabel)
	if err != nil {
		return nil, err
	}
	return eventsToEpisodes(req.SeasonNumber, events, cfg), nil
}

func (c *Client) searchSeries(ctx context.Context, req SearchRequest) ([]SearchResult, error) {
	if id := resolveProviderID("", req.ProviderIDs); id != "" {
		league, err := c.api.LookupLeague(ctx, id)
		if err != nil {
			return nil, err
		}
		if league == nil {
			return nil, nil
		}
		res := leagueToMetadataResult(*league, 0)
		if res == nil {
			return nil, nil
		}
		return []SearchResult{{
			ProviderID:       res.ProviderID,
			ProviderIDs:      res.ProviderIDs,
			Title:            res.Title,
			TitleAliases:     res.TitleAliases,
			TitleLanguage:    res.TitleLanguage,
			OriginalLanguage: res.OriginalLanguage,
			Year:             res.Year,
			ImageURL:         res.PosterURL,
			Overview:         res.Overview,
		}}, nil
	}

	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}
	leagues, err := c.api.AllLeagues(ctx)
	if err != nil {
		return nil, err
	}
	matches := rankLeagueMatches(query, leagues, maxSearchResults)
	out := make([]SearchResult, 0, len(matches))
	for _, m := range matches {
		id := strings.TrimSpace(m.IDLeague)
		var aliases []TitleAlias
		for _, alt := range strings.Split(m.StrLeagueAlternate, ",") {
			alt = strings.TrimSpace(alt)
			if alt != "" && !strings.EqualFold(alt, m.StrLeague) {
				aliases = append(aliases, TitleAlias{Title: alt, Language: "en", Kind: "alternate"})
			}
		}
		out = append(out, SearchResult{
			ProviderID:       id,
			ProviderIDs:      map[string]string{capabilityID: id},
			Title:            strings.TrimSpace(m.StrLeague),
			TitleAliases:     aliases,
			TitleLanguage:    "en",
			OriginalLanguage: "en",
		})
	}
	return out, nil
}

func (c *Client) getSeriesMetadata(ctx context.Context, leagueID string) (*Result, error) {
	league, err := c.api.LookupLeague(ctx, leagueID)
	if err != nil {
		return nil, err
	}
	if league == nil {
		return nil, nil
	}
	seasonCount := 0
	if entries, err := c.api.LeagueSeasons(ctx, leagueID); err == nil {
		seasonCount = len(seasonsToResults(leagueID, entries))
	}
	return leagueToMetadataResult(*league, seasonCount), nil
}

// searchMovieEvents combines season-list caching and bounded searchevents.php
// queries to resolve an event with minimal upstream requests.
func (c *Client) searchMovieEvents(ctx context.Context, title string, year int, cfg Config, minScore float64) ([]scoredEvent, error) {
	leagueID := inferKnownLeagueID(title)
	seasonStr := ""
	if year >= 1900 && year <= 2099 {
		seasonStr = strconv.Itoa(year)
	}

	var collected []Event

	// 1. Check in-memory season cache first (zero HTTP calls!).
	if leagueID != "" && seasonStr != "" {
		if cached, ok := c.api.CachedSeasonEvents(leagueID, seasonStr); ok {
			collected = append(collected, cached...)
			if ranked := rankEventMatches(title, year, collected, minScore); len(ranked) > 0 && ranked[0].score >= earlyStopScore {
				return ranked, nil
			}
		} else if !cfg.IsFreeKey() {
			// With a personal/Patreon key, eventsseason.php returns the entire
			// year in 1 request — ideal for UFC/Boxing libraries.
			events, err := c.api.EventsSeason(ctx, leagueID, seasonStr)
			if err != nil {
				return nil, err
			}
			collected = append(collected, events...)
			if ranked := rankEventMatches(title, year, collected, minScore); len(ranked) > 0 && ranked[0].score >= earlyStopScore {
				return ranked, nil
			}
		}
	}

	// 2. Query searchevents.php using normalized query variants, stopping as
	// soon as a high-confidence match is found.
	queries := buildSearchQueries(title, year)
	if len(queries) > maxSearchAttempts {
		queries = queries[:maxSearchAttempts]
	}
	for _, q := range queries {
		events, err := c.api.SearchEvents(ctx, q.Query, q.Season)
		if err != nil {
			// If we already found a usable candidate before hitting a transient
			// limit on a secondary fallback query, return what we have.
			if ranked := rankEventMatches(title, year, collected, minScore); len(ranked) > 0 {
				return ranked, nil
			}
			return nil, err
		}
		collected = append(collected, events...)
		if ranked := rankEventMatches(title, year, collected, minScore); len(ranked) > 0 && ranked[0].score >= earlyStopScore {
			return ranked, nil
		}
	}

	ranked := rankEventMatches(title, year, collected, minScore)
	if len(ranked) > 0 {
		return ranked, nil
	}

	// 3. Final fallback on the free key: check eventsseason.php (covers the
	// first 15 events of the season) if we haven't checked it yet.
	if cfg.IsFreeKey() && leagueID != "" && seasonStr != "" {
		if _, alreadyCached := c.api.CachedSeasonEvents(leagueID, seasonStr); !alreadyCached {
			events, err := c.api.EventsSeason(ctx, leagueID, seasonStr)
			if err != nil {
				return nil, err
			}
			collected = append(collected, events...)
			ranked = rankEventMatches(title, year, collected, minScore)
		}
	}

	return ranked, nil
}

func (c *Client) recordExternalEventIDs(ids map[string]string, eventID string) {
	if c.externalToEvent == nil || !isDigitsOnly(strings.TrimSpace(eventID)) || len(ids) == 0 {
		return
	}
	eventID = strings.TrimSpace(eventID)
	for _, key := range []string{"tmdb", "imdb"} {
		if val := strings.ToLower(strings.TrimSpace(ids[key])); val != "" {
			c.externalToEvent.Set(key+":"+val, eventID, externalIDMapTTL)
		}
	}
}

func (c *Client) resolveExternalEventID(ids map[string]string) string {
	if c.externalToEvent == nil || len(ids) == 0 {
		return ""
	}
	for _, key := range []string{"tmdb", "imdb"} {
		if val := strings.ToLower(strings.TrimSpace(ids[key])); val != "" {
			if eventID, ok := c.externalToEvent.Get(key + ":" + val); ok && isDigitsOnly(eventID) {
				return eventID
			}
		}
	}
	return ""
}

func resolveProviderID(direct string, ids map[string]string) string {
	raw := strings.TrimSpace(direct)
	if raw == "" && ids != nil {
		raw = strings.TrimSpace(ids[capabilityID])
	}
	if raw == "" {
		return ""
	}
	raw = strings.TrimPrefix(raw, "event:")
	raw = strings.TrimPrefix(raw, "league:")
	raw = strings.TrimSpace(raw)
	if !isDigitsOnly(raw) {
		return ""
	}
	return raw
}

func normalizeItemType(itemType string) string {
	t := strings.ToLower(strings.TrimSpace(itemType))
	if t == "" {
		return "movie"
	}
	return t
}
