package provider

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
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
	externalToEvent *ttlCache[string]
	cfg             atomic.Pointer[Config]
}

// NewClient creates a ready-to-use TheSportsDB provider client.
func NewClient(api *APIClient, cfg Config) *Client {
	c := &Client{
		api:             api,
		externalToEvent: newTTLCache[string](externalIDMapMaxSize, externalIDMapTTL),
	}
	c.SetConfig(cfg)
	return c
}

// SetConfig atomically updates the provider configuration.
func (c *Client) SetConfig(cfg Config) {
	c.cfg.Store(&cfg)
	c.api.SetAPIKey(cfg.APIKey)
}

// Search searches TheSportsDB for individual sporting events (movie mode) or
// sports leagues (optional series mode).
func (c *Client) Search(ctx context.Context, req SearchRequest) ([]SearchResult, error) {
	cfg := *c.cfg.Load()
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

	query := parseTitle(req.Query)
	if query.auxiliary {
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
		out[i] = eventToSearchResult(item.event.Event)
	}
	return out, nil
}

// GetMetadata returns metadata for a matched event (movie) or league (series).
// When placed below TMDB in a sports movie library, a request with an empty
// own ProviderID and a non-empty FilePath resolves the event from the file and
// parent folder name and attaches the TheSportsDB event ID.
func (c *Client) GetMetadata(ctx context.Context, req MetadataRequest) (*Result, error) {
	cfg := *c.cfg.Load()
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
	// Ranking deduplicates IDs. Search tie-breakers cannot identify the file.
	if len(ranked) == 0 || (len(ranked) > 1 && ranked[0].score == ranked[1].score) {
		return nil, nil
	}
	matched := ranked[0].event.Event
	c.recordExternalEventIDs(req.ProviderIDs, matched.IDEvent)
	// A match from a season list lacks artwork and text. If the full event is out
	// of reach right now, the partial one still attaches the ID, and the next
	// refresh fills in the rest.
	if ev, err := c.api.LookupEvent(ctx, matched.IDEvent); err == nil && ev != nil {
		matched = *ev
	}
	return eventToMetadataResult(matched, cfg), nil
}

