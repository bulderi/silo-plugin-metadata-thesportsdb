package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	publicmanifest "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
	"golang.org/x/time/rate"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/bulderi/silo-plugin-metadata-thesportsdb/provider"
)

func mustStruct(t *testing.T, value map[string]any) *structpb.Struct {
	t.Helper()
	result, err := structpb.NewStruct(value)
	if err != nil {
		t.Fatalf("structpb.NewStruct() error = %v", err)
	}
	return result
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *metadataServer {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	api := provider.NewAPIClient(
		provider.WithBaseURL(srv.URL),
		provider.WithHTTPClient(srv.Client()),
		provider.WithRateLimit(rate.Inf, 100),
		provider.WithMaxInlineWait(0),
	)
	return &metadataServer{client: provider.NewClient(api, provider.DefaultConfig())}
}

func TestManifestContract(t *testing.T) {
	t.Parallel()

	manifest, err := publicmanifest.LoadWithChecksum(manifestJSON, version)
	if err != nil {
		t.Fatalf("LoadWithChecksum() error = %v", err)
	}
	if got, want := manifest.GetPluginId(), "bulderi.thesportsdb"; got != want {
		t.Fatalf("plugin_id = %q, want %q", got, want)
	}
	if got := manifest.GetChecksum(); got == "" || got == "__CHECKSUM__" {
		t.Fatalf("checksum = %q, want running binary sha256", got)
	}

	capabilities := manifest.GetCapabilities()
	if len(capabilities) != 1 {
		t.Fatalf("capabilities count = %d, want 1", len(capabilities))
	}
	cap := capabilities[0]
	if got, want := cap.GetType(), "metadata_provider.v1"; got != want {
		t.Fatalf("capability type = %q, want %q", got, want)
	}
	if got, want := cap.GetId(), "thesportsdb"; got != want {
		t.Fatalf("capability id = %q, want %q", got, want)
	}

	meta := cap.GetMetadata().AsMap()
	if got, want := meta["default_enabled"], false; got != want {
		t.Fatalf("default_enabled = %v, want %v", got, want)
	}
	wantPriority := map[string]any{
		"movie":   float64(50),
		"series":  float64(50),
		"season":  float64(50),
		"episode": float64(50),
	}
	if !reflect.DeepEqual(meta["default_priority"], wantPriority) {
		t.Fatalf("default_priority = %v, want %v", meta["default_priority"], wantPriority)
	}
	if want := []any{"tmdb", "imdb"}; !reflect.DeepEqual(meta["lookup_provider_ids"], want) {
		t.Fatalf("lookup_provider_ids = %v, want %v", meta["lookup_provider_ids"], want)
	}
	if got, want := meta["lookup_images"], true; got != want {
		t.Fatalf("lookup_images = %v, want %v", got, want)
	}

	schemas := manifest.GetGlobalConfigSchema()
	if len(schemas) != 2 {
		t.Fatalf("global_config_schema count = %d, want 2", len(schemas))
	}
	if schemas[0].GetKey() != "api" || schemas[0].GetRequired() {
		t.Fatalf("schema[0] = (%q, required=%v), want (api, false)", schemas[0].GetKey(), schemas[0].GetRequired())
	}
	if schemas[1].GetKey() != "options" || schemas[1].GetRequired() {
		t.Fatalf("schema[1] = (%q, required=%v), want (options, false)", schemas[1].GetKey(), schemas[1].GetRequired())
	}
}

func TestManifestPresentation(t *testing.T) {
	t.Parallel()

	manifest, err := publicmanifest.Load(manifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := publicmanifest.ValidateCatalogPresentation(manifest, "https://github.com/bulderi/silo-plugin-metadata-thesportsdb"); err != nil {
		t.Fatalf("ValidateCatalogPresentation() error = %v", err)
	}
	pres := manifest.GetPresentation()
	if got, want := pres.GetPublisherName(), "bulderi"; got != want {
		t.Errorf("publisher_name = %q, want %q", got, want)
	}
	if got, want := pres.GetLicenseSpdx(), "AGPL-3.0-only"; got != want {
		t.Errorf("license_spdx = %q, want %q", got, want)
	}
}

func TestRPCMovieAndSeriesEndToEnd(t *testing.T) {
	t.Parallel()

	ms := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/searchevents.php"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"event": []map[string]any{{
					"idEvent":          "100300",
					"strEvent":         "UFC 300 Alpha vs Beta",
					"strSport":         "Fighting",
					"idLeague":         "4443",
					"strLeague":        "UFC",
					"strLeagueBadge":   "https://r2.thesportsdb.com/images/media/league/badge/ufc.png",
					"strSeason":        "2024",
					"strDescriptionEN": "Spoiler-free event overview.",
					"strResult":        "Alpha won by KO.",
					"dateEvent":        "2024-04-13",
					"strVenue":         "T-Mobile Arena",
					"strCity":          "Las Vegas",
					"strCountry":       "United States",
					"strPoster":        "https://r2.thesportsdb.com/images/media/event/poster/ufc300.jpg",
					"strFanart":        "https://r2.thesportsdb.com/images/media/event/fanart/ufc300.jpg",
					"strThumb":         "https://r2.thesportsdb.com/images/media/event/thumb/ufc300.jpg",
				}},
			})
		case strings.HasSuffix(r.URL.Path, "/lookupleague.php"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"leagues": []map[string]any{{
					"idLeague":         "4443",
					"strLeague":        "UFC",
					"strSport":         "Fighting",
					"intFormedYear":    "1993",
					"strDescriptionEN": "Mixed martial arts promotion.",
					"strPoster":        "https://r2.thesportsdb.com/images/media/league/poster/ufc.jpg",
					"strLogo":          "https://r2.thesportsdb.com/images/media/league/logo/ufc.png",
				}},
			})
		case strings.HasSuffix(r.URL.Path, "/search_all_seasons.php"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"seasons": []map[string]any{{"strSeason": "2024"}},
			})
		case strings.HasSuffix(r.URL.Path, "/eventsseason.php"), strings.HasSuffix(r.URL.Path, "/lookupevent.php"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"events": []map[string]any{{
					"idEvent":          "100300",
					"strEvent":         "UFC 300 Alpha vs Beta",
					"strSport":         "Fighting",
					"idLeague":         "4443",
					"strLeague":        "UFC",
					"strLeagueBadge":   "https://r2.thesportsdb.com/images/media/league/badge/ufc.png",
					"strSeason":        "2024",
					"dateEvent":        "2024-04-13",
					"strDescriptionEN": "Spoiler-free event overview.",
					"strVenue":         "T-Mobile Arena",
					"strCity":          "Las Vegas",
					"strCountry":       "United States",
					"strPoster":        "https://r2.thesportsdb.com/images/media/event/poster/ufc300.jpg",
					"strFanart":        "https://r2.thesportsdb.com/images/media/event/fanart/ufc300.jpg",
					"strThumb":         "https://r2.thesportsdb.com/images/media/event/thumb/ufc300.jpg",
				}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	})

	ctx := context.Background()

	// Movie Search -> GetMetadata -> GetImages
	searchResp, err := ms.Search(ctx, &pluginv1.SearchMetadataRequest{
		Query:    "UFC 300: Alpha vs. Beta",
		ItemType: "movie",
		Year:     2024,
	})
	if err != nil || len(searchResp.GetResults()) != 1 {
		t.Fatalf("Search() = (%+v, %v)", searchResp, err)
	}
	if searchResp.GetResults()[0].GetProviderId() != "100300" {
		t.Fatalf("search provider_id = %q, want 100300", searchResp.GetResults()[0].GetProviderId())
	}

	metaResp, err := ms.GetMetadata(ctx, &pluginv1.GetMetadataRequest{
		ProviderId: "100300",
		ItemType:   "movie",
	})
	if err != nil || metaResp.GetItem() == nil {
		t.Fatalf("GetMetadata(movie) = (%+v, %v)", metaResp, err)
	}
	item := metaResp.GetItem()
	if item.GetOverview() != "Spoiler-free event overview." {
		t.Fatalf("Overview = %q", item.GetOverview())
	}
	if item.GetPosterPath() == "" || item.GetBackdropPath() == "" || item.GetLogoPath() == "" {
		t.Fatalf("missing movie artwork: poster=%q backdrop=%q logo=%q", item.GetPosterPath(), item.GetBackdropPath(), item.GetLogoPath())
	}

	imgResp, err := ms.GetImages(ctx, &pluginv1.GetImagesRequest{
		ProviderId: "100300",
		ItemType:   "movie",
	})
	if err != nil || len(imgResp.GetImages()) == 0 {
		t.Fatalf("GetImages(movie) = (%+v, %v)", imgResp, err)
	}
	if imgResp.GetImages()[0].GetMetadata().AsMap()["rating"] != float64(10) {
		t.Fatalf("expected rating metadata on primary poster: %+v", imgResp.GetImages()[0].GetMetadata().AsMap())
	}

	// Series GetMetadata + GetSeasons + GetEpisodes
	seriesMeta, err := ms.GetMetadata(ctx, &pluginv1.GetMetadataRequest{
		ProviderId: "4443",
		ItemType:   "series",
	})
	if err != nil || seriesMeta.GetItem() == nil {
		t.Fatalf("GetMetadata(series) = (%+v, %v)", seriesMeta, err)
	}
	if got := seriesMeta.GetItem().GetMetadata().AsMap()["episode_labels"]; got != "air_date" {
		t.Fatalf("series episode_labels = %v, want air_date", got)
	}

	seasonsResp, err := ms.GetSeasons(ctx, &pluginv1.GetSeasonsRequest{SeriesProviderId: "4443"})
	if err != nil || len(seasonsResp.GetSeasons()) != 1 || seasonsResp.GetSeasons()[0].GetSeasonNumber() != 2024 {
		t.Fatalf("GetSeasons() = (%+v, %v)", seasonsResp, err)
	}

	episodesResp, err := ms.GetEpisodes(ctx, &pluginv1.GetEpisodesRequest{SeriesProviderId: "4443", SeasonNumber: 2024})
	if err != nil || len(episodesResp.GetEpisodes()) != 1 || episodesResp.GetEpisodes()[0].GetAirDate() != "2024-04-13" {
		t.Fatalf("GetEpisodes() = (%+v, %v)", episodesResp, err)
	}

	// An empty answer would tell Silo the person is unknown rather than that
	// this provider has no people.
	if _, err := ms.GetPersonDetail(ctx, &pluginv1.GetPersonDetailRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("GetPersonDetail() err = %v, want Unimplemented", err)
	}

	single, err := ms.ResolveImageURL(ctx, &pluginv1.ResolveImageURLRequest{Path: "https://r2.thesportsdb.com/a.jpg"})
	if err != nil || single.GetUrl() != "https://r2.thesportsdb.com/a.jpg" {
		t.Fatalf("ResolveImageURL(https) = (%q, %v)", single.GetUrl(), err)
	}
	singleBad, err := ms.ResolveImageURL(ctx, &pluginv1.ResolveImageURLRequest{Path: "file:///etc/passwd"})
	if err != nil || singleBad.GetUrl() != "" {
		t.Fatalf("ResolveImageURL(file) = (%q, %v), want empty", singleBad.GetUrl(), err)
	}
	singleForeign, err := ms.ResolveImageURL(ctx, &pluginv1.ResolveImageURLRequest{Path: "https://evil.example/a.jpg"})
	if err != nil || singleForeign.GetUrl() != "" {
		t.Fatalf("ResolveImageURL(foreign https) = (%q, %v), want empty", singleForeign.GetUrl(), err)
	}
	batch, err := ms.ResolveImageURLs(ctx, &pluginv1.ResolveImageURLsRequest{
		Paths: []string{"https://r2.thesportsdb.com/a.jpg", "https://evil.example/c.jpg", "http://insecure.example/b.jpg"},
	})
	if err != nil || !reflect.DeepEqual(batch.GetUrls(), map[string]string{"https://r2.thesportsdb.com/a.jpg": "https://r2.thesportsdb.com/a.jpg"}) {
		t.Fatalf("ResolveImageURLs() = (%v, %v)", batch.GetUrls(), err)
	}
}

func TestGRPCStatusMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		status   int
		body     string
		wantCode codes.Code
	}{
		{"429 -> ResourceExhausted", http.StatusTooManyRequests, `{}`, codes.ResourceExhausted},
		{"401 -> Unauthenticated", http.StatusUnauthorized, `{}`, codes.Unauthenticated},
		{"503 -> Unavailable", http.StatusServiceUnavailable, `down`, codes.Unavailable},
		{"bad json -> Internal", http.StatusOK, `<html>bad</html>`, codes.Internal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ms := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := ms.GetMetadata(context.Background(), &pluginv1.GetMetadataRequest{
				ProviderId: "100300",
				ItemType:   "movie",
			})
			if got := status.Code(err); got != tt.wantCode {
				t.Fatalf("GetMetadata() status = %v (%v), want %v", got, err, tt.wantCode)
			}
		})
	}

	if got := status.Code(lookupStatus(context.DeadlineExceeded)); got != codes.DeadlineExceeded {
		t.Fatalf("lookupStatus(DeadlineExceeded) = %v, want DeadlineExceeded", got)
	}
	if got := status.Code(lookupStatus(context.Canceled)); got != codes.Canceled {
		t.Fatalf("lookupStatus(Canceled) = %v, want Canceled", got)
	}
}

func TestConfigFromEntries(t *testing.T) {
	t.Parallel()

	def := configFromEntries(nil)
	if def != provider.DefaultConfig() {
		t.Fatalf("default config = %+v, want %+v", def, provider.DefaultConfig())
	}

	entries := []*pluginv1.ConfigEntry{
		nil,
		{Key: "unknown", Value: mustStruct(t, map[string]any{"api_key": "ignored"})},
		{Key: "api", Value: mustStruct(t, map[string]any{"api_key": "  my-key  "})},
		{
			Key: "options",
			Value: mustStruct(t, map[string]any{
				"include_results":                true,
				"use_league_badge_as_logo":       false,
				"use_thumb_as_backdrop_fallback": false,
				"match_by_filepath":              false,
				"enable_series":                  false,
			}),
		},
	}
	got := configFromEntries(entries)
	want := provider.Config{
		APIKey:                     "my-key",
		IncludeResults:             true,
		UseLeagueBadgeAsLogo:       false,
		UseThumbAsBackdropFallback: false,
		MatchByFilePath:            false,
		EnableSeries:               false,
	}
	if got != want {
		t.Fatalf("configFromEntries() = %+v, want %+v", got, want)
	}
}
