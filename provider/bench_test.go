package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// benchAPI is an in-memory TheSportsDB that answers without sockets, so the
// benchmarks measure the plugin rather than the loopback network. It mirrors
// the two traits of the real service that decide how many calls a title costs:
// eventsseason.php rows omit descriptions, city, fanart, square art, banners,
// and results, and the free key caps season lists and search results.
type benchAPI struct {
	calls     int
	bodies    map[string][]byte // responses by request URL
	events    []Event
	leagues   []LeagueSummary
	seasonCap int
	searchCap int
}

func (b *benchAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	b.calls++
	body, ok := b.bodies[r.URL.String()]
	if !ok {
		var err error
		if body, err = b.respond(r); err != nil {
			return nil, err
		}
		if b.bodies == nil {
			b.bodies = make(map[string][]byte)
		}
		b.bodies[r.URL.String()] = body
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    r,
	}, nil
}

func (b *benchAPI) respond(r *http.Request) ([]byte, error) {
	q := r.URL.Query()
	var payload map[string]any
	switch r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:] {
	case "eventsseason.php":
		payload = map[string]any{"events": b.season(q.Get("id"), q.Get("s"))}
	case "searchevents.php":
		payload = map[string]any{"event": b.search(q.Get("e"), q.Get("s"))}
	case "lookupevent.php":
		var found []Event
		for _, ev := range b.events {
			if ev.IDEvent == q.Get("id") {
				found = append(found, ev)
			}
		}
		payload = map[string]any{"events": found}
	case "all_leagues.php":
		payload = map[string]any{"leagues": b.leagues}
	default:
		return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
	}
	return json.Marshal(payload)
}

func (b *benchAPI) season(league, season string) []map[string]any {
	name := map[string]string{leagueIDUFC: "UFC", leagueIDBoxing: "Boxing"}[league]
	var rows []map[string]any
	for _, ev := range b.events {
		if ev.StrLeague != name || ev.StrSeason != season {
			continue
		}
		raw, _ := json.Marshal(ev)
		var row map[string]any
		_ = json.Unmarshal(raw, &row)
		for _, absent := range []string{"strDescriptionEN", "strCity", "strFanart", "strSquare", "strBanner", "strResult"} {
			delete(row, absent)
		}
		if rows = append(rows, row); len(rows) == b.seasonCap {
			break
		}
	}
	return rows
}

func (b *benchAPI) search(query, season string) []Event {
	var found []Event
	for _, ev := range b.events {
		if (season == "" || ev.StrSeason == season) && strings.HasPrefix(strings.ToLower(ev.StrEvent), strings.ToLower(query)) {
			if found = append(found, ev); len(found) == b.searchCap {
				break
			}
		}
	}
	return found
}

func (b *benchAPI) client(cfg Config) *Client {
	return NewClient(WithConfig(cfg), WithAPIClient(NewAPIClient(
		WithBaseURL("https://sportsdb.example"),
		WithHTTPClient(&http.Client{Transport: b}),
		WithRateLimit(rate.Inf, 1),
	)))
}

func benchName(i int) string {
	first := []string{"Marcus", "Ivan", "Álvaro", "Tomasz", "Kenji", "Omar", "Luca", "Søren"}
	last := []string{"Vega", "Novak", "Procter", "Kowal", "Tanaka", "Haddad", "Romano", "Lindqvist", "O'Shea", "Mbeki", "Varga"}
	return first[i%len(first)] + " " + last[i%len(last)] + string(rune('a'+i/88%26))
}

