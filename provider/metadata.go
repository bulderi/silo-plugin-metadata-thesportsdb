package provider

import (
	"cmp"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CapabilityID is the Silo metadata provider capability identifier.
const CapabilityID = "thesportsdb"

func firstArtworkURL(candidates ...string) string {
	for _, raw := range candidates {
		if u := SanitizeArtworkURL(raw); u != "" {
			return u
		}
	}
	return ""
}

func eventTitleAliases(alt, primaryTitle string) []TitleAlias {
	if alt == "" || strings.EqualFold(alt, primaryTitle) {
		return nil
	}
	return []TitleAlias{{
		Title:    alt,
		Language: "en",
		Kind:     "alternate",
	}}
}

func eventToSearchResult(ev Event) SearchResult {
	id := strings.TrimSpace(ev.IDEvent)
	title := strings.TrimSpace(ev.StrEvent)
	alt := strings.TrimSpace(ev.StrEventAlternate)
	return SearchResult{
		ProviderID:       id,
		ProviderIDs:      map[string]string{CapabilityID: id},
		Title:            title,
		OriginalTitle:    alt,
		TitleAliases:     eventTitleAliases(alt, title),
		TitleLanguage:    "en",
		OriginalLanguage: "en",
		Year:             eventYear(ev),
		ImageURL:         firstArtworkURL(ev.StrPoster, ev.StrSquare, ev.StrThumb),
		Overview:         cleanText(ev.StrDescriptionEN),
	}
}

func eventToMetadataResult(ev Event, cfg Config) *Result {
	id := strings.TrimSpace(ev.IDEvent)
	title := strings.TrimSpace(ev.StrEvent)
	if id == "" || title == "" {
		return nil
	}

	overview := formatEventOverview(ev, cfg.IncludeResults)

	alt := strings.TrimSpace(ev.StrEventAlternate)
	poster := firstArtworkURL(ev.StrPoster, ev.StrSquare)

	backdrop := SanitizeArtworkURL(ev.StrFanart)
	if backdrop == "" && cfg.UseThumbAsBackdropFallback {
		backdrop = SanitizeArtworkURL(ev.StrThumb)
	}

	logo := ""
	if cfg.UseLeagueBadgeAsLogo {
		logo = SanitizeArtworkURL(ev.StrLeagueBadge)
	}

	var studios []string
	if league := strings.TrimSpace(ev.StrLeague); league != "" {
		studios = []string{league}
	}

	var countries []string
	if code := normalizeCountryCode(ev.StrCountry); code != "" {
		countries = []string{code}
	}

	var videos []Video
	if vid, ok := parseYouTubeVideo(ev.StrVideo, title); ok {
		videos = []Video{vid}
	}

	return &Result{
		ProviderID:       id,
		ProviderIDs:      map[string]string{CapabilityID: id},
		ItemType:         "movie",
		Title:            title,
		OriginalTitle:    alt,
		TitleAliases:     eventTitleAliases(alt, title),
		TitleLanguage:    "en",
		Overview:         overview,
		OverviewLanguage: englishUnlessEmpty(overview),
		Tagline:          formatVenueTagline(ev.StrVenue, ev.StrCity, ev.StrCountry),
		Year:             eventYear(ev),
		ReleaseDate:      eventReleaseDate(ev),
		Genres:           sportGenres(ev.StrSport),
		Studios:          studios,
		Countries:        countries,
		Keywords:         eventKeywords(ev),
		OriginalLanguage: "en",
		PosterURL:        poster,
		BackdropURL:      backdrop,
		LogoURL:          logo,
		Videos:           videos,
	}
}

type imageBuilder struct {
	images []Image
	seen   map[string]struct{}
}

func (b *imageBuilder) add(kind, rawURL string, rating float64) {
	u := SanitizeArtworkURL(rawURL)
	if u == "" {
		return
	}
	if b.seen == nil {
		b.seen = make(map[string]struct{})
	}
	key := kind + "|" + u
	if _, dup := b.seen[key]; dup {
		return
	}
	b.seen[key] = struct{}{}
	b.images = append(b.images, Image{
		Kind:     kind,
		URL:      u,
		Language: "en",
		Rating:   rating,
	})
}

func eventToImages(ev Event, cfg Config) []Image {
	var b imageBuilder
	b.add("poster", ev.StrPoster, 10.0)
	if SanitizeArtworkURL(ev.StrPoster) == "" {
		b.add("poster", ev.StrSquare, 5.0)
	}
	b.add("backdrop", ev.StrFanart, 10.0)
	if cfg.UseThumbAsBackdropFallback {
		b.add("backdrop", ev.StrThumb, 6.0)
	}
	if cfg.UseLeagueBadgeAsLogo {
		b.add("logo", ev.StrLeagueBadge, 8.0)
	}
	b.add("banner", ev.StrBanner, 8.0)
	b.add("thumb", ev.StrThumb, 8.0)
	b.add("thumb", ev.StrSquare, 6.0)
	return b.images
}

func alternateTitleAliases(rawCSV, primaryTitle string) []TitleAlias {
	var aliases []TitleAlias
	for _, alt := range strings.Split(rawCSV, ",") {
		alt = strings.TrimSpace(alt)
		if alt != "" && !strings.EqualFold(alt, primaryTitle) {
			aliases = append(aliases, TitleAlias{
				Title:    alt,
				Language: "en",
				Kind:     "alternate",
			})
		}
	}
	return aliases
}

func leagueSummaryToSearchResult(m LeagueSummary) (SearchResult, bool) {
	id := strings.TrimSpace(m.IDLeague)
	title := strings.TrimSpace(m.StrLeague)
	if id == "" || title == "" {
		return SearchResult{}, false
	}
	return SearchResult{
		ProviderID:       id,
		ProviderIDs:      map[string]string{CapabilityID: id},
		Title:            title,
		TitleAliases:     alternateTitleAliases(m.StrLeagueAlternate, title),
		TitleLanguage:    "en",
		OriginalLanguage: "en",
	}, true
}

func leagueToSearchResult(l League) (SearchResult, bool) {
	res, ok := leagueSummaryToSearchResult(LeagueSummary{
		IDLeague:           l.IDLeague,
		StrLeague:          l.StrLeague,
		StrLeagueAlternate: l.StrLeagueAlternate,
	})
	if !ok {
		return SearchResult{}, false
	}
	res.Year = leagueFormedYear(l)
	res.ImageURL = firstArtworkURL(l.StrPoster, l.StrBadge)
	res.Overview = cleanText(l.StrDescriptionEN)
	return res, true
}

func leagueFormedYear(l League) int {
	if y, err := strconv.Atoi(strings.TrimSpace(l.IntFormedYear)); err == nil && y >= 1850 && y <= 2099 {
		return y
	}
	if firstAir := validISODate(l.DateFirstEvent); len(firstAir) >= 4 {
		if y, err := strconv.Atoi(firstAir[:4]); err == nil {
			return y
		}
	}
	return 0
}

func leagueToMetadataResult(l League, seasonCount int) *Result {
	id := strings.TrimSpace(l.IDLeague)
	title := strings.TrimSpace(l.StrLeague)
	if id == "" || title == "" {
		return nil
	}

	aliases := alternateTitleAliases(l.StrLeagueAlternate, title)

	overview := cleanText(l.StrDescriptionEN)

	year := leagueFormedYear(l)
	firstAir := validISODate(l.DateFirstEvent)

	var countries []string
	if code := normalizeCountryCode(l.StrCountry); code != "" {
		countries = []string{code}
	}

	return &Result{
		ProviderID:       id,
		ProviderIDs:      map[string]string{CapabilityID: id},
		ItemType:         "series",
		Title:            title,
		TitleAliases:     aliases,
		TitleLanguage:    "en",
		Overview:         overview,
		OverviewLanguage: englishUnlessEmpty(overview),
		Year:             year,
		FirstAirDate:     firstAir,
		SeasonCount:      seasonCount,
		Genres:           sportGenres(l.StrSport),
		Studios:          []string{title},
		Countries:        countries,
		OriginalLanguage: "en",
		EpisodeLabels:    "air_date",
		PosterURL:        firstArtworkURL(l.StrPoster, l.StrBadge),
		BackdropURL:      SanitizeArtworkURL(l.StrFanart1),
		LogoURL:          firstArtworkURL(l.StrLogo, l.StrBadge),
	}
}

func leagueToImages(l League) []Image {
	var b imageBuilder
	b.add("poster", l.StrPoster, 10.0)
	b.add("backdrop", l.StrFanart1, 10.0)
	b.add("backdrop", l.StrFanart2, 9.0)
	b.add("backdrop", l.StrFanart3, 8.0)
	b.add("backdrop", l.StrFanart4, 7.0)
	b.add("logo", l.StrLogo, 10.0)
	b.add("logo", l.StrBadge, 8.0)
	b.add("banner", l.StrBanner, 8.0)
	return b.images
}

func seasonsToResults(leagueID string, entries []SeasonEntry) []SeasonResult {
	byNum := make(map[int]SeasonResult)
	for _, entry := range entries {
		label := strings.TrimSpace(entry.StrSeason)
		num, ok := parseSeasonNumber(label)
		if !ok {
			continue
		}
		if _, exists := byNum[num]; exists {
			continue
		}
		byNum[num] = SeasonResult{
			ProviderID:   leagueID + ":" + label,
			SeasonNumber: num,
			Title:        label,
			AirDate:      strconv.Itoa(num) + "-01-01",
		}
	}
	out := make([]SeasonResult, 0, len(byNum))
	for _, s := range byNum {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SeasonNumber < out[j].SeasonNumber
	})
	return out
}