// GetImages returns available artwork for an identified event (movie) or
// league (series). When Silo's image picker calls GetImages with only
// external lookup IDs (tmdb/imdb), it uses the in-memory mapping recorded
// during GetMetadata without issuing speculative search requests.
func (c *Client) GetImages(ctx context.Context, req ImageRequest) ([]Image, error) {
	cfg := *c.cfg.Load()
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

	if itemType != "movie" {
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
	cfg := *c.cfg.Load()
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
	cfg := *c.cfg.Load()
	if !cfg.EnableSeries {
		return nil, nil
	}
	id := resolveProviderID(req.SeriesProviderID, req.ProviderIDs)
	if id == "" || req.SeasonNumber <= 0 {
		return nil, nil
	}

	entries, err := c.api.LeagueSeasons(ctx, id)
	if err != nil {
		return nil, err
	}
	// The free key lists only the five oldest seasons. For any other season,
	// follow the format of those listed: "2024" or "2024-2025".
	seasonLabel := strconv.Itoa(req.SeasonNumber)
	for _, entry := range entries {
		num, ok := parseSeasonNumber(entry.StrSeason)
		if !ok {
			continue
		}
		if num == req.SeasonNumber {
			seasonLabel = strings.TrimSpace(entry.StrSeason)
			break
		}
		seasonLabel = strconv.Itoa(req.SeasonNumber)
		if strings.Contains(entry.StrSeason, "-") {
			seasonLabel += "-" + strconv.Itoa(req.SeasonNumber+1)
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
		return c.leagueByID(ctx, id)
	}

	query := strings.TrimSpace(req.Query)
	if query == "" || isAuxiliaryEvent(query) {
		return nil, nil
	}
	leagues, err := c.api.AllLeagues(ctx)
	if err != nil {
		return nil, err
	}
	matches := rankLeagueMatches(query, leagues, maxSearchResults)
	if len(matches) == 0 {
		// The free key lists only ten football leagues, but looks up any by ID.
		if id := knownLeagues[normalizeText(query).text]; id != "" {
			return c.leagueByID(ctx, id)
		}
	}
	out := make([]SearchResult, 0, len(matches))
	for _, m := range matches {
		if res, ok := leagueSummaryToSearchResult(m); ok {
			out = append(out, res)
		}
	}
	return out, nil
}

func (c *Client) leagueByID(ctx context.Context, id string) ([]SearchResult, error) {
	league, err := c.api.LookupLeague(ctx, id)
	if err != nil || league == nil {
		return nil, err
	}
	res, ok := leagueToSearchResult(*league)
	if !ok {
		return nil, nil
	}
	return []SearchResult{res}, nil
}

func (c *Client) getSeriesMetadata(ctx context.Context, leagueID string) (*Result, error) {
	league, err := c.api.LookupLeague(ctx, leagueID)
	if err != nil {
		return nil, err
	}
	if league == nil {
		return nil, nil
	}
	entries, err := c.api.LeagueSeasons(ctx, leagueID)
	if err != nil {
		return nil, err
	}
	return leagueToMetadataResult(*league, len(seasonsToResults(leagueID, entries))), nil
}

// searchMovieEvents combines season-list caching and bounded searchevents.php
// queries to resolve an event with minimal upstream requests.
func (c *Client) searchMovieEvents(ctx context.Context, title eventTitle, year int, cfg Config, minScore float64) ([]scoredEvent, error) {
	leagueID := inferKnownLeagueID(title)
	seasonStr := ""
	if year >= 1900 && year <= 2099 {
		seasonStr = strconv.Itoa(year)
	}

	var collected []*matchEvent
	var ranked []scoredEvent
	// addStrong ranks events along with those collected before and reports
	// whether a high-confidence match is in hand.
	addStrong := func(events []*matchEvent) bool {
		collected = append(collected, events...)
		ranked = rankEventMatches(title, year, collected, minScore)
		return len(ranked) > 0 && ranked[0].score >= earlyStopScore
	}

	// 1. For known leagues (UFC, Boxing) with a year, check/fetch eventsseason.php
	// first. With a Patreon key this caches the entire year in 1 call; even on the
	// free key ("123"), 1 call caches up to 15 events (covering 100% of earlier UFC
	// years).
	if leagueID != "" && seasonStr != "" {
		events, err := c.api.EventsSeason(ctx, leagueID, seasonStr)
		if err != nil {
			return nil, err
		}
		if addStrong(events) {
			return ranked, nil
		}
	}

	// 2. Fall through to searchevents.php (covers events beyond the free tier's
	// 15-event season cap as well as all other sports/leagues), stopping as soon
	// as a high-confidence match is found.
	queries := buildSearchQueries(title, seasonStr)
	limit := maxSearchAttempts
	if card := title.writtenCard(); cfg.IsFreeKey() && card != (numberedCard{}) && !card.isFractional() {
		limit = 2
	}
	for _, q := range queries[:min(limit, len(queries))] {
		events, err := c.api.SearchEvents(ctx, q.Query, q.Season)
		if err != nil {
			// If we already found a usable candidate before hitting a transient
			// limit on a secondary fallback query, return what we have.
			if len(ranked) > 0 {
				return ranked, nil
			}
			return nil, err
		}
		if addStrong(events) {
			break
		}
	}
	return ranked, nil
}

// externalIDKeys returns cache keys for the lookup IDs that Silo may send in
// place of an event ID.
func externalIDKeys(ids map[string]string) []string {
	var keys []string
	for _, source := range []string{"tmdb", "imdb"} {
		if id := strings.ToLower(strings.TrimSpace(ids[source])); id != "" {
			keys = append(keys, source+":"+id)
		}
	}
	return keys
}

func (c *Client) recordExternalEventIDs(ids map[string]string, eventID string) {
	if eventID = strings.TrimSpace(eventID); !isDigitsOnly(eventID) {
		return
	}
	for _, key := range externalIDKeys(ids) {
		c.externalToEvent.Set(key, eventID)
	}
}

func (c *Client) resolveExternalEventID(ids map[string]string) string {
	for _, key := range externalIDKeys(ids) {
		if eventID, ok := c.externalToEvent.Get(key); ok {
			return eventID
		}
	}
	return ""
}

func resolveProviderID(direct string, ids map[string]string) string {
	raw := strings.TrimSpace(direct)
	if raw == "" {
		raw = strings.TrimSpace(ids[CapabilityID])
	}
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