// benchEvents returns perYear events a year in one league: numbered cards for
// UFC and bare "A vs B" headliners for Boxing.
func benchEvents(league string, years, perYear int) []Event {
	events := make([]Event, 0, years*perYear)
	for y := range years {
		for i := range perYear {
			n := y*perYear + i
			title := benchName(2*n) + " vs " + benchName(2*n+1)
			if league == "UFC" {
				title = "UFC " + strconv.Itoa(n+1) + " " + title
			}
			date := time.Date(2000+y, 1, 2+i*360/perYear, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
			art := "https://r2.thesportsdb.com/images/media/event/"
			events = append(events, Event{
				IDEvent: strconv.Itoa(500000 + n), StrEvent: title, StrSport: "Fighting", StrLeague: league,
				StrLeagueBadge: art + "badge.png", StrSeason: strconv.Itoa(2000 + y),
				StrDescriptionEN: strings.Repeat("A long description of the card. ", 20),
				DateEvent:        date, DateEventLocal: date, StrTimestamp: date + "T22:00:00",
				StrVenue: "Example Arena", StrCity: "Las Vegas, Nevada", StrCountry: "United States",
				StrPoster: art + "poster.jpg", StrFanart: art + "fanart.jpg", StrThumb: art + "thumb.jpg",
			})
		}
	}
	return events
}

func benchLeagues(n int) []LeagueSummary {
	leagues := make([]LeagueSummary, n)
	for i := range leagues {
		leagues[i] = LeagueSummary{
			IDLeague:           strconv.Itoa(4000 + i),
			StrLeague:          fmt.Sprintf("Country %d Premier League", i),
			StrLeagueAlternate: fmt.Sprintf("Liga %d, Division %d", i, i),
		}
	}
	return leagues
}

func benchFilePath(ev Event) string {
	return fmt.Sprintf("/media/sports/%s (%s)/%s.%s.1080p.WEB-DL.x264.mkv",
		ev.StrEvent, ev.StrSeason, strings.ReplaceAll(ev.StrEvent, " ", "."), ev.StrSeason)
}

func paidConfig() Config {
	cfg := DefaultConfig()
	cfg.APIKey = "example-key"
	return cfg
}

// BenchmarkMatchFilePath resolves a file against a season list that is already
// cached, the hot path when a library is imported or refreshed.
func BenchmarkMatchFilePath(b *testing.B) {
	for _, bc := range []struct {
		league  string
		perYear int
	}{{"UFC", 45}, {"Boxing", 360}} {
		b.Run(bc.league, func(b *testing.B) {
			api := &benchAPI{events: benchEvents(bc.league, 1, bc.perYear)}
			client := api.client(paidConfig())
			req := MetadataRequest{ItemType: "movie", FilePath: benchFilePath(api.events[bc.perYear/2])}
			for b.Loop() {
				if res, err := client.GetMetadata(b.Context(), req); err != nil || res == nil {
					b.Fatalf("GetMetadata() = (%v, %v)", res, err)
				}
			}
		})
	}
}

// BenchmarkSearchSeries ranks a manual league search against the cached league
// list.
func BenchmarkSearchSeries(b *testing.B) {
	client := (&benchAPI{leagues: benchLeagues(1200)}).client(paidConfig())
	req := SearchRequest{ItemType: "series", Query: "Country 700 Premier League"}
	for b.Loop() {
		if res, err := client.Search(b.Context(), req); err != nil || len(res) == 0 {
			b.Fatalf("Search() = (%v, %v)", res, err)
		}
	}
}

// BenchmarkFetchSeason decodes and prepares an uncached season list.
func BenchmarkFetchSeason(b *testing.B) {
	api := &benchAPI{events: benchEvents("Boxing", 1, 360)}
	client := api.client(paidConfig())
	for b.Loop() {
		client.api.seasonEvents.Clear()
		if evs, err := client.api.EventsSeason(b.Context(), leagueIDBoxing, "2000"); err != nil || len(evs) != 360 {
			b.Fatalf("EventsSeason() = (%d, %v)", len(evs), err)
		}
	}
}

func BenchmarkParseFilePath(b *testing.B) {
	path := benchFilePath(benchEvents("UFC", 1, 1)[0])
	for b.Loop() {
		if _, _, ok := parseEventFromFilePath(path); !ok {
			b.Fatal("path not recognized")
		}
	}
}

// BenchmarkCacheSetFull inserts into a cache at capacity, where every insert
// evicts.
func BenchmarkCacheSetFull(b *testing.B) {
	cache := newTTLCache[string, int](eventCacheMaxSize, time.Now)
	keys := make([]string, 2*eventCacheMaxSize)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
		cache.Set(keys[i], i, eventCacheTTL)
	}
	i := 0
	for b.Loop() {
		cache.Set(keys[i%len(keys)], i, eventCacheTTL)
		i++
	}
}

// BenchmarkLibrary reports how many upstream calls a title costs on the free
// key, where each call takes one 4.2-second rate-limit slot.
func BenchmarkLibrary(b *testing.B) {
	const years, perYear = 5, 20
	run := func(b *testing.B, request func(Event) MetadataRequest) {
		api := &benchAPI{events: benchEvents("UFC", years, perYear), seasonCap: 15, searchCap: 1}
		titles := 0
		for b.Loop() {
			client := api.client(DefaultConfig())
			for _, ev := range api.events {
				req := request(ev)
				res, err := client.GetMetadata(b.Context(), req)
				if err != nil || res == nil || res.ProviderID != ev.IDEvent {
					b.Fatalf("GetMetadata(%q) = (%+v, %v)", req.FilePath, res, err)
				}
				if _, err := client.GetImages(b.Context(), ImageRequest{ItemType: "movie", ProviderID: res.ProviderID}); err != nil {
					b.Fatal(err)
				}
				titles++
			}
		}
		b.ReportMetric(float64(api.calls)/float64(titles), "calls/title")
		b.ReportMetric(float64(api.calls)/float64(titles)*freeKeyInterval.Seconds(), "wait-s/title")
	}
	b.Run("Import", func(b *testing.B) {
		run(b, func(ev Event) MetadataRequest {
			return MetadataRequest{ItemType: "movie", FilePath: benchFilePath(ev)}
		})
	})
	b.Run("Refresh", func(b *testing.B) {
		run(b, func(ev Event) MetadataRequest {
			return MetadataRequest{ItemType: "movie", ProviderID: ev.IDEvent, FilePath: benchFilePath(ev)}
		})
	})
}