func eventsToEpisodes(seasonNumber int, events []*matchEvent, cfg Config) []EpisodeResult {
	type datedEvent struct {
		*matchEvent
		key string
	}
	sorted := make([]datedEvent, 0, len(events))
	for _, ev := range events {
		if strings.TrimSpace(ev.IDEvent) != "" && strings.TrimSpace(ev.StrEvent) != "" {
			sorted = append(sorted, datedEvent{ev, eventSortKey(ev.Event)})
		}
	}
	slices.SortStableFunc(sorted, func(a, b datedEvent) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.IDEvent, b.IDEvent))
	})

	out := make([]EpisodeResult, 0, len(sorted))
	for i, ev := range sorted {
		overview := formatEventOverview(ev.Event, cfg.IncludeResults)
		out = append(out, EpisodeResult{
			ProviderID:       strings.TrimSpace(ev.IDEvent),
			SeasonNumber:     seasonNumber,
			EpisodeNumber:    i + 1,
			Title:            strings.TrimSpace(ev.StrEvent),
			TitleLanguage:    "en",
			Overview:         overview,
			OverviewLanguage: englishUnlessEmpty(overview),
			AirDate:          eventReleaseDate(ev.Event),
			StillURL:         firstArtworkURL(ev.StrThumb, ev.StrFanart, ev.StrPoster),
		})
	}
	return out
}

