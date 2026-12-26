package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/time/rate"
)

type fakeSportsDB struct {
	server *httptest.Server
	hits   atomic.Int32
	events map[string]Event
	season map[string][]Event
	league map[string]League
	all    []LeagueSummary
	seas   map[string][]SeasonEntry
}

func newFakeSportsDB(t *testing.T) *fakeSportsDB {
	t.Helper()

	f := &fakeSportsDB{
		events: map[string]Event{
			"100300": {
				IDEvent:           "100300",
				StrEvent:          "UFC 300 Alpha vs Beta",
				StrEventAlternate: "UFC 300",
				StrSport:          "Fighting",
				StrLeague:         "UFC",
				StrLeagueBadge:    "https://r2.thesportsdb.com/images/media/league/badge/ufc.png",
				StrSeason:         "2024",
				StrDescriptionEN:  "Headline championship bout in Las Vegas.",
				StrResult:         "Alpha defeated Beta via unanimous decision.",
				DateEvent:         "2024-04-13",
				DateEventLocal:    "2024-04-13",
				StrTimestamp:      "2024-04-13T22:00:00",
				StrVenue:          "T-Mobile Arena",
				StrCity:           "Las Vegas, Nevada",
				StrCountry:        "United States",
				StrPoster:         "http://r2.thesportsdb.com/images/media/event/poster/ufc300.jpg",
				StrSquare:         "https://r2.thesportsdb.com/images/media/event/square/ufc300.jpg",
				StrFanart:         "https://r2.thesportsdb.com/images/media/event/fanart/ufc300.jpg",
				StrBanner:         "https://r2.thesportsdb.com/images/media/event/banner/ufc300.jpg",
				StrThumb:          "https://r2.thesportsdb.com/images/media/event/thumb/ufc300.jpg",
				StrVideo:          "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			},
			"100401": {
				IDEvent:          "100401",
				StrEvent:         "Alex Rivera vs Sam Carter",
				StrSport:         "Fighting",
				StrLeague:        "Boxing",
				StrLeagueBadge:   "https://r2.thesportsdb.com/images/media/league/badge/boxing.png",
				StrSeason:        "2024",
				StrDescriptionEN: "Undisputed heavyweight title clash.",
				StrResult:        "Carter won by split decision.",
				DateEvent:        "2024-05-18",
				DateEventLocal:   "2024-05-18",
				StrVenue:         "Kingdom Arena",
				StrCity:          "Riyadh",
				StrCountry:       "Saudi Arabia",
				StrPoster:        "https://r2.thesportsdb.com/images/media/event/poster/boxing1.jpg",
				StrThumb:         "https://r2.thesportsdb.com/images/media/event/thumb/boxing1.jpg",
				StrVideo:         "https://youtu.be/abcDEF12345",
			},
			"100500": {
				IDEvent:          "100500",
				StrEvent:         "UFC 310 Vega vs Novak",
				StrSport:         "Fighting",
				StrLeague:        "UFC",
				StrLeagueBadge:   "https://r2.thesportsdb.com/images/media/league/badge/ufc.png",
				StrSeason:        "2025",
				StrDescriptionEN: "Main event showdown.",
				DateEvent:        "2025-11-15",
				DateEventLocal:   "2025-11-15",
				StrTimestamp:     "2025-11-15T22:00:00",
				StrPoster:        "https://r2.thesportsdb.com/images/media/event/poster/ufc310.jpg",
			},
		},
		league: map[string]League{
			"4443": {
				IDLeague:           "4443",
				StrSport:           "Fighting",
				StrLeague:          "UFC",
				StrLeagueAlternate: "Ultimate Fighting Championship",
				IntFormedYear:      "1993",
				DateFirstEvent:     "1993-11-12",
				StrCountry:         "Worldwide",
				StrDescriptionEN:   "Premier mixed martial arts promotion.",
				StrPoster:          "https://r2.thesportsdb.com/images/media/league/poster/ufc.jpg",
				StrFanart1:         "https://r2.thesportsdb.com/images/media/league/fanart/ufc1.jpg",
				StrFanart2:         "https://r2.thesportsdb.com/images/media/league/fanart/ufc2.jpg",
				StrLogo:            "https://r2.thesportsdb.com/images/media/league/logo/ufc.png",
				StrBadge:           "https://r2.thesportsdb.com/images/media/league/badge/ufc.png",
				StrBanner:          "https://r2.thesportsdb.com/images/media/league/banner/ufc.jpg",
			},
		},
		all: []LeagueSummary{
			{IDLeague: "4443", StrLeague: "UFC", StrLeagueAlternate: "Ultimate Fighting Championship"},
			{IDLeague: "4445", StrLeague: "Boxing", StrLeagueAlternate: "Pro Boxing"},
		},
		seas: map[string][]SeasonEntry{
			"4443": {
				{StrSeason: "2024"},
				{StrSeason: "2025"},
				{StrSeason: "not-a-year"},
			},
		},
	}
	f.season = map[string][]Event{
		"4443:2024": {f.events["100300"]},
		"4443:2025": {f.events["100500"]},
		"4445:2024": {f.events["100401"]},
	}

	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		endpoint := parts[len(parts)-1]

		switch endpoint {
		case "searchevents.php":
			q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("e")))
			s := strings.TrimSpace(r.URL.Query().Get("s"))
			var matches []Event
			for _, ev := range f.events {
				if s != "" && ev.StrSeason != s {
					continue
				}
				if strings.HasPrefix(strings.ToLower(ev.StrEvent), q) || strings.Contains(strings.ToLower(ev.StrEvent), q) {
					matches = append(matches, ev)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"event": matches})

		case "lookupevent.php":
			id := r.URL.Query().Get("id")
			if ev, ok := f.events[id]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"events": []Event{ev}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"events": nil})
			}

		case "eventsseason.php":
			key := r.URL.Query().Get("id") + ":" + r.URL.Query().Get("s")
			// The real endpoint omits these fields.
			rows := slices.Clone(f.season[key])
			for i := range rows {
				rows[i].StrDescriptionEN, rows[i].StrCity, rows[i].StrResult = "", "", ""
				rows[i].StrFanart, rows[i].StrSquare, rows[i].StrBanner = "", "", ""
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"events": rows})

		case "lookupleague.php":
			id := r.URL.Query().Get("id")
			if l, ok := f.league[id]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"leagues": []League{l}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"leagues": nil})
			}

		case "search_all_seasons.php":
			id := r.URL.Query().Get("id")
			_ = json.NewEncoder(w).Encode(map[string]any{"seasons": f.seas[id]})

		case "all_leagues.php":
			_ = json.NewEncoder(w).Encode(map[string]any{"leagues": f.all})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeSportsDB) client(cfg Config) *Client {
	api := NewAPIClient(
		WithBaseURL(f.server.URL),
		WithHTTPClient(f.server.Client()),
		WithRateLimit(rate.Inf, 100),
	)
	return NewClient(api, cfg)
}

