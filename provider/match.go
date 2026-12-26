package provider

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const (
	// minSearchResultScore filters irrelevant noise from Search results.
	minSearchResultScore = 0.55
	// minFilePathMatchScore requires high confidence before auto-linking a
	// TMDB/IMDb movie from its file path.
	minFilePathMatchScore = 0.80
	// earlyStopScore stops issuing additional fallback searchevents requests
	// once a clear match is already in hand.
	earlyStopScore = 0.90
	// maxAlternateNames is far above what any league lists.
	maxAlternateNames = 100
)

// matchEvent is an event with the derived values that scoring compares.
type matchEvent struct {
	Event
	title     eventTitle
	alternate normalizedText
	year      int
}

func newMatchEvent(ev Event) *matchEvent {
	return &matchEvent{
		Event:     ev,
		title:     parseTitle(ev.StrEvent),
		alternate: normalizeText(ev.StrEventAlternate),
		year:      eventYear(ev),
	}
}

type scoredEvent struct {
	event *matchEvent
	score float64
}

var matchStopWords = map[string]bool{
	"a":     true,
	"the":   true,
	"of":    true,
	"and":   true,
	"vs":    true,
	"in":    true,
	"on":    true,
	"at":    true,
	"for":   true,
	"live":  true,
	"ppv":   true,
	"event": true,
	"main":  true,
	"card":  true,
	"fight": true,
	"night": true,
	"jr":    true,
	"sr":    true,
}

// rankEventMatches scores and deduplicates candidate events against query and
// year, returning those meeting minScore ordered best-first.
func rankEventMatches(query eventTitle, year int, candidates []*matchEvent, minScore float64) []scoredEvent {
	bestByID := make(map[string]scoredEvent)
	for _, ev := range candidates {
		score, ok := scoreEventMatch(&query, year, ev)
		if !ok || score < minScore {
			continue
		}
		id := strings.TrimSpace(ev.IDEvent)
		if !isDigitsOnly(id) {
			continue
		}
		if prev, exists := bestByID[id]; !exists || score > prev.score {
			bestByID[id] = scoredEvent{event: ev, score: score}
		}
	}

	return slices.SortedFunc(maps.Values(bestByID), func(a, b scoredEvent) int {
		// Tie-break: prefer richer artwork, then newer dates, then stable ID order.
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(eventArtworkRichness(b.event.Event), eventArtworkRichness(a.event.Event)),
			cmp.Compare(b.event.DateEvent, a.event.DateEvent),
			cmp.Compare(strings.TrimSpace(a.event.IDEvent), strings.TrimSpace(b.event.IDEvent)),
		)
	})
}

// scoreEventMatch computes a [0, 1] confidence score for matching a query title
// (and optional year) to a TheSportsDB event.
func scoreEventMatch(q *eventTitle, queryYear int, ev *matchEvent) (float64, bool) {
	e := &ev.title
	if q.text == "" || e.text == "" || q.auxiliary != e.auxiliary {
		return 0, false
	}

	yearBonus := 0.0
	if queryYear > 0 && ev.year > 0 {
		switch queryYear - ev.year {
		case 0:
			yearBonus = 0.05
		case 1, -1:
			yearBonus = -0.08
		default:
			return 0, false
		}
	}

	// Hard guard on numbered promotion events: UFC 334 must never match UFC 335
	// or UFC Fight Night 334.
	qNumbered, eNumbered := q.card != numberedCard{}, e.card != numberedCard{}
	if qNumbered && eNumbered && q.card != e.card {
		return 0, false
	}

	// Exact normalized title match (also check alternate event title if set).
	if q.text == e.text || q.text == ev.alternate.text {
		return clampScore(0.97 + yearBonus), true
	}

	qHasVS, eHasVS := q.matchup.left.name != "", e.matchup.left.name != ""

	// Exact numbered promotion + number match (e.g. "UFC 334" or
	// "UFC Fight Night 293 Cortes Acosta vs Walker").
	if qNumbered && eNumbered {
		score := 0.90 + yearBonus
		if qHasVS && eHasVS {
			leftOK, rightOK := matchupSidesOverlap(&q.matchup, &e.matchup)
			switch {
			case leftOK && rightOK:
				score += 0.08
			case leftOK || rightOK:
				// One fighter may have changed on short notice; still the same numbered card.
				score += 0.02
			default:
				// Completely different fighters on a numbered event without year confirmation.
				if queryYear == 0 || ev.year != queryYear {
					score -= 0.15
				}
			}
		} else if !qHasVS {
			// Query was just "UFC 334" or "UFC Fight Night 293" (e.g. folder name).
			score += 0.03
		}
		return clampScore(score), true
	}

	// Unnumbered vs-matchup (Boxing, unnumbered UFC Fight Night, etc.).
	if qHasVS {
		if !eHasVS {
			return 0, false
		}
		leftOK, rightOK := matchupSidesOverlap(&q.matchup, &e.matchup)
		if !leftOK || !rightOK || numbersDiffer(q.matchup.names(), e.matchup.names()) {
			// Both fighters must match — prevents "Jake Paul vs Mike Tyson" from
			// matching "Jake Paul vs Cedric Doumbe" — on the same card, so "Glory 7
			// A vs B" is not "Glory 77 A vs B".
			return 0, false
		}
		score := 0.84 + yearBonus
		if q.matchup.sequel != "" || e.matchup.sequel != "" {
			switch {
			case q.matchup.sequel == e.matchup.sequel:
				score += 0.06
			case queryYear > 0 && ev.year == queryYear:
				// Exact year confirms which fight in a series when one side omitted "2".
				score -= 0.02
			default:
				// Ambiguous rematch without year confirmation.
				score -= 0.22
			}
		}
		// Add token similarity boost for full-name agreement.
		score += 0.10 * tokenSimilarity(q.tokens, e.tokens)
		return clampScore(score), true
	}

	// If query had a numbered prefix (e.g. "UFC 334") that the candidate lacks
	// entirely, normally reject it so random events cannot match. Fractional
	// specials (e.g. "UFC 7.5: The Ultimate Ultimate" -> "Ultimate Ultimate 1995",
	// "UFC 17.5: Ultimate Brazil" -> "UFC Ultimate Brazil") are omitted on
	// TheSportsDB, so allow an exact-year subtitle match when the candidate has
	// no conflicting event number.
	if qNumbered {
		if q.card.isFractional() && (queryYear == 0 || ev.year == queryYear) {
			return scoreFractionalSubtitleMatch(q, e, queryYear)
		}
		return 0, false
	}

	// General sporting event (e.g. "Formula 1 Monaco Grand Prix"). A number tells
	// "Night 1" from "Night 2", so other words cannot outweigh a different one.
	if numbersDiffer(q.text, e.text) {
		return 0, false
	}
	sim := tokenSimilarity(q.tokens, e.tokens)
	if !numbersDiffer(q.text, ev.alternate.text) {
		sim = max(sim, tokenSimilarity(q.tokens, ev.alternate.tokens))
	}
	if sim < 0.50 {
		return 0, false
	}
	// Sharing every word is weaker evidence than the exact title above.
	return clampScore(min(sim, 0.92) + yearBonus), true
}