func englishUnlessEmpty(text string) string {
	if text == "" {
		return ""
	}
	return "en"
}

func eventSortKey(ev Event) string {
	if ts := strings.TrimSpace(ev.StrTimestamp); ts != "" {
		return ts
	}
	if d := eventReleaseDate(ev); d != "" {
		return d + "T" + strings.TrimSpace(ev.StrTime)
	}
	return strings.TrimSpace(ev.DateEvent)
}

func parseSeasonNumber(label string) (int, bool) {
	label = strings.TrimSpace(label)
	if len(label) < 4 {
		return 0, false
	}
	// Accept "2025" or split seasons like "2024-2025" (mapped to start year 2024).
	y, err := strconv.Atoi(label[:4])
	if err != nil || y < 1850 || y > 2099 {
		return 0, false
	}
	return y, true
}

func formatEventOverview(ev Event, includeResults bool) string {
	desc := cleanText(ev.StrDescriptionEN)
	if !includeResults {
		return desc
	}
	res := cleanText(ev.StrResult)
	if res == "" {
		return desc
	}
	if desc == "" {
		return "Results:\n" + res
	}
	return desc + "\n\nResults:\n" + res
}

func formatVenueTagline(venue, city, country string) string {
	venue = strings.TrimSpace(venue)
	city = strings.TrimSpace(city)
	country = strings.TrimSpace(country)
	if strings.EqualFold(country, "worldwide") {
		country = ""
	}

	var locParts []string
	if city != "" {
		locParts = append(locParts, city)
	}
	if country != "" && !strings.Contains(strings.ToLower(city), strings.ToLower(country)) {
		locParts = append(locParts, country)
	}
	loc := strings.Join(locParts, ", ")

	switch {
	case venue != "" && loc != "":
		return venue + " · " + loc
	case venue != "":
		return venue
	default:
		return loc
	}
}