func TestMoviePipelineSearchGetMetadataAndImagesUsesTwoHTTPRequests(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	client := fake.client(DefaultConfig())
	ctx := context.Background()

	// 1. Search resolves UFC 300 from the season list in 1 call.
	results, err := client.Search(ctx, SearchRequest{
		Query:    "UFC 300: Alpha vs. Beta",
		ItemType: "movie",
		Year:     2024,
	})
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	if len(results) != 1 || results[0].ProviderID != "100300" {
		t.Fatalf("Search() = %+v, want event 100300", results)
	}
	if results[0].ImageURL != "https://r2.thesportsdb.com/images/media/event/poster/ufc300.jpg" {
		t.Fatalf("expected http->https upgrade on poster, got %q", results[0].ImageURL)
	}

	// 2. GetMetadata looks up the full event (1 call) and stays spoiler-free.
	meta, err := client.GetMetadata(ctx, MetadataRequest{
		ProviderID: "100300",
		ItemType:   "movie",
	})
	if err != nil {
		t.Fatalf("GetMetadata() error = %v", err)
	}
	if meta == nil {
		t.Fatal("GetMetadata() returned nil")
	}
	if meta.Overview != "Headline championship bout in Las Vegas." {
		t.Fatalf("Overview = %q, want spoiler-free description", meta.Overview)
	}
	if strings.Contains(meta.Overview, "unanimous decision") {
		t.Fatalf("Overview leaked spoiler strResult: %q", meta.Overview)
	}
	if meta.Tagline != "T-Mobile Arena · Las Vegas, Nevada, United States" {
		t.Fatalf("Tagline = %q", meta.Tagline)
	}
	if meta.ReleaseDate != "2024-04-13" || meta.Year != 2024 {
		t.Fatalf("date/year = (%q, %d)", meta.ReleaseDate, meta.Year)
	}
	if want := []string{"Sports", "Fighting"}; !reflect.DeepEqual(meta.Genres, want) {
		t.Fatalf("Genres = %v, want %v", meta.Genres, want)
	}
	if want := []string{"UFC"}; !reflect.DeepEqual(meta.Studios, want) {
		t.Fatalf("Studios = %v, want %v", meta.Studios, want)
	}
	if want := []string{"US"}; !reflect.DeepEqual(meta.Countries, want) {
		t.Fatalf("Countries = %v, want %v", meta.Countries, want)
	}
	if meta.BackdropURL != "https://r2.thesportsdb.com/images/media/event/fanart/ufc300.jpg" {
		t.Fatalf("BackdropURL = %q", meta.BackdropURL)
	}
	if meta.LogoURL != "https://r2.thesportsdb.com/images/media/league/badge/ufc.png" {
		t.Fatalf("LogoURL = %q", meta.LogoURL)
	}
	if len(meta.Videos) != 1 || meta.Videos[0].Site != "youtube" || meta.Videos[0].SiteKey != "dQw4w9WgXcQ" {
		t.Fatalf("Videos = %+v", meta.Videos)
	}

	// 3. GetImages reuses that lookup.
	images, err := client.GetImages(ctx, ImageRequest{
		ProviderID: "100300",
		ItemType:   "movie",
	})
	if err != nil {
		t.Fatalf("GetImages() error = %v", err)
	}
	if len(images) != 7 {
		t.Fatalf("GetImages() count = %d, want 7 (poster, fanart backdrop, thumb backdrop, logo, banner, thumb, square thumb)", len(images))
	}
	if got := fake.hits.Load(); got != 2 {
		t.Fatalf("total HTTP calls for Search+GetMetadata+GetImages = %d, want 2", got)
	}
}

