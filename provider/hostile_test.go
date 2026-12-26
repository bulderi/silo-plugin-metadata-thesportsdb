package provider

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These tests feed the plugin answers that TheSportsDB would never send, to
// prove that one bad response cannot exhaust the host's memory or CPU.

func TestDecodeListRejectsTooManyItems(t *testing.T) {
	t.Parallel()

	for name, item := range map[string]string{"objects": "{}", "nulls": "null"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := []byte(`{"events":[` + strings.Repeat(item+",", 500_000) + item + `]}`)
			events, err := decodeList[Event](body, "events")
			if !errors.Is(err, ErrUnusableAnswer) {
				t.Fatalf("decodeList() = %d items, err %v; want ErrUnusableAnswer", len(events), err)
			}
		})
	}
}

func TestDecodeListAcceptsLongRealisticList(t *testing.T) {
	t.Parallel()

	// Commas and brackets inside text must not count as items.
	item := `{"idEvent":"1","strEvent":"A, \"B\", [C], {D}, \\"},`
	body := []byte(`{"events":[` + strings.Repeat(item, 9_999) + `{"idEvent":"2"}]}`)
	events, err := decodeList[Event](body, "events")
	if err != nil || len(events) != 10_000 || events[9_999].IDEvent != "2" {
		t.Fatalf("decodeList() = %d items, err %v; want 10000 items", len(events), err)
	}
}

func TestLeagueAlternateNamesAreBounded(t *testing.T) {
	t.Parallel()

	league := LeagueSummary{IDLeague: "1", StrLeague: "League", StrLeagueAlternate: "First," + strings.Repeat("a,", 500_000)}
	if got := len(newMatchLeague(league).names); got > 1000 {
		t.Errorf("newMatchLeague() kept %d names, want a bounded number", got)
	}
	res, ok := leagueSummaryToSearchResult(league)
	if !ok || len(res.TitleAliases) > 1000 {
		t.Errorf("leagueSummaryToSearchResult() kept %d aliases, want a bounded number", len(res.TitleAliases))
	}
	if len(res.TitleAliases) == 0 || res.TitleAliases[0].Title != "First" {
		t.Errorf("first alias missing from %d aliases", len(res.TitleAliases))
	}
}

func TestParseTitleHandlesHugeTitleInLinearTime(t *testing.T) {
	t.Parallel()

	const words = 200_000
	var b strings.Builder
	for i := range words {
		b.WriteString("w" + strconv.Itoa(i) + " ")
	}
	b.WriteString("w0 w1")

	start := time.Now()
	title := parseTitle(b.String())
	// Comparing every pair of words takes over 20 seconds; a linear pass takes
	// well under one, even with the race detector.
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("parseTitle(%d words) took %s", words, took)
	}
	if len(title.tokens) != words {
		t.Errorf("parseTitle() kept %d distinct tokens, want %d", len(title.tokens), words)
	}
}

func TestDistinctKeepsFirstOccurrenceForShortAndLongLists(t *testing.T) {
	t.Parallel()

	for _, n := range []int{0, 1, 10, 1000} {
		var in, want []string
		for i := range n {
			want = append(want, strconv.Itoa(i))
			in = append(in, strconv.Itoa(i), strconv.Itoa(i/2))
		}
		if got := distinct(in); !slices.Equal(got, want) {
			t.Errorf("distinct() of %d words = %v, want %v", n, got, want)
		}
	}
}

// PostgreSQL stores neither NUL nor year 0, and one refused value fails Silo's
// write of the whole title.
func TestValuesSiloCannotStoreAreDropped(t *testing.T) {
	t.Parallel()

	events, err := decodeList[Event]([]byte(`{"events":[{"idEvent":"1","strEvent":"UFC\u0000 1","dateEvent":"0000-01-01"}]}`), "events")
	if err != nil || len(events) != 1 {
		t.Fatalf("decodeList() = %d items, err %v", len(events), err)
	}
	meta := eventToMetadataResult(events[0], DefaultConfig())
	if strings.ContainsRune(meta.Title, 0) || meta.ReleaseDate != "" {
		t.Errorf("title %q, release date %q", meta.Title, meta.ReleaseDate)
	}
}

func TestErrorTextIsBounded(t *testing.T) {
	t.Parallel()

	if got := len(sanitizeHTTPError(errors.New(strings.Repeat("å", 5000)), FreeAPIKey)); got > 600 {
		t.Errorf("sanitizeHTTPError() returned %d bytes, want at most 600", got)
	}
}
