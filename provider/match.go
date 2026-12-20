package provider

import (
	"sort"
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
)

type scoredEvent struct {
	event Event
	score float64
}

var matchStopWords = map[string]struct{}{
	"the":   {},
	"of":    {},
	"and":   {},
	"vs":    {},
	"in":    {},
	"on":    {},
	"at":    {},
	"for":   {},
	"live":  {},
	"ppv":   {},
	"event": {},
	"main":  {},
	"card":  {},
	"fight": {},
	"night": {},
	"jr":    {},
	"sr":    {},
}

// rankEventMatches scores and deduplicates candidate events against (queryTitle,
// queryYear), returning those meeting minScore ordered best-first.
func rankEventMatches(queryTitle string, queryYear int, candidates []Event, minScore float64) []scoredEvent {
	bestByID := make(map[string]scoredEvent, len(candidates))
	for _, ev := range candidates {
		id := strings.TrimSpace(ev.IDEvent)
		if !isDigitsOnly(id) || strings.TrimSpace(ev.StrEvent) == "" {
			continue
		}
		score, ok := scoreEventMatch(queryTitle, queryYear, ev)
		if !ok || score < minScore {
			continue
		}
		if prev, exists := bestByID[id]; !exists || score > prev.score {
			bestByID[id] = scoredEvent{event: ev, score: score}
		}
	}

	ranked := make([]scoredEvent, 0, len(bestByID))
	for _, item := range bestByID {
		ranked = append(ranked, item)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		// Tie-break: prefer richer artwork, then newer dates, then stable ID order.
		ai := eventArtworkRichness(ranked[i].event)
		aj := eventArtworkRichness(ranked[j].event)
		if ai != aj {
			return ai > aj
		}
		if ranked[i].event.DateEvent != ranked[j].event.DateEvent {
			return ranked[i].event.DateEvent > ranked[j].event.DateEvent
		}
		return strings.TrimSpace(ranked[i].event.IDEvent) < strings.TrimSpace(ranked[j].event.IDEvent)
	})
	return ranked
}