func TestMovieBelowTMDBMatchesByFilePathAndAttachesProviderID(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	client := fake.client(DefaultConfig())
	ctx := context.Background()

	// Empty Search query when TMDB ID is trusted must make 0 HTTP calls.
	emptyRes, err := client.Search(ctx, SearchRequest{
		Query:       "",
		ItemType:    "movie",
		ProviderIDs: map[string]string{"tmdb": "999999"},
	})
	if err != nil || len(emptyRes) != 0 || fake.hits.Load() != 0 {
		t.Fatalf("empty search = (%+v, %v, hits=%d), want no calls", emptyRes, err, fake.hits.Load())
	}

	// GetMetadata with only TMDB ID + FilePath resolves event 100401 (reversed billing!)
	// and falls back to strThumb for backdrop when strFanart is absent.
	meta, err := client.GetMetadata(ctx, MetadataRequest{
		ProviderIDs: map[string]string{"tmdb": "999999"},
		ItemType:    "movie",
		FilePath:    "/media/sports/Sam Carter vs. Alex Rivera (2024) [imdb-tt9999999]/Sam.Carter.vs.Alex.Rivera.2024.1080p.WEB-DL.mkv",
	})
	if err != nil {
		t.Fatalf("GetMetadata(FilePath) error = %v", err)
	}
	if meta == nil {
		t.Fatal("GetMetadata(FilePath) returned nil, want matched boxing event")
	}
	if meta.ProviderID != "100401" {
		t.Fatalf("ProviderID = %q, want 100401", meta.ProviderID)
	}
	if meta.BackdropURL != "https://r2.thesportsdb.com/images/media/event/thumb/boxing1.jpg" {
		t.Fatalf("BackdropURL = %q, want strThumb fallback", meta.BackdropURL)
	}
	if len(meta.Videos) != 1 || meta.Videos[0].SiteKey != "abcDEF12345" {
		t.Fatalf("Videos = %+v, want youtu.be video", meta.Videos)
	}

	// Image picker calls GetImages with only TMDB/IMDb IDs (no FilePath, no
	// thesportsdb ID) and must resolve the cached external->event mapping with
	// zero extra HTTP calls.
	hitsBeforePicker := fake.hits.Load()
	pickerImgs, err := client.GetImages(ctx, ImageRequest{
		ProviderIDs: map[string]string{"tmdb": "999999"},
		ItemType:    "movie",
	})
	if err != nil {
		t.Fatalf("GetImages(tmdb lookup) error = %v", err)
	}
	if len(pickerImgs) != 4 {
		t.Fatalf("GetImages(tmdb lookup) count = %d, want 4 (poster, thumb backdrop, logo, thumb)", len(pickerImgs))
	}
	if fake.hits.Load() != hitsBeforePicker {
		t.Fatalf("GetImages(tmdb lookup) made extra HTTP calls: delta=%d", fake.hits.Load()-hitsBeforePicker)
	}
	// Unknown TMDB ID returns empty with zero HTTP calls.
	unknownImgs, err := client.GetImages(ctx, ImageRequest{
		ProviderIDs: map[string]string{"tmdb": "111111"},
		ItemType:    "movie",
	})
	if err != nil || len(unknownImgs) != 0 || fake.hits.Load() != hitsBeforePicker {
		t.Fatalf("GetImages(unknown tmdb) = (%+v, %v, delta=%d), want empty/0", unknownImgs, err, fake.hits.Load()-hitsBeforePicker)
	}

	// Turning MatchByFilePath off makes 0 HTTP calls.
	hitsBefore := fake.hits.Load()
	cfg := DefaultConfig()
	cfg.MatchByFilePath = false
	client.SetConfig(cfg)
	none, err := client.GetMetadata(ctx, MetadataRequest{
		ProviderIDs: map[string]string{"tmdb": "999999"},
		ItemType:    "movie",
		FilePath:    "/media/sports/UFC 300 - Alpha vs. Beta (2024)/UFC.300.mkv",
	})
	if err != nil || none != nil || fake.hits.Load() != hitsBefore {
		t.Fatalf("disabled MatchByFilePath = (%+v, %v, delta=%d), want nil/0", none, err, fake.hits.Load()-hitsBefore)
	}
}

