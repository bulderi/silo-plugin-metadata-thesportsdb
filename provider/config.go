package provider

import "strings"

const (
	// FreeAPIKey is TheSportsDB's public v1 test/free API key.
	FreeAPIKey = "123"
)

// Config controls how the TheSportsDB provider queries the API and shapes
// metadata and artwork for Silo.
type Config struct {
	// APIKey is an optional personal or Patreon TheSportsDB API v1 key.
	// Empty defaults to FreeAPIKey ("123").
	APIKey string

	// IncludeResults appends strResult (match outcomes) to event overviews.
	// Off by default so viewers are not spoiled before watching an event.
	IncludeResults bool

	// UseLeagueBadgeAsLogo supplies strLeagueBadge as the movie logo when
	// an event has no dedicated wordmark logo.
	UseLeagueBadgeAsLogo bool

	// UseThumbAsBackdropFallback falls back to the 16:9 strThumb image as
	// movie backdrop when strFanart is absent.
	UseThumbAsBackdropFallback bool

	// MatchByFilePath enables resolving already-matched TMDB/IMDb movies
	// from their file/folder path when the plugin runs below TMDB.
	MatchByFilePath bool

	// EnableSeries enables optional league-as-series mode (Search,
	// GetMetadata, GetSeasons, GetEpisodes, GetImages for item_type="series").
	EnableSeries bool
}

// DefaultConfig returns the zero-setup configuration.
func DefaultConfig() Config {
	return Config{
		IncludeResults:             false,
		UseLeagueBadgeAsLogo:       true,
		UseThumbAsBackdropFallback: true,
		MatchByFilePath:            true,
		EnableSeries:               true,
	}
}

// Normalize trims user-supplied values.
func (c Config) Normalize() Config {
	c.APIKey = strings.TrimSpace(c.APIKey)
	return c
}

// EffectiveAPIKey returns the configured API key, or FreeAPIKey when blank.
func (c Config) EffectiveAPIKey() string {
	if k := strings.TrimSpace(c.APIKey); k != "" {
		return k
	}
	return FreeAPIKey
}

// IsFreeKey reports whether the provider is operating on TheSportsDB's public
// free key ("123"), which has stricter rate limits and truncated season lists.
func (c Config) IsFreeKey() bool {
	return c.EffectiveAPIKey() == FreeAPIKey
}