// scoreEventMatch computes a [0, 1] confidence score for matching queryTitle
// (and optional queryYear) to a TheSportsDB event.
func scoreEventMatch(queryTitle string, queryYear int, ev Event) (float64, bool) {
	qComp := normalizeComparable(queryTitle)
	eComp := normalizeComparable(ev.StrEvent)
	if qComp == "" || eComp == "" {
		return 0, false
	}
	if isAuxiliaryEvent(queryTitle) != isAuxiliaryEvent(ev.StrEvent) {
		return 0, false
	}

	evYear := eventYear(ev)
	yearBonus := 0.0
	if queryYear > 0 && evYear > 0 {
		delta := absInt(queryYear - evYear)
		if delta > 1 {
			return 0, false
		}
		if delta == 0 {
			yearBonus = 0.05
		} else {
			yearBonus = -0.08
		}
	}

	qPrefix, qHasPrefix := extractNumberedPrefix(qComp)
	ePrefix, eHasPrefix := extractNumberedPrefix(eComp)

	// Hard guard on numbered promotion events: UFC 334 must never match UFC 335
	// or UFC Fight Night 334.
	if qHasPrefix && eHasPrefix {
		if qPrefix.Promotion != ePrefix.Promotion || qPrefix.Number != ePrefix.Number {
			return 0, false
		}
	}

	// Exact normalized title match (also check alternate event title if set).
	altComp := normalizeComparable(ev.StrEventAlternate)
	if qComp == eComp || (altComp != "" && qComp == altComp) {
		return clampScore(0.97 + yearBonus), true
	}

	qMatch, qHasVS := splitMatchup(qComp)
	eMatch, eHasVS := splitMatchup(eComp)

	// Exact numbered promotion + number match (e.g. "UFC 334" or
	// "UFC Fight Night 293 Cortes Acosta vs Walker").
	if qHasPrefix && eHasPrefix && qPrefix.Promotion == ePrefix.Promotion && qPrefix.Number == ePrefix.Number {
		score := 0.90 + yearBonus
		if qHasVS && eHasVS {
			leftOK, rightOK := matchupSidesOverlap(qMatch, eMatch)
			switch {
			case leftOK && rightOK:
				score += 0.08
			case leftOK || rightOK:
				// One fighter may have changed on short notice; still the same numbered card.
				score += 0.02
			default:
				// Completely different fighters on a numbered event without year confirmation.
				if queryYear == 0 || evYear != queryYear {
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
		leftOK, rightOK := matchupSidesOverlap(qMatch, eMatch)
		if !leftOK || !rightOK {
			// Both fighters must match — prevents "Jake Paul vs Mike Tyson" from
			// matching "Jake Paul vs Cedric Doumbe".
			return 0, false
		}
		score := 0.84 + yearBonus
		if qMatch.Sequel != "" || eMatch.Sequel != "" {
			switch {
			case qMatch.Sequel == eMatch.Sequel:
				score += 0.06
			case queryYear > 0 && evYear == queryYear:
				// Exact year confirms which fight in a series when one side omitted "2".
				score -= 0.02
			default:
				// Ambiguous rematch without year confirmation.
				score -= 0.22
			}
		}
		// Add token similarity boost for full-name agreement.
		sim := tokenSimilarity(qComp, eComp)
		score += 0.10 * sim
		return clampScore(score), true
	}

	// If query had a numbered prefix (e.g. "UFC 334") that the candidate lacks
	// entirely, normally reject it so random events cannot match. Fractional
	// specials (e.g. "UFC 7.5: The Ultimate Ultimate" -> "Ultimate Ultimate 1995",
	// "UFC 17.5: Ultimate Brazil" -> "UFC Ultimate Brazil") are omitted on
	// TheSportsDB, so allow an exact-year subtitle match when the candidate has
	// no conflicting event number.
	if qHasPrefix {
		if qPrefix.isFractional() && !eHasPrefix && (queryYear == 0 || evYear == queryYear) {
			if score, ok := scoreFractionalSubtitleMatch(qComp, qPrefix, eComp, queryYear); ok {
				return score, true
			}
		}
		return 0, false
	}

	// General sporting event (e.g. "Formula 1 Monaco Grand Prix").
	sim := tokenSimilarity(qComp, eComp)
	if altComp != "" {
		if altSim := tokenSimilarity(qComp, altComp); altSim > sim {
			sim = altSim
		}
	}
	if sim < 0.50 {
		return 0, false
	}
	return clampScore(sim + yearBonus), true
}

func scoreFractionalSubtitleMatch(qComp string, qPrefix numberedPrefix, eComp string, year int) (float64, bool) {
	sub := stripNumberedPrefix(qComp, qPrefix)
	if sub == "" {
		return 0, false
	}
	promoWords := strings.Fields(strings.ToLower(qPrefix.Display))
	drop := append([]string{"1", "2", "3"}, promoWords...)
	if year > 0 {
		drop = append(drop, strconv.Itoa(year))
	}

	cleanSub := stripTokens(sub, drop...)
	cleanCand := stripTokens(eComp, drop...)
	if cleanSub == "" || cleanCand == "" {
		return 0, false
	}
	sim := tokenSimilarity(cleanSub, cleanCand)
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

func stripTokens(s string, drop ...string) string {
	dropSet := make(map[string]struct{}, len(drop))
	for _, d := range drop {
		if d != "" {
			dropSet[d] = struct{}{}
		}
	}
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, skip := dropSet[f]; skip {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

// matchupSidesOverlap checks whether both sides of q match the two sides of e
// in either order (A~X && B~Y, or A~Y && B~X).
func matchupSidesOverlap(q, e matchup) (bool, bool) {
	directL := fighterMatches(q.Left, e.Left)
	directR := fighterMatches(q.Right, e.Right)
	if directL && directR {
		return true, true
	}
	swappedL := fighterMatches(q.Left, e.Right)
	swappedR := fighterMatches(q.Right, e.Left)
	if swappedL && swappedR {
		return true, true
	}
	return directL || swappedL, directR || swappedR
}

func fighterMatches(a, b string) bool {
	ta := significantTokens(a)
	tb := significantTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return false
	}
	setB := make(map[string]struct{}, len(tb))
	for _, tok := range tb {
		setB[tok] = struct{}{}
	}
	// Surname-only query or candidate (e.g. "Fury" vs "Tyson Fury").
	lastA := ta[len(ta)-1]
	lastB := tb[len(tb)-1]
	if len(ta) == 1 || len(tb) == 1 {
		return lastA == lastB
	}
	// When both sides include given + family names, require surname agreement
	// plus at least one other overlapping token so siblings (e.g. "Tyson Fury"
	// vs "Tommy Fury", "Jake Paul" vs "Logan Paul") do not collide.
	if lastA == lastB {
		for _, tok := range ta[:len(ta)-1] {
			if _, ok := setB[tok]; ok {
				return true
			}
		}
		return false
	}
	matched := 0
	for _, tok := range ta {
		if _, ok := setB[tok]; ok {
			matched++
		}
	}
	return matched > 0 && matched == min(len(ta), len(tb))
}

func significantTokens(s string) []string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if len(f) <= 1 {
			continue
		}
		if _, stop := matchStopWords[f]; stop {
			continue
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return fields
	}
	return out
}

func tokenSimilarity(a, b string) float64 {
	ta := significantTokens(a)
	tb := significantTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	setA := make(map[string]struct{}, len(ta))
	for _, t := range ta {
		setA[t] = struct{}{}
	}
	setB := make(map[string]struct{}, len(tb))
	for _, t := range tb {
		setB[t] = struct{}{}
	}
	inter := 0
	for t := range setA {
		if _, ok := setB[t]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	union := len(setA) + len(setB) - inter
	coverage := float64(inter) / float64(len(setA))
	jaccard := float64(inter) / float64(union)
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
	if s < 0 {
		return 0
	}
	if s > 1 {
		return 1
	}
	return s
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

type scoredLeague struct {
	league LeagueSummary
	score  float64
}

func rankLeagueMatches(query string, leagues []LeagueSummary, limit int) []LeagueSummary {
	qComp := normalizeComparable(query)
	if qComp == "" {
		return nil
	}
	var scored []scoredLeague
	for _, l := range leagues {
		if !isDigitsOnly(strings.TrimSpace(l.IDLeague)) {
			continue
		}
		best := scoreLeagueName(qComp, l.StrLeague)
		for _, alt := range strings.Split(l.StrLeagueAlternate, ",") {
			if s := scoreLeagueName(qComp, alt); s > best {
				best = s
			}
		}
		if best >= 0.55 {
			scored = append(scored, scoredLeague{league: l, score: best})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].league.StrLeague < scored[j].league.StrLeague
	})
	if limit > 0 && len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]LeagueSummary, len(scored))
	for i, s := range scored {
		out[i] = s.league
	}
	return out
}

func scoreLeagueName(qComp, rawName string) float64 {
	nComp := normalizeComparable(rawName)
	if nComp == "" {
		return 0
	}
	if qComp == nComp {
		return 1.0
	}
	if strings.HasPrefix(nComp, qComp+" ") || strings.HasPrefix(qComp, nComp+" ") {
		return 0.85
	}
	return tokenSimilarity(qComp, nComp)
}