func sportGenres(sport string) []string {
	sport = strings.TrimSpace(sport)
	if sport == "" || strings.EqualFold(sport, "sports") {
		return []string{"Sports"}
	}
	return []string{"Sports", sport}
}

var countryNameToISO2 = map[string]string{
	"united states":            "US",
	"united states of america": "US",
	"usa":                      "US",
	"united kingdom":           "GB",
	"great britain":            "GB",
	"uk":                       "GB",
	"england":                  "GB",
	"scotland":                 "GB",
	"wales":                    "GB",
	"northern ireland":         "GB",
	"canada":                   "CA",
	"brazil":                   "BR",
	"australia":                "AU",
	"new zealand":              "NZ",
	"saudi arabia":             "SA",
	"united arab emirates":     "AE",
	"uae":                      "AE",
	"qatar":                    "QA",
	"bahrain":                  "BH",
	"kuwait":                   "KW",
	"israel":                   "IL",
	"jordan":                   "JO",
	"france":                   "FR",
	"germany":                  "DE",
	"ireland":                  "IE",
	"japan":                    "JP",
	"china":                    "CN",
	"singapore":                "SG",
	"south korea":              "KR",
	"mexico":                   "MX",
	"netherlands":              "NL",
	"poland":                   "PL",
	"sweden":                   "SE",
	"denmark":                  "DK",
	"norway":                   "NO",
	"finland":                  "FI",
	"iceland":                  "IS",
	"spain":                    "ES",
	"italy":                    "IT",
	"portugal":                 "PT",
	"belgium":                  "BE",
	"luxembourg":               "LU",
	"switzerland":              "CH",
	"austria":                  "AT",
	"czech republic":           "CZ",
	"czechia":                  "CZ",
	"slovakia":                 "SK",
	"slovenia":                 "SI",
	"hungary":                  "HU",
	"romania":                  "RO",
	"bulgaria":                 "BG",
	"greece":                   "GR",
	"lithuania":                "LT",
	"latvia":                   "LV",
	"estonia":                  "EE",
	"russia":                   "RU",
	"ukraine":                  "UA",
	"georgia":                  "GE",
	"kazakhstan":               "KZ",
	"uzbekistan":               "UZ",
	"azerbaijan":               "AZ",
	"south africa":             "ZA",
	"egypt":                    "EG",
	"morocco":                  "MA",
	"nigeria":                  "NG",
	"argentina":                "AR",
	"chile":                    "CL",
	"colombia":                 "CO",
	"peru":                     "PE",
	"ecuador":                  "EC",
	"uruguay":                  "UY",
	"panama":                   "PA",
	"puerto rico":              "PR",
	"dominican republic":       "DO",
	"cuba":                     "CU",
	"jamaica":                  "JM",
	"bahamas":                  "BS",
	"thailand":                 "TH",
	"philippines":              "PH",
	"vietnam":                  "VN",
	"taiwan":                   "TW",
	"macau":                    "MO",
	"macao":                    "MO",
	"hong kong":                "HK",
	"monaco":                   "MC",
	"croatia":                  "HR",
	"serbia":                   "RS",
	"turkey":                   "TR",
	"india":                    "IN",
	"pakistan":                 "PK",
	"indonesia":                "ID",
	"malaysia":                 "MY",
}