// numbersDiffer reports whether each title has a number that the other lacks. A
// number on one side only is no conflict: TheSportsDB leaves some out.
func numbersDiffer(a, b string) bool {
	left, right := titleNumbers(a), titleNumbers(b)
	left = slices.DeleteFunc(left, func(number string) bool {
		i := slices.Index(right, number)
		if i >= 0 {
			right = slices.Delete(right, i, i+1)
		}
		return i >= 0
	})
	return len(left) > 0 && len(right) > 0
}

// titleNumbers returns the numbers in text, repeats included, without leading
// zeros. It leaves out years, which are compared by date instead.
func titleNumbers(text string) []string {
	var numbers []string
	for _, word := range strings.Fields(text) {
		if isDigit(word[0]) && !isYear(word) {
			numbers = append(numbers, strings.TrimLeft(word, "0"))
		}
	}
	return numbers
}

func scoreFractionalSubtitleMatch(q, e *eventTitle, year int) (float64, bool) {
	drop := append(strings.Fields(strings.ToLower(q.card.promotion)), "1", "2", "3")
	if year > 0 {
		drop = append(drop, strconv.Itoa(year))
	}
	sub := subtitleTokens(stripNumberedCard(q.text, q.card), drop)
	cand := subtitleTokens(e.text, drop)
	sim := tokenSimilarity(sub, cand)
	if sim < 0.75 {
		return 0, false
	}
	// Year-confirmed specials clear minFilePathMatchScore (0.80); yearless
	// queries stay between minSearchResultScore (0.55) and 0.80 so manual
	// Search works without auto-linking ambiguous specials.
	if year == 0 {
		return clampScore(0.65 + 0.10*sim), true
	}
	return clampScore(0.85 + 0.10*sim), true
}

// subtitleTokens returns the distinct significant words of text without drop.
func subtitleTokens(text string, drop []string) []string {
	fields := slices.DeleteFunc(strings.Fields(text), func(f string) bool { return slices.Contains(drop, f) })
	return distinct(significantTokens(strings.Join(fields, " ")))
}

// matchupSidesOverlap checks whether both sides of q match the two sides of e
// in either order (A~X && B~Y, or A~Y && B~X).
func matchupSidesOverlap(q, e *matchup) (bool, bool) {
	directL := fighterMatches(q.left.tokens, e.left.tokens)
	directR := fighterMatches(q.right.tokens, e.right.tokens)
	if directL && directR {
		return true, true
	}
	swappedL := fighterMatches(q.left.tokens, e.right.tokens)
	swappedR := fighterMatches(q.right.tokens, e.left.tokens)
	if swappedL && swappedR {
		return true, true
	}
	return directL || swappedL, directR || swappedR
}