func TestConfigOptionsSpoilersArtworkAndCustomKeySeasonCache(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	cfg := DefaultConfig()
	cfg.APIKey = "patreon-key"
	cfg.IncludeResults = true
	cfg.UseLeagueBadgeAsLogo = false
	cfg.UseThumbAsBackdropFallback = false
	client := fake.client(cfg)
	ctx := context.Background()

	// With custom API key, searching UFC 2025 uses eventsseason.php (1 call).
	res, err := client.Search(ctx, SearchRequest{
		Query:    "UFC 310: Vega vs. Novak",
		ItemType: "movie",
		Year:     2025,
	})
	if err != nil || len(res) != 1 || res[0].ProviderID != "100500" {
		t.Fatalf("Search(custom key) = (%+v, %v)", res, err)
	}
	if fake.hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1 (eventsseason.php)", fake.hits.Load())
	}

	// IncludeResults appends strResult; disabling badge/thumb fallback clears those fields.
	meta, err := client.GetMetadata(ctx, MetadataRequest{
		ProviderID: "100401",
		ItemType:   "movie",
	})
	if err != nil || meta == nil {
		t.Fatalf("GetMetadata(100401) = (%+v, %v)", meta, err)
	}
	if !strings.Contains(meta.Overview, "Results:\nCarter won by split decision.") {
		t.Fatalf("Overview = %q, want appended strResult", meta.Overview)
	}
	if meta.LogoURL != "" {
		t.Fatalf("LogoURL = %q, want empty when UseLeagueBadgeAsLogo=false", meta.LogoURL)
	}
	if meta.BackdropURL != "" {
		t.Fatalf("BackdropURL = %q, want empty when strFanart absent and fallback disabled", meta.BackdropURL)
	}
}

