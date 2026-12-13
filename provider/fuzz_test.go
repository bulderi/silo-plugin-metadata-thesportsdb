package provider

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"
)

func FuzzEventNormalizationAndMatching(f *testing.F) {
	f.Add("UFC 327: Procházka vs. Ulberg", "UFC 327 Prochazka vs Ulberg", "/media/sports/UFC 327 (2026)/UFC.327.2026.1080p.mkv", 2026)
	f.Add("UFC 7.5: The Ultimate Ultimate", "Ultimate Ultimate 1995", "/media/sports/UFC 7.5 - The Ultimate Ultimate/UFC.7.5.1995.mkv", 1995)
	f.Add("Marcus Vega vs. Ivan Novak II", "Ivan Novak vs Marcus Vega 2", `C:\Sports\Marcus.Vega.vs.Ivan.Novak.II.2025.WEB-DL.mp4`, 2025)
	f.Add("UFC Fight Night: Cortes-Acosta vs. Walker", "UFC Fight Night 240 Cortes Acosta vs Walker", "/media/sports/UFC 300 Prelims (2024)/Prelims.mkv", 2026)
	f.Add("  \u212aSW 10 Main Event", "KSW 10 Main Event", "///", 0)
	f.Add("\u0130stanbul Boxing 2026 [1080p]", "Istanbul Boxing", ".mkv", -1)
	f.Add("", "", "", math.MaxInt32)

	f.Fuzz(func(t *testing.T, query, candidate, filePath string, year int) {
		_, _, _ = parseEventFromFilePath(filePath)
		_ = normalizeComparable(query)
		_ = buildSearchQueries(query, year)
		if np, ok := extractNumberedPrefix(query); ok {
			_ = stripNumberedPrefix(query, np)
			_ = stripNumberedPrefix("  "+query, np)
		}
		_, _ = splitMatchup(query)

		ev := Event{
			IDEvent:           "100300",
			StrEvent:          candidate,
			StrEventAlternate: filePath,
			DateEvent:         "2025-06-15",
		}
		if score, ok := scoreEventMatch(query, year, ev); ok {
			if math.IsNaN(score) || score < 0 || score > 1 {
				t.Fatalf("scoreEventMatch(%q, %d, %q) = %v, want [0,1]", query, year, candidate, score)
			}
		}
		_ = rankEventMatches(query, year, []Event{ev}, minSearchResultScore)
		_ = rankLeagueMatches(query, []LeagueSummary{
			{IDLeague: "4443", StrLeague: candidate, StrLeagueAlternate: filePath},
		}, 5)
	})
}

func FuzzSanitizeArtworkURLAndYouTube(f *testing.F) {
	f.Add("https://r2.thesportsdb.com/images/media/event/poster/ufc300.jpg", "UFC 300")
	f.Add("http://www.thesportsdb.com/images/media/league/badge/ufc.png", "UFC")
	f.Add("https://.thesportsdb.com/images/a.jpg", "Bad host")
	f.Add("https://a..thesportsdb.com/images/a.jpg", "Empty label")
	f.Add("https://r2.thesportsdb.com:8443/images/a.jpg", "Custom port")
	f.Add("https://user:pass@r2.thesportsdb.com/images/a.jpg", "Userinfo")
	f.Add("https://r2.thesportsdb.com.evil.example/images/a.jpg", "Suffix spoof")
	f.Add("https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Highlight")
	f.Add("https://youtu.be/abcDEF12345?t=10", "Clip")
	f.Add("https://m.youtube.com/shorts/abcDEF12345/extra", "Short")
	f.Add("javascript://www.youtube.com/watch?v=dQw4w9WgXcQ", "Bad scheme")
	f.Add("ftp://youtu.be/abcDEF12345", "FTP scheme")
	f.Add("file:///etc/passwd", "File URL")
	f.Add("", "")

	f.Fuzz(func(t *testing.T, rawURL, title string) {
		if got := SanitizeArtworkURL(rawURL); got != "" {
			u, err := url.Parse(got)
			if err != nil {
				t.Fatalf("SanitizeArtworkURL(%q) produced unparseable URL %q: %v", rawURL, got, err)
			}
			if u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Opaque != "" || !isTheSportsDBHost(u.Hostname()) {
				t.Fatalf("SanitizeArtworkURL(%q) = %q violates host/scheme/port/userinfo invariants", rawURL, got)
			}
			if again := SanitizeArtworkURL(got); again != got {
				t.Fatalf("SanitizeArtworkURL is not idempotent: %q -> %q", got, again)
			}
		}

		if vid, ok := parseYouTubeVideo(rawURL, title); ok {
			if vid.Site != "youtube" || vid.ProviderKey != "youtube:"+vid.SiteKey {
				t.Fatalf("parseYouTubeVideo(%q) = %+v, invalid site/key", rawURL, vid)
			}
			if len(vid.SiteKey) < 6 || len(vid.SiteKey) > 32 {
				t.Fatalf("parseYouTubeVideo(%q) SiteKey length = %d, want [6,32]", rawURL, len(vid.SiteKey))
			}
			for i := 0; i < len(vid.SiteKey); i++ {
				ch := vid.SiteKey[i]
				if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '-' && ch != '_' {
					t.Fatalf("parseYouTubeVideo(%q) SiteKey %q has illegal char %q", rawURL, vid.SiteKey, ch)
				}
			}
		}
	})
}

