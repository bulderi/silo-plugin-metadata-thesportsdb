package provider

import (
	"slices"
	"strings"
	"testing"
)

func TestParseEventFromFilePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		path      string
		wantTitle string
		wantYear  int
		wantOK    bool
	}{
		{
			name:      "standard folder with year and imdb tag",
			path:      "/media/sports/UFC 300 - Alpha vs. Beta (2024) [imdb-tt1000001]/UFC.300.Alpha.vs.Beta.2024.1080p.WEB-DL.x264-GRP.mkv",
			wantTitle: "UFC 300 Alpha vs Beta",
			wantYear:  2024,
			wantOK:    true,
		},
		{
			name:      "generic filename falls back to parent event folder",
			path:      "/videos/UFC/UFC 305/Main Card.mkv",
			wantTitle: "UFC 305",
			wantYear:  0,
			wantOK:    true,
		},
		{
			name:      "scene filename directly in generic folder strips streaming tag",
			path:      "/media/fights/Alex.Rivera.vs.Sam.Carter.2026.NF.1080p.WEB-DL.EAC3.5.1.x264-GRP.mkv",
			wantTitle: "Alex Rivera vs Sam Carter",
			wantYear:  2026,
			wantOK:    true,
		},
		{
			name:      "broadcast brand ESPN inside title is preserved",
			path:      "/media/sports/UFC on ESPN 65 - Diaz vs. Silva (2025) [imdb-]/UFC.on.ESPN.65.2025.1080p.HDTV.h264-GRP.mp4",
			wantTitle: "UFC on ESPN 65 Diaz vs Silva",
			wantYear:  2025,
			wantOK:    true,
		},
		{
			name:      "hyphenated fighter surname normalized",
			path:      "/media/sports/UFC Fight Night 240 - Cortes-Acosta vs. Walker (2026) [imdb-]/UFC.Fight.Night.240.2026.1080p.mp4",
			wantTitle: "UFC Fight Night 240 Cortes Acosta vs Walker",
			wantYear:  2026,
			wantOK:    true,
		},
		{
			name:      "fractional UFC .5 event preserves decimal number",
			path:      "/media/sports/UFC 17.5 - Ultimate Brazil (1998) [imdb-]/UFC.17.5.Ultimate.Brazil.1998.1080p.WEB-DL.mp4",
			wantTitle: "UFC 17.5 Ultimate Brazil",
			wantYear:  1998,
			wantOK:    true,
		},
		{
			name:      "fractional folder without parenthesized year keeps folder subtitle",
			path:      "/media/sports/UFC 7.5 - The Ultimate Ultimate/UFC.7.5.1995.1080p.mkv",
			wantTitle: "UFC 7.5 The Ultimate Ultimate",
			wantYear:  1995,
			wantOK:    true,
		},
		{
			name:      "flat custom library folder yields to dated scene filename",
			path:      "/media/Combat Sports/UFC.300.Alpha.vs.Beta.2024.1080p.mkv",
			wantTitle: "UFC 300 Alpha vs Beta",
			wantYear:  2024,
			wantOK:    true,
		},
		{
			name:      "flat custom library folder yields to undated event filename",
			path:      "/media/Combat Sports/UFC.300.Alpha.vs.Beta.mkv",
			wantTitle: "UFC 300 Alpha vs Beta",
			wantYear:  0,
			wantOK:    true,
		},
		{
			name:      "scene folder yields to readable event filename",
			path:      "/media/sports/UFC.300.2024.1080p.WEB-DL/UFC 300 Alpha vs Beta (2024).mkv",
			wantTitle: "UFC 300 Alpha vs Beta",
			wantYear:  2024,
			wantOK:    true,
		},
		{
			name:      "full date is no event number",
			path:      "/media/fights/ONE.2024.10.12.Rivera.vs.Carter.1080p.mkv",
			wantTitle: "ONE Rivera vs Carter",
			wantYear:  2024,
			wantOK:    true,
		},
		{
			name:   "prelims file rejected to avoid colliding with main card ID",
			path:   "/media/sports/UFC 300 Prelims (2024)/UFC.300.Early.Prelims.2024.1080p.mkv",
			wantOK: false,
		},
		{
			name:   "countdown show rejected",
			path:   "/media/sports/UFC 300 Countdown (2024)/UFC.300.Countdown.2024.1080p.mkv",
			wantOK: false,
		},
		{
			name:   "weigh-in rejected",
			path:   "/media/sports/UFC 300 (2024)/UFC.300.Weigh-In.2024.720p.mkv",
			wantOK: false,
		},
		{
			name:   "empty path rejected",
			path:   "",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			title, year, ok := parseEventFromFilePath(tt.path)
			if ok != tt.wantOK {
				t.Fatalf("parseEventFromFilePath(%q) ok = %v (title=%q year=%d), want %v", tt.path, ok, title.cleaned, year, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if title.cleaned != tt.wantTitle || year != tt.wantYear {
				t.Fatalf("parseEventFromFilePath(%q) = (%q, %d), want (%q, %d)", tt.path, title.cleaned, year, tt.wantTitle, tt.wantYear)
			}
		})
	}
}

func TestScoreEventMatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		query    string
		year     int
		event    Event
		wantOK   bool
		minScore float64
		maxScore float64
	}{
		{
			name:     "exact numbered UFC event with punctuation and diacritic differences",
			query:    "UFC 327: Procházka vs. Ulberg",
			year:     2026,
			event:    Event{IDEvent: "101", StrEvent: "UFC 327 Prochazka vs Ulberg", DateEvent: "2026-04-11"},
			wantOK:   true,
			minScore: 0.95,
		},
		{
			name:     "numbered UFC event prefix only matches full event",
			query:    "UFC 305",
			year:     0,
			event:    Event{IDEvent: "102", StrEvent: "UFC 305 Du Plessis vs Adesanya", DateEvent: "2024-08-17"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:   "numbered UFC event rejects wrong number",
			query:  "UFC 305: Du Plessis vs. Adesanya",
			year:   2024,
			event:  Event{IDEvent: "103", StrEvent: "UFC 306 OMalley vs Dvalishvili", DateEvent: "2024-09-14"},
			wantOK: false,
		},
		{
			name:   "numbered UFC event rejects Fight Night with same number",
			query:  "UFC 240",
			year:   2024,
			event:  Event{IDEvent: "104", StrEvent: "UFC Fight Night 240 Allen vs Curtis 2", DateEvent: "2024-04-06"},
			wantOK: false,
		},
		{
			name:     "unnumbered UFC Fight Night matches numbered card by fighters and year",
			query:    "UFC Fight Night: Rivera vs. Carter",
			year:     2026,
			event:    Event{IDEvent: "105", StrEvent: "UFC Fight Night 271 Rivera vs Carter", DateEvent: "2026-03-28"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "boxing matchup with reversed fighter order matches",
			query:    "Sam Carter vs. Alex Rivera",
			year:     2024,
			event:    Event{IDEvent: "106", StrEvent: "Alex Rivera vs Sam Carter", DateEvent: "2024-05-18"},
			wantOK:   true,
			minScore: 0.85,
		},
		{
			name:   "boxing matchup rejects different opponent",
			query:  "Alex Rivera vs. Sam Carter",
			year:   2024,
			event:  Event{IDEvent: "107", StrEvent: "Alex Rivera vs Jordan Ellis", DateEvent: "2024-06-15"},
			wantOK: false,
		},
		{
			name:   "boxing matchup rejects sibling sharing surname with different given name",
			query:  "Alex Rivera vs. Sam Carter",
			year:   2024,
			event:  Event{IDEvent: "117", StrEvent: "Jordan Rivera vs Sam Carter", DateEvent: "2024-05-18"},
			wantOK: false,
		},
		{
			name:     "boxing matchup accepts middle or nickname token with matching surname",
			query:    "Marco Vega vs. Sam Carter",
			year:     2024,
			event:    Event{IDEvent: "118", StrEvent: "Luis Marco Vega vs Sam Carter", DateEvent: "2024-05-18"},
			wantOK:   true,
			minScore: 0.85,
		},
		{
			name:   "year mismatch greater than 1 is rejected",
			query:  "Alex Rivera vs. Sam Carter",
			year:   2024,
			event:  Event{IDEvent: "108", StrEvent: "Alex Rivera vs Sam Carter", DateEvent: "2026-05-18"},
			wantOK: false,
		},
		{
			name:     "roman numeral II matches Arabic 2",
			query:    "Marcus Vega vs. Ivan Novak II",
			year:     2025,
			event:    Event{IDEvent: "109", StrEvent: "Marcus Vega vs Ivan Novak 2", DateEvent: "2025-02-22"},
			wantOK:   true,
			minScore: 0.95,
		},
		{
			name:     "rematch without year confirmation penalized against first fight",
			query:    "Marcus Vega vs. Ivan Novak II",
			year:     0,
			event:    Event{IDEvent: "110", StrEvent: "Marcus Vega vs Ivan Novak", DateEvent: "2024-10-12"},
			wantOK:   true,
			minScore: 0.60,
			maxScore: 0.78,
		},
		{
			name:   "fractional UFC 7.5 rejects main card UFC 7",
			query:  "UFC 7.5: The Ultimate Ultimate",
			year:   1995,
			event:  Event{IDEvent: "111", StrEvent: "UFC 7 The Brawl in Buffalo", DateEvent: "1995-09-08"},
			wantOK: false,
		},
		{
			name:     "fractional UFC 7.5 matches unnumbered TheSportsDB special by subtitle and year",
			query:    "UFC 7.5: The Ultimate Ultimate",
			year:     1995,
			event:    Event{IDEvent: "112", StrEvent: "Ultimate Ultimate 1995", DateEvent: "1995-12-16"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "fractional UFC 11.5 matches Ultimate Ultimate 1996 by subtitle and year",
			query:    "UFC 11.5: Ultimate Ultimate 2",
			year:     1996,
			event:    Event{IDEvent: "113", StrEvent: "Ultimate Ultimate 1996", DateEvent: "1996-12-07"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "fractional UFC 15.5 matches UFC Japan Ultimate Japan by subtitle and year",
			query:    "UFC 15.5: Ultimate Japan 1",
			year:     1997,
			event:    Event{IDEvent: "114", StrEvent: "UFC Japan Ultimate Japan", DateEvent: "1997-12-21"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "fractional UFC 17.5 matches UFC Ultimate Brazil by subtitle and year",
			query:    "UFC 17.5: Ultimate Brazil",
			year:     1998,
			event:    Event{IDEvent: "115", StrEvent: "UFC Ultimate Brazil", DateEvent: "1998-10-16"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:   "auxiliary prelims query rejects main card",
			query:  "UFC 300 Prelims",
			year:   2024,
			event:  Event{IDEvent: "119", StrEvent: "UFC 300 Alpha vs Beta", DateEvent: "2024-04-13"},
			wantOK: false,
		},
		{
			name:   "main card query rejects auxiliary prelims event",
			query:  "UFC 300: Alpha vs. Beta",
			year:   2024,
			event:  Event{IDEvent: "120", StrEvent: "UFC 300 Prelims", DateEvent: "2024-04-13"},
			wantOK: false,
		},
		{
			name:     "yearless fractional UFC 17.5 matches for manual search below auto-link threshold",
			query:    "UFC 17.5: Ultimate Brazil",
			year:     0,
			event:    Event{IDEvent: "121", StrEvent: "UFC Ultimate Brazil", DateEvent: "1998-10-16"},
			wantOK:   true,
			minScore: minSearchResultScore,
			maxScore: minFilePathMatchScore - 0.01,
		},
		{
			name:   "single-digit number does not match a longer one",
			query:  "Glory 7",
			event:  Event{IDEvent: "122", StrEvent: "GLORY 77", DateEvent: "2021-01-30"},
			wantOK: false,
		},
		{
			name:   "different night of the same event is another event",
			query:  "WrestleMania 40 Night 2",
			year:   2024,
			event:  Event{IDEvent: "123", StrEvent: "WrestleMania 40 Night 1", DateEvent: "2024-04-06"},
			wantOK: false,
		},
		{
			name:   "number in the alternate name counts too",
			query:  "WrestleMania 40 Night 2",
			year:   2024,
			event:  Event{IDEvent: "124", StrEvent: "WrestleMania Philadelphia", StrEventAlternate: "WrestleMania 40 Night 1", DateEvent: "2024-04-06"},
			wantOK: false,
		},
		{
			name:   "matchup on a differently numbered card is another event",
			query:  "Glory 7 Rivera vs. Carter",
			event:  Event{IDEvent: "125", StrEvent: "GLORY 77 Rivera vs Carter", DateEvent: "2021-01-30"},
			wantOK: false,
		},
		{
			name:     "leading zero is the same number",
			query:    "Formula 1 Round 05 Monaco Grand Prix",
			year:     2024,
			event:    Event{IDEvent: "126", StrEvent: "Formula 1 Round 5 Monaco Grand Prix", DateEvent: "2024-05-26"},
			wantOK:   true,
			minScore: 0.80,
		},
		{
			name:     "single letter tells series apart",
			query:    "Formula E Monaco",
			year:     2024,
			event:    Event{IDEvent: "127", StrEvent: "Formula 1 Monaco Grand Prix", DateEvent: "2024-05-26"},
			wantOK:   true,
			maxScore: minFilePathMatchScore - 0.01,
		},
		{
			name:     "same words never outrank the exact title",
			query:    "The Masters Final",
			year:     2024,
			event:    Event{IDEvent: "128", StrEvent: "Final of the Masters", DateEvent: "2024-04-14"},
			wantOK:   true,
			minScore: minFilePathMatchScore,
			maxScore: 0.98,
		},
		{
			name:     "missing number is no conflict",
			query:    "UFC on FX Rivera vs. Carter 2",
			year:     2024,
			event:    Event{IDEvent: "129", StrEvent: "UFC on FX 4 Rivera vs Carter", DateEvent: "2024-04-14"},
			wantOK:   true,
			minScore: minFilePathMatchScore,
		},
		{
			name:     "accents and dotless i match their ASCII spelling",
			query:    "Yılmaz vs. Álvarez",
			year:     2024,
			event:    Event{IDEvent: "130", StrEvent: "Yilmaz vs Alvarez", DateEvent: "2024-04-14"},
			wantOK:   true,
			minScore: 0.95,
		},
		{
			name:     "initial does not hide a shared surname",
			query:    "J. Rivera vs. Carter",
			year:     2024,
			event:    Event{IDEvent: "132", StrEvent: "Jake Rivera vs Sam Carter", DateEvent: "2024-04-14"},
			wantOK:   true,
			minScore: minFilePathMatchScore,
		},
		{
			name:     "different years in the titles are judged by date",
			query:    "Desert Rally 2024 Prologue",
			year:     2024,
			event:    Event{IDEvent: "133", StrEvent: "Desert Rally 2025 Prologue", DateEvent: "2024-12-30"},
			wantOK:   true,
			minScore: minSearchResultScore,
		},
		{
			name:     "surname before a first-fight number",
			query:    "Rivera vs. Carter 1",
			year:     2024,
			event:    Event{IDEvent: "134", StrEvent: "Alex Rivera vs Sam Carter", DateEvent: "2024-05-18"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "surname before a rematch number and a broadcast word",
			query:    "Rivera vs. Carter 2 PPV",
			year:     2024,
			event:    Event{IDEvent: "135", StrEvent: "Alex Rivera vs Sam Carter 2", DateEvent: "2024-12-21"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "unrelated number in the alternate name is ignored",
			query:    "WrestleMania 40 Night 2",
			year:     2024,
			event:    Event{IDEvent: "136", StrEvent: "WWE WrestleMania 40 Night 2", StrEventAlternate: "WWE Event 5", DateEvent: "2024-04-07"},
			wantOK:   true,
			minScore: 0.90,
		},
		{
			name:     "number the event leaves out is no conflict",
			query:    "WWE WrestleMania 40 Night 2 Philadelphia",
			year:     2024,
			event:    Event{IDEvent: "138", StrEvent: "WWE WrestleMania 40 Philadelphia", DateEvent: "2024-04-07"},
			wantOK:   true,
			minScore: minFilePathMatchScore,
		},
		{
			name:   "number repeated in the title still differs",
			query:  "Formula 1 Bahrain Race 2",
			year:   2024,
			event:  Event{IDEvent: "137", StrEvent: "Formula 1 Bahrain Race 1", DateEvent: "2024-03-02"},
			wantOK: false,
		},
		{
			name:   "UFC on ESPN+ is not UFC on ESPN",
			query:  "UFC on ESPN+ 8",
			year:   2020,
			event:  Event{IDEvent: "131", StrEvent: "UFC on ESPN 8 Rivera vs Carter", DateEvent: "2020-05-16"},
			wantOK: false,
		},
		{
			name:   "fractional UFC 7.5 rejects wrong year unnumbered special",
			query:  "UFC 7.5: The Ultimate Ultimate",
			year:   1995,
			event:  Event{IDEvent: "116", StrEvent: "Ultimate Ultimate 1996", DateEvent: "1996-12-07"},
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			query := parseTitle(tt.query)
			score, ok := scoreEventMatch(&query, tt.year, newMatchEvent(tt.event))
			if ok != tt.wantOK {
				t.Fatalf("scoreEventMatch() ok = %v (score=%.3f), want %v", ok, score, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if tt.minScore > 0 && score < tt.minScore {
				t.Fatalf("score = %.3f, want >= %.3f", score, tt.minScore)
			}
			if tt.maxScore > 0 && score > tt.maxScore {
				t.Fatalf("score = %.3f, want <= %.3f", score, tt.maxScore)
			}
		})
	}
}

func TestTitleNumberedCard(t *testing.T) {
	t.Parallel()

	for title, want := range map[string]struct{ card, written string }{
		"UFC 300: Alpha vs. Beta":     {"UFC 300", "UFC 300"},
		"ufc.300.4K":                  {"UFC 300", "UFC 300"},
		"UFC 300.2024":                {"UFC 300", "UFC 300"},
		"UFC 17.5 Ultimate Brazil":    {"UFC 17.5", "UFC 17.5"},
		"UFC Fight Night 240":         {"UFC Fight Night 240", "UFC Fight Night 240"},
		"Replay of ONE 170 in full":   {"ONE 170", "ONE 170"},
		"KSW II":                      {"KSW 2", ""},
		"UFC Fight Night Alpha":       {"", ""},
		"UFC 300th Anniversary":       {"", ""},
		"Everyone 5":                  {"", ""},
		"Formula One 2024":            {"", ""},
		"UFC on ESPN+ 8":              {"UFC on ESPN Plus 8", "UFC on ESPN Plus 8"},
		"Marcus Vega vs Ivan Novak 2": {"", ""},
	} {
		got := parseTitle(title)
		for _, c := range []struct {
			name string
			card numberedCard
			want string
		}{{"card", got.card, want.card}, {"writtenCard()", got.writtenCard(), want.written}} {
			if s := strings.TrimSpace(c.card.String()); s != c.want {
				t.Errorf("parseTitle(%q).%s = %q, want %q", title, c.name, s, c.want)
			}
		}
	}
}

func TestTitleAuxiliary(t *testing.T) {
	t.Parallel()

	for title, want := range map[string]bool{
		"UFC 300 Prelims":                  true,
		"UFC.300.Early.Prelim":             true,
		"UFC 300 Weigh-Ins":                true,
		"UFC 300 Weighin":                  true,
		"UFC 300 Preliminary Card":         true,
		"UFC 300 Post-Fight Show":          true,
		"UFC 300 - Behind the Scenes":      true,
		"UFC 300's Promo's":                true,
		"UFC 300 'Weigh In'":               true,
		"UFC 300 Early 'Behind the Scenes": true,
		"UFC 300 [Prelims]":                false,
		"UFC 300 Preliminary":              false,
		"Behind the Mask":                  false,
		"UFC Fight Night Alpha vs. Beta":   false,
		"Fight of the Conference Pressed":  false,
		"":                                 false,
	} {
		if got := isAuxiliaryEvent(title); got != want {
			t.Errorf("isAuxiliaryEvent(%q) = %v, want %v", title, got, want)
		}
	}
}

func TestCutReleaseTags(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"UFC.300.1080p.WEB-DL":     "UFC.300",
		"UFC 300 WEB DL":           "UFC 300",
		"UFC.300.Blu-Ray.x264":     "UFC.300",
		"UFC_300_H.264":            "UFC_300",
		"UFC 300 H 264":            "UFC 300 H 264",
		"UFC on ESPN 65 Web Extra": "UFC on ESPN 65 Web Extra",
		"UFC 300 Internally":       "UFC 300 Internally",
		"1080p UFC 300 720p":       "1080p UFC 300 720p",
		"web":                      "web",
		"":                         "",
	} {
		if got := cutReleaseTags(in); got != want {
			t.Errorf("cutReleaseTags(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildSearchQueries(t *testing.T) {
	t.Parallel()

	ufc := buildSearchQueries(parseTitle("UFC Fight Night 240: Cortes-Acosta vs. Walker"), "2026")
	if len(ufc) < 2 {
		t.Fatalf("ufc queries = %+v, want >= 2", ufc)
	}
	if ufc[0].Query != "UFC Fight Night 240" || ufc[0].Season != "2026" {
		t.Fatalf("ufc[0] = %+v, want prefix + season", ufc[0])
	}
	if ufc[1].Query != "UFC Fight Night 240" || ufc[1].Season != "" {
		t.Fatalf("ufc[1] = %+v, want unseasoned prefix second", ufc[1])
	}

	boxing := buildSearchQueries(parseTitle("Marcus Vega vs. Ivan Novak II"), "2025")
	if len(boxing) < 3 {
		t.Fatalf("boxing queries = %+v, want >= 3", boxing)
	}
	if boxing[0].Query != "Marcus Vega vs Ivan Novak 2" || boxing[0].Season != "2025" {
		t.Fatalf("boxing[0] = %+v, want normalized arabic + season", boxing[0])
	}
	if boxing[1].Query != "marcus vega vs ivan novak" || boxing[1].Season != "2025" {
		t.Fatalf("boxing[1] = %+v, want sequel-stripped + season", boxing[1])
	}

	// The title as written comes first with and without a year.
	var yearless []string
	for _, q := range buildSearchQueries(parseTitle("Marcus Vega vs. Iván Novak"), "") {
		yearless = append(yearless, q.Query)
	}
	if want := []string{"Marcus Vega vs Ivan Novak", "ivan novak vs marcus vega", "Marcus Vega vs Iván Novak", "vega vs novak"}; !slices.Equal(yearless, want) {
		t.Fatalf("yearless queries = %q, want %q", yearless, want)
	}

	frac := buildSearchQueries(parseTitle("UFC 7.5: The Ultimate Ultimate"), "1995")
	if len(frac) < 2 || frac[0].Query != "Ultimate Ultimate" || frac[0].Season != "1995" || frac[1].Query != "UFC 7.5" || frac[1].Season != "1995" {
		t.Fatalf("fractional queries = %+v, want cleaned subtitle then prefix", frac)
	}

	fracJapan := buildSearchQueries(parseTitle("UFC 15.5: Ultimate Japan 1"), "1997")
	if len(fracJapan) < 2 || fracJapan[0].Query != "Ultimate Japan" || fracJapan[0].Season != "1997" {
		t.Fatalf("fractional Japan queries = %+v, want cleaned subtitle", fracJapan)
	}
}