func TestSeriesModeLeaguesSeasonsEpisodesAndDisableToggle(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	client := fake.client(DefaultConfig())
	ctx := context.Background()

	results, err := client.Search(ctx, SearchRequest{
		Query:    "Ultimate Fighting Championship",
		ItemType: "series",
	})
	if err != nil || len(results) != 1 || results[0].ProviderID != "4443" {
		t.Fatalf("Search(series) = (%+v, %v), want UFC 4443", results, err)
	}

	meta, err := client.GetMetadata(ctx, MetadataRequest{
		ProviderID: "4443",
		ItemType:   "series",
	})
	if err != nil || meta == nil {
		t.Fatalf("GetMetadata(series) = (%+v, %v)", meta, err)
	}
	if meta.EpisodeLabels != "air_date" || meta.SeasonCount != 2 || meta.Year != 1993 {
		t.Fatalf("series metadata = %+v", meta)
	}
	if meta.LogoURL != "https://r2.thesportsdb.com/images/media/league/logo/ufc.png" {
		t.Fatalf("series LogoURL = %q, want strLogo", meta.LogoURL)
	}

	seasons, err := client.GetSeasons(ctx, SeasonsRequest{SeriesProviderID: "4443"})
	if err != nil || len(seasons) != 2 || seasons[0].SeasonNumber != 2024 || seasons[1].SeasonNumber != 2025 {
		t.Fatalf("GetSeasons() = (%+v, %v)", seasons, err)
	}

	episodes, err := client.GetEpisodes(ctx, EpisodesRequest{SeriesProviderID: "4443", SeasonNumber: 2024})
	if err != nil || len(episodes) != 1 || episodes[0].ProviderID != "100300" || episodes[0].EpisodeNumber != 1 || episodes[0].AirDate != "2024-04-13" {
		t.Fatalf("GetEpisodes() = (%+v, %v)", episodes, err)
	}

	imgs, err := client.GetImages(ctx, ImageRequest{ProviderID: "4443", ItemType: "series"})
	if err != nil || len(imgs) != 6 {
		t.Fatalf("GetImages(series) = (%d, %v), want 6", len(imgs), err)
	}

	// Disabling series mode suppresses all series calls cleanly.
	hitsBefore := fake.hits.Load()
	cfg := DefaultConfig()
	cfg.EnableSeries = false
	client.SetConfig(cfg)
	if sRes, err := client.Search(ctx, SearchRequest{Query: "UFC", ItemType: "series"}); err != nil || len(sRes) != 0 {
		t.Fatalf("disabled series Search = (%+v, %v)", sRes, err)
	}
	if sMeta, err := client.GetMetadata(ctx, MetadataRequest{ProviderID: "4443", ItemType: "series"}); err != nil || sMeta != nil {
		t.Fatalf("disabled series GetMetadata = (%+v, %v)", sMeta, err)
	}
	if fake.hits.Load() != hitsBefore {
		t.Fatalf("disabled series mode made HTTP calls")
	}
}

func TestSeriesGetMetadataPropagatesSeasonsError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/lookupleague.php") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"leagues":[{"idLeague":"4443","strLeague":"UFC","strSport":"Fighting"}]}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/eventsseason.php") {
			_, _ = w.Write([]byte(`{"events":null}`))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
	)
	client := NewClient(api, DefaultConfig())

	_, err := client.GetMetadata(context.Background(), MetadataRequest{
		ProviderID: "4443",
		ItemType:   "series",
	})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("GetMetadata(series) err = %v, want ErrUnavailable from LeagueSeasons", err)
	}
	if _, err := client.GetEpisodes(t.Context(), EpisodesRequest{SeriesProviderID: "4443", SeasonNumber: 2024}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("GetEpisodes() err = %v, want ErrUnavailable from LeagueSeasons", err)
	}
}

func TestSquareArtworkFallbackAndHostValidation(t *testing.T) {
	t.Parallel()

	ev := Event{
		IDEvent:   "100600",
		StrEvent:  "UFC 320 Alpha vs Beta",
		StrSquare: "https://r2.thesportsdb.com/images/media/event/square/ufc320.jpg",
		StrFanart: "https://untrusted.example/fanart.jpg",
		StrThumb:  "https://user:pass@r2.thesportsdb.com/thumb.jpg",
	}
	meta := eventToMetadataResult(ev, DefaultConfig())
	if meta == nil || meta.PosterURL != ev.StrSquare {
		t.Fatalf("PosterURL = %q, want StrSquare fallback %q", meta.PosterURL, ev.StrSquare)
	}
	if meta.BackdropURL != "" {
		t.Fatalf("BackdropURL = %q, want empty for non-TheSportsDB/userinfo URLs", meta.BackdropURL)
	}
	imgs := eventToImages(ev, DefaultConfig())
	if len(imgs) != 2 || imgs[0].Kind != "poster" || imgs[1].Kind != "thumb" {
		t.Fatalf("eventToImages() = %+v, want square poster fallback + square thumb only", imgs)
	}
}