func FuzzDecodeList(f *testing.F) {
	f.Add([]byte(`{"event":[{"idEvent":"100300","strEvent":"UFC 300 Alpha vs Beta"}]}`))
	f.Add([]byte(`{"events":null}`))
	f.Add([]byte(`{"event":"no data found"}`))
	f.Add([]byte(`{"message":"Invalid API key"}`))
	f.Add([]byte(`<html>bad gateway</html>`))
	f.Add([]byte(`{"events":[1,2,3]}`))
	f.Add([]byte(`{"leagues":[{"idLeague":"4443","strLeague":"UFC"}]}`))
	f.Add([]byte(`{"seasons":[{"strSeason":"2025"}]}`))

	f.Fuzz(func(t *testing.T, body []byte) {
		_, _ = decodeList[Event](body, "event")
		_, _ = decodeList[Event](body, "events")
		_, _ = decodeList[League](body, "leagues")
		_, _ = decodeList[LeagueSummary](body, "leagues")
		_, _ = decodeList[SeasonEntry](body, "seasons")
	})
}

func FuzzParseRetryAfter(f *testing.F) {
	f.Add("30")
	f.Add("9223372037")
	f.Add("9223372036854775807")
	f.Add("0")
	f.Add("-5")
	f.Add("Wed, 21 Oct 2099 07:28:00 GMT")
	f.Add("Mon, 01 Jan 2020 00:00:00 GMT")
	f.Add("invalid")
	f.Add("")

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	f.Fuzz(func(t *testing.T, retryHeader string) {
		d := parseRetryAfter(retryHeader, now, minRateLimitPause, defaultRateLimitPause)
		if d <= 0 || d > maxRateLimitPause {
			t.Fatalf("parseRetryAfter(%q) = %s, want (0, %s]", retryHeader, d, maxRateLimitPause)
		}
	})
}

func FuzzSanitizeHTTPError(f *testing.F) {
	f.Add("custom-key-0001")
	f.Add("key%with/slash+plus space")
	f.Add("123")
	f.Add("sample-secret-token")
	f.Add("")
	f.Add("key%%25/abc?x=1#frag")

	f.Fuzz(func(t *testing.T, apiKey string) {
		pathEsc := url.PathEscape(apiKey)
		queryEsc := url.QueryEscape(apiKey)
		nested := &url.Error{
			Op:  "Get",
			URL: "https://www.thesportsdb.com/api/v1/json/" + pathEsc + "/lookupevent.php",
			Err: &url.Error{
				Op:  "Get",
				URL: "https://www.thesportsdb.com/api/v1/json/" + pathEsc + "/next",
				Err: fmt.Errorf("request failed: path=%s query=%s raw=%s", pathEsc, queryEsc, apiKey),
			},
		}
		got := sanitizeHTTPError(nested, apiKey)

		// Verify custom keys that cannot overlap the "<redacted>" sentinel never
		// leak in raw or percent-encoded forms.
		redactedWord := "redacted"
		if apiKey != "" && apiKey != FreeAPIKey &&
			!strings.ContainsAny(apiKey, "<>") &&
			!strings.Contains(redactedWord, apiKey) {
			for _, variant := range []string{apiKey, pathEsc, queryEsc} {
				if variant != "" && !strings.Contains(redactedWord, variant) && strings.Contains(got, variant) {
					t.Fatalf("sanitizeHTTPError leaked key variant %q (key=%q) in %q", variant, apiKey, got)
				}
			}
		}
	})
}
