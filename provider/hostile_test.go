package provider

import (
	"errors"
	"strings"
	"testing"
)

// These tests feed the plugin answers that TheSportsDB would never send, to
// prove that one bad response cannot exhaust the host.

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