func TestFreeKeyFallsThroughFromTruncatedSeasonToSearchEvents(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	// Simulate free-key truncation: 2025 season list lacks UFC 310, but
	// searchevents.php still finds it.
	fake.season["4443:2025"] = []Event{
		{IDEvent: "100499", StrEvent: "UFC Fight Night 250 Early Card", StrSeason: "2025", DateEvent: "2025-01-11"},
	}

	client := fake.client(DefaultConfig())
	res, err := client.Search(context.Background(), SearchRequest{
		Query:    "UFC 310: Vega vs. Novak",
		ItemType: "movie",
		Year:     2025,
	})
	if err != nil || len(res) != 1 || res[0].ProviderID != "100500" {
		t.Fatalf("Search(truncated season fallback) = (%+v, %v), want event 100500", res, err)
	}
	// 1 call to eventsseason.php + 1 call to searchevents.php.
	if got := fake.hits.Load(); got != 2 {
		t.Fatalf("hits = %d, want 2", got)
	}
}

func TestSearchSkipsAuxiliaryQueriesWithoutNetwork(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	client := fake.client(DefaultConfig())

	for _, q := range []string{"UFC 300 Prelims", "UFC 300 Weigh-In", "UFC 300 Countdown"} {
		res, err := client.Search(context.Background(), SearchRequest{
			Query:    q,
			ItemType: "movie",
			Year:     2024,
		})
		if err != nil || len(res) != 0 {
			t.Fatalf("Search(%q) = (%+v, %v), want empty/nil", q, res, err)
		}
	}
	if fake.hits.Load() != 0 {
		t.Fatalf("auxiliary searches made %d HTTP calls, want 0", fake.hits.Load())
	}
}

func TestFormatVenueTagline(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ venue, city, country, want string }{
		{"Example Arena", "Las Vegas, Nevada, ", "United States", "Example Arena · Las Vegas, Nevada, United States"},
		{"", "London, England", "England", "London, England"},
		{"Example Arena", "", "Worldwide", "Example Arena"},
		{"", ", ", "", ""},
	} {
		if got := formatVenueTagline(tt.venue, tt.city, tt.country); got != tt.want {
			t.Errorf("formatVenueTagline(%q, %q, %q) = %q, want %q", tt.venue, tt.city, tt.country, got, tt.want)
		}
	}
}

func TestNormalizeCountryCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{"United States", "US"},
		{"United States of America", "US"},
		{"UK", "GB"},
		{"uk", "GB"},
		{"us", "US"},
		{"Hungary", "HU"},
		{"Puerto Rico", "PR"},
		{"Worldwide", ""},
		{"International", ""},
		{"Unknownland", ""},
	}
	for _, tt := range tests {
		if got := normalizeCountryCode(tt.in); got != tt.want {
			t.Errorf("normalizeCountryCode(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSanitizeArtworkURLAndYouTubeNegativeCases(t *testing.T) {
	t.Parallel()

	artworkTests := []struct {
		in   string
		want string
	}{
		{"https://r2.thesportsdb.com/images/media/event/poster/a.jpg", "https://r2.thesportsdb.com/images/media/event/poster/a.jpg"},
		{"HTTP://R2.TheSportsDB.COM/images/a.jpg", "https://r2.thesportsdb.com/images/a.jpg"},
		{"https://thesportsdb.com/images/a.jpg", "https://thesportsdb.com/images/a.jpg"},
		{"https://.thesportsdb.com/images/a.jpg", ""},
		{"https://a..thesportsdb.com/images/a.jpg", ""},
		{"https://-bad.thesportsdb.com/images/a.jpg", ""},
		{"https://r2.thesportsdb.com.evil.example/a.jpg", ""},
		{"https://evilthesportsdb.com/a.jpg", ""},
		{"http://r2.thesportsdb.com:80/a.jpg", ""},
		{"https://r2.thesportsdb.com:8443/a.jpg", ""},
		{"https://r2.thesportsdb.com:/a.jpg", ""},
		{"https://user:pass@r2.thesportsdb.com/a.jpg", ""},
		{"https:r2.thesportsdb.com/a.jpg", ""},
		{"javascript:alert(1)", ""},
		{"file:///etc/passwd", ""},
	}
	for _, tt := range artworkTests {
		if got := SanitizeArtworkURL(tt.in); got != tt.want {
			t.Errorf("SanitizeArtworkURL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}

	ytTests := []struct {
		in     string
		wantID string
		wantOK bool
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "dQw4w9WgXcQ", true},
		{"http://youtu.be/abcDEF12345", "abcDEF12345", true},
		{"https://youtube.com/embed/abcDEF12345?si=1", "abcDEF12345", true},
		{"https://m.youtube.com/shorts/abcDEF12345/", "abcDEF12345", true},
		{"javascript://www.youtube.com/watch?v=dQw4w9WgXcQ", "", false},
		{"ftp://youtu.be/abcDEF12345", "", false},
		{"//youtu.be/abcDEF12345", "", false},
		{"https://user:pass@youtu.be/abcDEF12345", "", false},
		{"https://www.youtube.com:8443/watch?v=dQw4w9WgXcQ", "", false},
		{"https://www.youtube.com/watch?v=short", "", false},
		{"https://www.youtube.com/watch?v=bad!chars!!", "", false},
	}
	for _, tt := range ytTests {
		vid, ok := parseYouTubeVideo(tt.in, "Highlight")
		if ok != tt.wantOK || vid.SiteKey != tt.wantID {
			t.Errorf("parseYouTubeVideo(%q) = (%q, %v), want (%q, %v)", tt.in, vid.SiteKey, ok, tt.wantID, tt.wantOK)
		}
	}
}

// Season rows omit fanart, descriptions, and more, so a filename match found in
// one must be completed from the event itself.
func TestFilePathMatchFromSeasonListReturnsFullEvent(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	client := fake.client(DefaultConfig())
	req := MetadataRequest{
		ItemType:    "movie",
		ProviderIDs: map[string]string{"tmdb": "999999"},
		FilePath:    "/sports/UFC 300 Alpha vs Beta (2024)/UFC.300.Alpha.vs.Beta.2024.mkv",
	}
	full := fake.events["100300"]

	meta, err := client.GetMetadata(t.Context(), req)
	if err != nil || meta == nil {
		t.Fatalf("GetMetadata() = (%+v, %v)", meta, err)
	}
	if meta.Overview != full.StrDescriptionEN || meta.BackdropURL != full.StrFanart {
		t.Errorf("GetMetadata() = (overview %q, backdrop %q), want the full event's", meta.Overview, meta.BackdropURL)
	}
	if got := fake.hits.Load(); got != 2 {
		t.Errorf("hits = %d, want 2 (season list and event)", got)
	}

	// The season row still identifies the file when the event cannot be loaded.
	delete(fake.events, "100300")
	meta, err = fake.client(DefaultConfig()).GetMetadata(t.Context(), req)
	if err != nil || meta == nil || meta.ProviderID != "100300" {
		t.Errorf("GetMetadata() without lookup = (%+v, %v), want event 100300", meta, err)
	}
}

func TestAmbiguousMovieFilePathKeepsManualSearch(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	const title = "UFC 999 Alpha vs Beta"
	a := Event{IDEvent: "701", StrEvent: title, DateEvent: "2030-01-01"}
	b, c := a, a
	b.IDEvent = "702"
	c.IDEvent = "703"
	c.StrPoster = "https://example.com/poster.jpg"
	fake.season["4443:2030"] = []Event{b, a, c}
	client := fake.client(DefaultConfig())
	ctx := t.Context()
	ids := map[string]string{"tmdb": "999999"}

	meta, err := client.GetMetadata(ctx, MetadataRequest{
		ItemType:    "movie",
		ProviderIDs: ids,
		FilePath:    "/sports/UFC 999 Alpha vs Beta (2030)/UFC.999.Alpha.vs.Beta.2030.mkv",
	})
	if err != nil || meta != nil {
		t.Errorf("GetMetadata() = (%+v, %v), want no match", meta, err)
	}
	if id := client.resolveExternalEventID(ids); id != "" {
		t.Errorf("cached ambiguous event ID %q", id)
	}

	results, err := client.Search(ctx, SearchRequest{ItemType: "movie", Query: title, Year: 2030})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, result := range results {
		got = append(got, result.ProviderID)
	}
	if want := []string{"703", "701", "702"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Search() IDs = %v, want %v", got, want)
	}
}

func TestRankEventMatchesOrdersTiesByID(t *testing.T) {
	t.Parallel()

	const title = "UFC 999 Alpha vs Beta"
	a := Event{IDEvent: "701", StrEvent: title, DateEvent: "2030-01-01"}
	b := a
	b.IDEvent = "702"

	// Exercise both input orders across repeated iterations of the deduplication map.
	for range 100 {
		ranked := rankEventMatches(parseTitle(title), 2030, []*matchEvent{newMatchEvent(a), newMatchEvent(b)}, minSearchResultScore)
		if len(ranked) != 2 || ranked[0].event.IDEvent != "701" || ranked[1].event.IDEvent != "702" {
			t.Fatalf("input IDs [%s %s]: expected [701 702], got %+v", a.IDEvent, b.IDEvent, ranked)
		}
		a, b = b, a
	}
}

// The free key lists only a league's five oldest seasons, so the label of a
// newer one has to follow their format.
func TestGetEpisodesFindsSplitSeasonMissingFromList(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	fake.seas["4328"] = []SeasonEntry{{StrSeason: "1992"}, {StrSeason: "1993-1994"}}
	fake.season["4328:1992"] = []Event{{IDEvent: "899", StrEvent: "Alpha vs Beta", DateEvent: "1992-08-16"}}
	fake.season["4328:2024-2025"] = []Event{{IDEvent: "900", StrEvent: "Alpha vs Beta", DateEvent: "2024-08-16"}}
	client := fake.client(DefaultConfig())

	episodes, err := client.GetEpisodes(t.Context(), EpisodesRequest{SeriesProviderID: "4328", SeasonNumber: 1992})
	if err != nil || len(episodes) != 1 {
		t.Errorf("GetEpisodes(listed season) = (%+v, %v), want one episode", episodes, err)
	}
	episodes, err = client.GetEpisodes(t.Context(), EpisodesRequest{SeriesProviderID: "4328", SeasonNumber: 2024})
	if err != nil || len(episodes) != 1 {
		t.Errorf("GetEpisodes(split season) = (%+v, %v), want one episode", episodes, err)
	}
	// UFC lists single years.
	delete(fake.season, "4443:2025")
	fake.season["4443:2026"] = []Event{{IDEvent: "901", StrEvent: "UFC 330", DateEvent: "2026-08-16"}}
	episodes, err = client.GetEpisodes(t.Context(), EpisodesRequest{SeriesProviderID: "4443", SeasonNumber: 2026})
	if err != nil || len(episodes) != 1 {
		t.Errorf("GetEpisodes(plain season) = (%+v, %v), want one episode", episodes, err)
	}
}

// The free key's league list holds ten football leagues only.
func TestSeriesSearchFindsKnownLeagueMissingFromList(t *testing.T) {
	t.Parallel()

	fake := newFakeSportsDB(t)
	fake.all = nil
	fake.league["4445"] = League{IDLeague: "4445", StrLeague: "Boxing"}
	results, err := fake.client(DefaultConfig()).Search(t.Context(), SearchRequest{Query: "UFC", ItemType: "series"})
	if err != nil || len(results) != 1 || results[0].ProviderID != "4443" {
		t.Errorf("Search(UFC) = (%+v, %v), want league 4443", results, err)
	}
	for _, query := range []string{"UFC Unleashed", "Boxing Day", "First Last vs Other Name"} {
		results, err := fake.client(DefaultConfig()).Search(t.Context(), SearchRequest{Query: query, ItemType: "series"})
		if err != nil || len(results) != 0 {
			t.Errorf("Search(%s) = (%+v, %v), want nothing", query, results, err)
		}
	}
}
