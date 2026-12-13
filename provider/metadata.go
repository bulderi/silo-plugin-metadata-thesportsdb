package provider

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const capabilityID = "thesportsdb"

func eventToSearchResult(ev Event) SearchResult {
	id := strings.TrimSpace(ev.IDEvent)
	title := strings.TrimSpace(ev.StrEvent)
	alt := strings.TrimSpace(ev.StrEventAlternate)
	var aliases []TitleAlias
	if alt != "" && !strings.EqualFold(alt, title) {
		aliases = append(aliases, TitleAlias{
			Title:    alt,
			Language: "en",
			Kind:     "alternate",
		})
	}
	img := SanitizeArtworkURL(ev.StrPoster)
	if img == "" {
		img = SanitizeArtworkURL(ev.StrSquare)
	}
	if img == "" {
		img = SanitizeArtworkURL(ev.StrThumb)
	}
	return SearchResult{
		ProviderID:       id,
		ProviderIDs:      map[string]string{capabilityID: id},
		Title:            title,
		OriginalTitle:    alt,
		TitleAliases:     aliases,
		TitleLanguage:    "en",
		OriginalLanguage: "en",
		Year:             eventYear(ev),
		ImageURL:         img,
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
	overviewLang := ""
	if overview != "" {
		overviewLang = "en"
	}

	var aliases []TitleAlias
	alt := strings.TrimSpace(ev.StrEventAlternate)
	if alt != "" && !strings.EqualFold(alt, title) {
		aliases = append(aliases, TitleAlias{
			Title:    alt,
			Language: "en",
			Kind:     "alternate",
		})
	}

	poster := SanitizeArtworkURL(ev.StrPoster)
	if poster == "" {
		poster = SanitizeArtworkURL(ev.StrSquare)
	}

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
		ProviderIDs:      map[string]string{capabilityID: id},
		ItemType:         "movie",
		Title:            title,
		OriginalTitle:    alt,
		TitleAliases:     aliases,
		TitleLanguage:    "en",
		Overview:         overview,
		OverviewLanguage: overviewLang,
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

func leagueToSearchResult(l League) (SearchResult, bool) {
	id := strings.TrimSpace(l.IDLeague)
	title := strings.TrimSpace(l.StrLeague)
	if id == "" || title == "" {
		return SearchResult{}, false
	}
	year := leagueFormedYear(l)
	poster := SanitizeArtworkURL(l.StrPoster)
	if poster == "" {
		poster = SanitizeArtworkURL(l.StrBadge)
	}
	return SearchResult{
		ProviderID:       id,
		ProviderIDs:      map[string]string{capabilityID: id},
		Title:            title,
		TitleAliases:     alternateTitleAliases(l.StrLeagueAlternate, title),
		TitleLanguage:    "en",
		OriginalLanguage: "en",
		Year:             year,
		ImageURL:         poster,
		Overview:         cleanText(l.StrDescriptionEN),
	}, true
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
	overviewLang := ""
	if overview != "" {
		overviewLang = "en"
	}

	year := leagueFormedYear(l)
	firstAir := validISODate(l.DateFirstEvent)

	poster := SanitizeArtworkURL(l.StrPoster)
	if poster == "" {
		poster = SanitizeArtworkURL(l.StrBadge)
	}
	logo := SanitizeArtworkURL(l.StrLogo)
	if logo == "" {
		logo = SanitizeArtworkURL(l.StrBadge)
	}

	var countries []string
	if code := normalizeCountryCode(l.StrCountry); code != "" {
		countries = []string{code}
	}

	return &Result{
		ProviderID:       id,
		ProviderIDs:      map[string]string{capabilityID: id},
		ItemType:         "series",
		Title:            title,
		TitleAliases:     aliases,
		TitleLanguage:    "en",
		Overview:         overview,
		OverviewLanguage: overviewLang,
		Year:             year,
		FirstAirDate:     firstAir,
		SeasonCount:      seasonCount,
		Genres:           sportGenres(l.StrSport),
		Studios:          []string{title},
		Countries:        countries,
		OriginalLanguage: "en",
		EpisodeLabels:    "air_date",
		PosterURL:        poster,
		BackdropURL:      SanitizeArtworkURL(l.StrFanart1),
		LogoURL:          logo,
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

func eventsToEpisodes(seasonNumber int, events []Event, cfg Config) []EpisodeResult {
	sorted := make([]Event, 0, len(events))
	for _, ev := range events {
		if strings.TrimSpace(ev.IDEvent) == "" || strings.TrimSpace(ev.StrEvent) == "" {
			continue
		}
		sorted = append(sorted, ev)
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		di := eventSortKey(sorted[i])
		dj := eventSortKey(sorted[j])
		if di != dj {
			return di < dj
		}
		return sorted[i].IDEvent < sorted[j].IDEvent
	})

	out := make([]EpisodeResult, 0, len(sorted))
	for i, ev := range sorted {
		overview := formatEventOverview(ev, cfg.IncludeResults)
		overviewLang := ""
		if overview != "" {
			overviewLang = "en"
		}
		still := SanitizeArtworkURL(ev.StrThumb)
		if still == "" {
			still = SanitizeArtworkURL(ev.StrFanart)
		}
		if still == "" {
			still = SanitizeArtworkURL(ev.StrPoster)
		}
		out = append(out, EpisodeResult{
			ProviderID:       strings.TrimSpace(ev.IDEvent),
			SeasonNumber:     seasonNumber,
			EpisodeNumber:    i + 1,
			Title:            strings.TrimSpace(ev.StrEvent),
			TitleLanguage:    "en",
			Overview:         overview,
			OverviewLanguage: overviewLang,
			AirDate:          eventReleaseDate(ev),
			StillURL:         still,
		})
	}
	return out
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
	"united states":        "US",
	"usa":                  "US",
	"united kingdom":       "GB",
	"england":              "GB",
	"scotland":             "GB",
	"wales":                "GB",
	"northern ireland":     "GB",
	"canada":               "CA",
	"brazil":               "BR",
	"australia":            "AU",
	"new zealand":          "NZ",
	"saudi arabia":         "SA",
	"united arab emirates": "AE",
	"uae":                  "AE",
	"qatar":                "QA",
	"bahrain":              "BH",
	"france":               "FR",
	"germany":              "DE",
	"ireland":              "IE",
	"japan":                "JP",
	"china":                "CN",
	"singapore":            "SG",
	"south korea":          "KR",
	"mexico":               "MX",
	"netherlands":          "NL",
	"poland":               "PL",
	"sweden":               "SE",
	"denmark":              "DK",
	"norway":               "NO",
	"finland":              "FI",
	"spain":                "ES",
	"italy":                "IT",
	"portugal":             "PT",
	"belgium":              "BE",
	"switzerland":          "CH",
	"austria":              "AT",
	"czech republic":       "CZ",
	"czechia":              "CZ",
	"russia":               "RU",
	"ukraine":              "UA",
	"kazakhstan":           "KZ",
	"azerbaijan":           "AZ",
	"south africa":         "ZA",
	"argentina":            "AR",
	"chile":                "CL",
	"colombia":             "CO",
	"uruguay":              "UY",
	"thailand":             "TH",
	"philippines":          "PH",
	"macau":                "MO",
	"macao":                "MO",
	"hong kong":            "HK",
	"monaco":               "MC",
	"croatia":              "HR",
	"serbia":               "RS",
	"turkey":               "TR",
	"india":                "IN",
	"indonesia":            "ID",
	"malaysia":             "MY",
}

// normalizeCountryCode maps TheSportsDB country names to ISO 3166-1 alpha-2
// codes so they deduplicate cleanly alongside TMDB country codes.
func normalizeCountryCode(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "worldwide") || strings.EqualFold(s, "international") {
		return ""
	}
	if len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z' {
		return s
	}
	if code, ok := countryNameToISO2[strings.ToLower(s)]; ok {
		return code
	}
	return s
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

// SanitizeArtworkURL validates that raw is an HTTP(S) artwork URL hosted on
// thesportsdb.com (without embedded credentials) and upgrades http:// to https://.
func SanitizeArtworkURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	if !isTheSportsDBHost(u.Hostname()) {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

func isTheSportsDBHost(hostname string) bool {
	host := strings.ToLower(strings.TrimSpace(hostname))
	return host == "thesportsdb.com" || strings.HasSuffix(host, ".thesportsdb.com")
}

func parseYouTubeVideo(rawURL, title string) (Video, bool) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return Video{}, false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Video{}, false
	}
	host := strings.ToLower(u.Hostname())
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