// normalizeCountryCode maps TheSportsDB country names and 2-letter codes to
// uppercase ISO 3166-1 alpha-2 codes, returning "" for non-country or unmapped
// values so Countries never emits raw names or non-ISO codes like "UK".
func normalizeCountryCode(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "worldwide") || strings.EqualFold(s, "international") {
		return ""
	}
	if code, ok := countryNameToISO2[strings.ToLower(s)]; ok {
		return code
	}
	if len(s) == 2 && isASCIILetter(s[0]) && isASCIILetter(s[1]) {
		return strings.ToUpper(s)
	}
	return ""
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func eventKeywords(ev Event) []string {
	candidates := []string{
		strings.TrimSpace(ev.StrSport),
		strings.TrimSpace(ev.StrLeague),
		strings.TrimSpace(ev.StrVenue),
		strings.TrimSpace(ev.StrCity),
	}
	out := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		if c == "" {
			continue
		}
		key := strings.ToLower(c)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}
	return out
}

func eventReleaseDate(ev Event) string {
	if d := validISODate(ev.DateEventLocal); d != "" {
		return d
	}
	return validISODate(ev.DateEvent)
}

func validISODate(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) < 10 {
		return ""
	}
	date := raw[:10]
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return ""
	}
	return date
}

func cleanText(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

// parseStrictHTTPURL parses raw as an HTTP(S) URL with a non-empty hostname and
// no opaque component, embedded credentials, or explicit port, returning the
// parsed URL and lowercased hostname.
func parseStrictHTTPURL(raw string) (*url.URL, string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Opaque != "" || u.Host == "" || u.User != nil || u.Port() != "" || strings.Contains(u.Host, ":") {
		return nil, "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil, "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil, "", false
	}
	return u, host, true
}

// SanitizeArtworkURL validates that raw is an HTTP(S) artwork URL hosted on
// thesportsdb.com (without embedded credentials or custom ports) and upgrades
// http:// to https://.
func SanitizeArtworkURL(raw string) string {
	u, host, ok := parseStrictHTTPURL(raw)
	if !ok || !isTheSportsDBHost(host) {
		return ""
	}
	u.Scheme = "https"
	u.Host = host
	return u.String()
}

func isTheSportsDBHost(hostname string) bool {
	host := strings.ToLower(strings.TrimSpace(hostname))
	if host != "thesportsdb.com" && !strings.HasSuffix(host, ".thesportsdb.com") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '-' {
				return false
			}
		}
	}
	return true
}

func parseYouTubeVideo(rawURL, title string) (Video, bool) {
	u, host, ok := parseStrictHTTPURL(rawURL)
	if !ok {
		return Video{}, false
	}
	var id string
	switch host {
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		switch {
		case u.Path == "/watch":
			id = strings.TrimSpace(u.Query().Get("v"))
		case strings.HasPrefix(u.Path, "/embed/"):
			id = strings.Trim(strings.TrimPrefix(u.Path, "/embed/"), "/")
		case strings.HasPrefix(u.Path, "/shorts/"):
			id = strings.Trim(strings.TrimPrefix(u.Path, "/shorts/"), "/")
		}
	case "youtu.be", "www.youtu.be":
		id = strings.Trim(u.Path, "/")
	default:
		return Video{}, false
	}
	if slash := strings.IndexByte(id, '/'); slash >= 0 {
		id = id[:slash]
	}
	if len(id) < 6 || len(id) > 32 {
		return Video{}, false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '-' && ch != '_' {
			return Video{}, false
		}
	}
	return Video{
		ProviderKey: "youtube:" + id,
		Kind:        "clip",
		Site:        "youtube",
		SiteKey:     id,
		Name:        strings.TrimSpace(title),
		Language:    "en",
		IsOfficial:  true,
	}, true
}
