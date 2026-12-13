package provider

// Event mirrors a single event object returned by TheSportsDB API v1
// (searchevents.php, lookupevent.php, and eventsseason.php).
type Event struct {
	IDEvent           string `json:"idEvent"`
	StrEvent          string `json:"strEvent"`
	StrEventAlternate string `json:"strEventAlternate"`
	StrFilename       string `json:"strFilename"`
	StrSport          string `json:"strSport"`
	IDLeague          string `json:"idLeague"`
	StrLeague         string `json:"strLeague"`
	StrLeagueBadge    string `json:"strLeagueBadge"`
	StrSeason         string `json:"strSeason"`
	StrDescriptionEN  string `json:"strDescriptionEN"`
	StrHomeTeam       string `json:"strHomeTeam"`
	StrAwayTeam       string `json:"strAwayTeam"`
	IntRound          string `json:"intRound"`
	StrTimestamp      string `json:"strTimestamp"`
	DateEvent         string `json:"dateEvent"`
	DateEventLocal    string `json:"dateEventLocal"`
	StrTime           string `json:"strTime"`
	StrTimeLocal      string `json:"strTimeLocal"`
	StrResult         string `json:"strResult"`
	StrVenue          string `json:"strVenue"`
	StrCountry        string `json:"strCountry"`
	StrCity           string `json:"strCity"`
	StrPoster         string `json:"strPoster"`
	StrSquare         string `json:"strSquare"`
	StrFanart         string `json:"strFanart"`
	StrThumb          string `json:"strThumb"`
	StrBanner         string `json:"strBanner"`
	StrVideo          string `json:"strVideo"`
	StrStatus         string `json:"strStatus"`
	StrPostponed      string `json:"strPostponed"`
}

// League mirrors a full league object returned by lookupleague.php.
type League struct {
	IDLeague           string `json:"idLeague"`
	StrSport           string `json:"strSport"`
	StrLeague          string `json:"strLeague"`
	StrLeagueAlternate string `json:"strLeagueAlternate"`
	StrCurrentSeason   string `json:"strCurrentSeason"`
	IntFormedYear      string `json:"intFormedYear"`
	DateFirstEvent     string `json:"dateFirstEvent"`
	StrCountry         string `json:"strCountry"`
	StrDescriptionEN   string `json:"strDescriptionEN"`
	StrFanart1         string `json:"strFanart1"`
	StrFanart2         string `json:"strFanart2"`
	StrFanart3         string `json:"strFanart3"`
	StrFanart4         string `json:"strFanart4"`
	StrBanner          string `json:"strBanner"`
	StrBadge           string `json:"strBadge"`
	StrLogo            string `json:"strLogo"`
	StrPoster          string `json:"strPoster"`
	StrTrophy          string `json:"strTrophy"`
}

// LeagueSummary mirrors one entry from all_leagues.php.
type LeagueSummary struct {
	IDLeague           string `json:"idLeague"`
	StrLeague          string `json:"strLeague"`
	StrSport           string `json:"strSport"`
	StrLeagueAlternate string `json:"strLeagueAlternate"`
}

// SeasonEntry mirrors one entry from search_all_seasons.php.
type SeasonEntry struct {
	StrSeason string `json:"strSeason"`
}

// SearchRequest carries parameters for a provider search.
type SearchRequest struct {
	Query       string
	ItemType    string
	Year        int
	ProviderIDs map[string]string
	Language    string
}

// SearchResult represents one ranked candidate returned to Silo.
type SearchResult struct {
	ProviderID       string
	ProviderIDs      map[string]string
	Title            string
	OriginalTitle    string
	TitleAliases     []TitleAlias
	TitleLanguage    string
	OriginalLanguage string
	Year             int
	ImageURL         string
	Overview         string
}

// MetadataRequest carries parameters for GetMetadata.
type MetadataRequest struct {
	ProviderID  string
	ProviderIDs map[string]string
	ItemType    string
	Language    string
	FilePath    string
}

// ImageRequest carries parameters for GetImages.
type ImageRequest struct {
	ProviderID   string
	ProviderIDs  map[string]string
	ItemType     string
	SeasonNumber *int
	Language     string
}

// SeasonsRequest carries parameters for GetSeasons.
type SeasonsRequest struct {
	SeriesProviderID string
	ProviderIDs      map[string]string
	Language         string
}

// EpisodesRequest carries parameters for GetEpisodes.
type EpisodesRequest struct {
	SeriesProviderID string
	ProviderIDs      map[string]string
	SeasonNumber     int
	Language         string
}

// TitleAlias is an alternate title reported to Silo.
type TitleAlias struct {
	Title    string
	Language string
	Kind     string
}

// Video is an external video (such as a YouTube highlight or preview).
type Video struct {
	ProviderKey string
	Kind        string
	Site        string
	SiteKey     string
	Name        string
	Language    string
	IsOfficial  bool
}

// Image is an artwork record returned by GetImages.
type Image struct {
	Kind         string
	URL          string
	Language     string
	Width        int
	Height       int
	Rating       float64
	SeasonNumber *int
}

// Result holds normalized metadata returned by GetMetadata.
type Result struct {
	ProviderID       string
	ProviderIDs      map[string]string
	ItemType         string
	Title            string
	OriginalTitle    string
	TitleAliases     []TitleAlias
	TitleLanguage    string
	Overview         string
	OverviewLanguage string
	Tagline          string
	Year             int
	ReleaseDate      string
	FirstAirDate     string
	SeasonCount      int
	Genres           []string
	Studios          []string
	Countries        []string
	Keywords         []string
	OriginalLanguage string
	EpisodeLabels    string
	PosterURL        string
	BackdropURL      string
	LogoURL          string
	Videos           []Video
}

// SeasonResult holds one league season returned by GetSeasons.
type SeasonResult struct {
	ProviderID   string
	SeasonNumber int
	Title        string
	AirDate      string
	PosterURL    string
}

// EpisodeResult holds one event episode returned by GetEpisodes.
type EpisodeResult struct {
	ProviderID       string
	SeasonNumber     int
	EpisodeNumber    int
	Title            string
	TitleLanguage    string
	Overview         string
	OverviewLanguage string
	AirDate          string
	StillURL         string
}