func fighterMatches(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	// Surname-only query or candidate (e.g. "Fury" vs "Tyson Fury").
	sameSurname := a[len(a)-1] == b[len(b)-1]
	if len(a) == 1 || len(b) == 1 {
		return sameSurname
	}
	inB := func(tok string) bool { return slices.Contains(b, tok) }
	// When both sides include given + family names, require surname agreement
	// plus at least one other overlapping token so siblings (e.g. "Tyson Fury"
	// vs "Tommy Fury", "Jake Paul" vs "Logan Paul") do not collide.
	if sameSurname {
		return slices.ContainsFunc(a[:len(a)-1], inB)
	}
	matched := 0
	for _, tok := range a {
		if inB(tok) {
			matched++
		}
	}
	return matched > 0 && matched == min(len(a), len(b))
}

// significantTokens returns the words of s that tell titles apart, or all of
// them when none does. Single characters count: "Night 2", "Formula E".
func significantTokens(s string) []string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if !matchStopWords[f] {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return fields
	}
	return out
}

// nameTokens is significantTokens for a fighter's name, without initials and
// stray digits, since matching goes by the last word.
func nameTokens(name string) []string {
	tokens := significantTokens(name)
	full := slices.DeleteFunc(slices.Clone(tokens), func(tok string) bool { return len(tok) == 1 })
	if len(full) == 0 {
		return tokens
	}
	return full
}

// distinct removes repeated tokens in place. A linear scan beats a set for real
// titles; the set keeps absurdly long ones from taking quadratic time.
func distinct(tokens []string) []string {
	if len(tokens) > 64 {
		seen := make(map[string]bool, len(tokens))
		return slices.DeleteFunc(tokens, func(tok string) bool {
			repeated := seen[tok]
			seen[tok] = true
			return repeated
		})
	}
	out := tokens[:0]
	for _, tok := range tokens {
		if !slices.Contains(out, tok) {
			out = append(out, tok)
		}
	}
	return out
}

// tokenSimilarity blends query coverage with Jaccard similarity over two lists
// of distinct tokens.
func tokenSimilarity(a, b []string) float64 {
	inter := 0
	for _, tok := range a {
		if slices.Contains(b, tok) {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	coverage := float64(inter) / float64(len(a))
	jaccard := float64(inter) / float64(len(a)+len(b)-inter)
	return 0.6*coverage + 0.4*jaccard
}

func eventYear(ev Event) int {
	for _, raw := range []string{ev.DateEventLocal, ev.DateEvent, ev.StrSeason} {
		raw = strings.TrimSpace(raw)
		if len(raw) >= 4 {
			if y, err := strconv.Atoi(raw[:4]); err == nil && y >= 1900 && y <= 2099 {
				return y
			}
		}
	}
	return 0
}

func eventArtworkRichness(ev Event) int {
	n := 0
	if strings.TrimSpace(ev.StrPoster) != "" {
		n += 3
	}
	if strings.TrimSpace(ev.StrFanart) != "" {
		n += 2
	}
	if strings.TrimSpace(ev.StrThumb) != "" {
		n++
	}
	if strings.TrimSpace(ev.StrDescriptionEN) != "" {
		n += 2
	}
	return n
}

func clampScore(s float64) float64 {
	return min(max(s, 0), 1)
}

// matchLeague is a league with its normalized primary and alternate names.
type matchLeague struct {
	LeagueSummary
	names []normalizedText
}

func newMatchLeague(l LeagueSummary) matchLeague {
	m := matchLeague{LeagueSummary: l, names: []normalizedText{normalizeText(l.StrLeague)}}
	for _, alt := range alternateNames(l.StrLeagueAlternate) {
		m.names = append(m.names, normalizeText(alt))
	}
	return m
}

// alternateNames splits a league's comma-separated alternate names, keeping at
// most maxAlternateNames.
func alternateNames(csv string) []string {
	names := strings.SplitN(csv, ",", maxAlternateNames+1)
	return names[:min(len(names), maxAlternateNames)]
}

func rankLeagueMatches(query string, leagues []matchLeague, limit int) []LeagueSummary {
	type scoredLeague struct {
		league *matchLeague
		score  float64
	}
	q := normalizeText(query)
	if q.text == "" {
		return nil
	}
	var scored []scoredLeague
	for i := range leagues {
		l := &leagues[i]
		best := 0.0
		for _, name := range l.names {
			best = max(best, scoreLeagueName(q, name))
		}
		if best >= 0.55 && isDigitsOnly(strings.TrimSpace(l.IDLeague)) {
			scored = append(scored, scoredLeague{league: l, score: best})
		}
	}
	slices.SortStableFunc(scored, func(a, b scoredLeague) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.league.StrLeague, b.league.StrLeague))
	})
	out := make([]LeagueSummary, min(len(scored), limit))
	for i := range out {
		out[i] = scored[i].league.LeagueSummary
	}
	return out
}

func scoreLeagueName(q, name normalizedText) float64 {
	switch {
	case name.text == "":
		return 0
	case q.text == name.text:
		return 1
	case hasWordPrefix(name.text, q.text) || hasWordPrefix(q.text, name.text):
		return 0.85
	default:
		return tokenSimilarity(q.tokens, name.tokens)
	}
}

func hasWordPrefix(s, prefix string) bool {
	return len(s) > len(prefix) && s[len(prefix)] == ' ' && strings.HasPrefix(s, prefix)
}
