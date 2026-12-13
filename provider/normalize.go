package provider

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	// Verified TheSportsDB v1 league IDs used for season-level caching/fallback.
	leagueIDUFC    = "4443"
	leagueIDBoxing = "4445"
)

type numberedPrefix struct {
	Display   string
	Prefix    string
	Promotion string
	Number    string
}

func (n numberedPrefix) isFractional() bool {
	return strings.Contains(n.Number, ".")
}

type matchup struct {
	Left   string
	Right  string
	Sequel string
}

type eventSearchQuery struct {
	Query  string
	Season string
}

var (
	bracketTagRe     = regexp.MustCompile(`[\[\{][^\]\}]*[\]\}]`)
	parenYearRe      = regexp.MustCompile(`\(\s*((?:19|20)\d{2})\s*\)`)
	standaloneYearRe = regexp.MustCompile(`(?:^|[\s._-])((?:19|20)\d{2})(?:$|[\s._-])`)
	vsSeparatorRe    = regexp.MustCompile(`(?i)(?:^|[\s._-])(?:vs\.?|v\.|versus)(?:$|[\s._-])`)

	// Ordered longest-first so "UFC Fight Night 293" matches before "UFC 293".
	// Supports fractional special-event numbers like "UFC 7.5" or "UFC 17.5".
	numberedPromotionPatterns = []struct {
		promo   string
		display string
		re      *regexp.Regexp
	}{
		{"ufc_fn", "UFC Fight Night", regexp.MustCompile(`(?i)\bufc\s+fight\s+night\s+(\d+(?:\.\d)?)\b`)},
		{"ufc_espn", "UFC on ESPN", regexp.MustCompile(`(?i)\bufc\s+on\s+espn\s+(\d+(?:\.\d)?)\b`)},
		{"ufc_abc", "UFC on ABC", regexp.MustCompile(`(?i)\bufc\s+on\s+abc\s+(\d+(?:\.\d)?)\b`)},
		{"ufc_fox", "UFC on FOX", regexp.MustCompile(`(?i)\bufc\s+on\s+fox\s+(\d+(?:\.\d)?)\b`)},
		{"ufc_freedom", "UFC Freedom", regexp.MustCompile(`(?i)\bufc\s+freedom\s+(\d+(?:\.\d)?)\b`)},
		{"ufc", "UFC", regexp.MustCompile(`(?i)\bufc\s+(\d+(?:\.\d)?)\b`)},
		{"one_fn", "ONE Fight Night", regexp.MustCompile(`(?i)\bone\s+fight\s+night\s+(\d+(?:\.\d)?)\b`)},
		{"one_friday", "ONE Friday Fights", regexp.MustCompile(`(?i)\bone\s+friday\s+fights\s+(\d+(?:\.\d)?)\b`)},
		{"one", "ONE", regexp.MustCompile(`(?i)\bone\s+(\d+(?:\.\d)?)\b`)},
		{"bellator", "Bellator", regexp.MustCompile(`(?i)\bbellator\s+(\d+(?:\.\d)?)\b`)},
		{"bkfc", "BKFC", regexp.MustCompile(`(?i)\bbkfc\s+(\d+(?:\.\d)?)\b`)},
		{"cw", "Cage Warriors", regexp.MustCompile(`(?i)\bcage\s+warriors\s+(\d+(?:\.\d)?)\b`)},
		{"ksw", "KSW", regexp.MustCompile(`(?i)\bksw\s+(\d+(?:\.\d)?)\b`)},
		{"rizin", "RIZIN", regexp.MustCompile(`(?i)\brizin\s+(\d+(?:\.\d)?)\b`)},
		{"oktagon", "OKTAGON", regexp.MustCompile(`(?i)\boktagon\s+(\d+(?:\.\d)?)\b`)},
		{"pfl", "PFL", regexp.MustCompile(`(?i)\bpfl\s+(\d+(?:\.\d)?)\b`)},
	}

	auxiliaryEventRe = regexp.MustCompile(
		`(?i)\b(?:early\s+prelims?|prelims?|preliminary\s+card|countdown|embedded|weigh[\s-]?ins?|press\s+conference|post[\s-]?fight|pre[\s-]?fight|face[\s-]?offs?|preview|highlights?|recap|bonus|promo|interviews?|behind\s+the\s+scenes|trailer)\b`,
	)

	// Technical video/release tokens that reliably signal the end of a title
	// in a filename (intentionally excludes broadcast brands like ESPN/FOX/ABC
	// that appear inside legitimate event names such as "UFC on ESPN 65").
	releaseCutoffRe = regexp.MustCompile(
		`(?i)(?:^|[\s._-])(?:2160p|1080p|1080i|720p|576p|480p|4k|uhd|web[\s._-]?dl|webrip|hdtv|pdtv|dsr|bluray|blu[\s._-]?ray|bdrip|dvdrip|remux|x264|h\.?264|avc|x265|h\.?265|hevc|av1|xvid|aac|eac3|ac3|ddp|dts|flac|opus|mp3|hdr10|hdr|sdr|10bit|8bit|proper|repack|internal)(?:$|[\s._-])`,
	)

	// Trailing streaming service tags that appear immediately after a year
	// token in scene filenames (e.g. "Title.2026.NF.1080p.WEB-DL").
	trailingServiceTagRe = regexp.MustCompile(`(?i)^[\s._-]*(?:nf|amzn|dsnp|atvp|hmax|max|hulu|pcok|pmtp|stan|crav|itunes|web)[\s._-]*$`)

	genericFilenames = map[string]struct{}{
		"main card":  {},
		"main event": {},
		"event":      {},
		"fight":      {},
		"full event": {},
		"full fight": {},
		"broadcast":  {},
		"video":      {},
		"movie":      {},
		"feature":    {},
		"ppv":        {},
		"replay":     {},
		"show":       {},
	}

	genericFolderNames = map[string]struct{}{
		"movies":        {},
		"movie":         {},
		"sports":        {},
		"sport":         {},
		"sports fights": {},
		"fights":        {},
		"fighting":      {},
		"ufc":           {},
		"boxing":        {},
		"mma":           {},
		"ufc boxing":    {},
		"videos":        {},
		"video":         {},
		"media":         {},
		"library":       {},
		"downloads":     {},
		"complete":      {},
		"data":          {},
		"mnt":           {},
		"root":          {},
	}

	romanSequel = map[string]string{
		"ii":  "2",
		"iii": "3",
		"iv":  "4",
		"v":   "5",
		"vi":  "6",
		"vii": "7",
	}
)

func sequelToken(tok string) (string, bool) {
	if arabic, ok := romanSequel[tok]; ok {
		return arabic, true
	}
	if len(tok) == 1 && tok[0] >= '2' && tok[0] <= '7' {
		return tok, true
	}
	return "", false
}

// foldDiacritics strips accents and folds common European letters to ASCII
// equivalents so fighter names like "Procházka" or "Álvarez" match cleanly.
func foldDiacritics(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		switch r {
		case 'ł':
			b.WriteRune('l')
		case 'Ł':
			b.WriteRune('L')
		case 'ø':
			b.WriteRune('o')
		case 'Ø':
			b.WriteRune('O')
		case 'æ':
			b.WriteString("ae")
		case 'Æ':
			b.WriteString("AE")
		case 'œ':
			b.WriteString("oe")
		case 'Œ':
			b.WriteString("OE")
		case 'ß':
			b.WriteString("ss")
		case 'đ':
			b.WriteRune('d')
		case 'Đ':
			b.WriteRune('D')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cleanSearchText normalizes punctuation for TheSportsDB queries while keeping
// readable casing, words, and fractional event numbers like "7.5".
func cleanSearchText(s string) string {
	s = bracketTagRe.ReplaceAllString(s, " ")
	s = vsSeparatorRe.ReplaceAllString(s, " vs ")
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, r := range runes {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case r == '.' && isFractionalNumberDot(runes, i):
			b.WriteRune('.')
		case r == '\'' || r == '’':
			// Keep contractions/Irish names like O'Malley intact.
			b.WriteRune('\'')
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// isFractionalNumberDot reports whether runes[i] == '.' sits inside a
// fractional event number such as "7.5" or "17.5" (1-3 digits, dot, 1 digit,
// not followed by another digit so scene years like "300.2024" stay split).
func isFractionalNumberDot(runes []rune, i int) bool {
	if i <= 0 || i+1 >= len(runes) {
		return false
	}
	if !unicode.IsDigit(runes[i-1]) || !unicode.IsDigit(runes[i+1]) {
		return false
	}
	if i+2 < len(runes) && unicode.IsDigit(runes[i+2]) {
		return false
	}
	leftDigits := 0
	for j := i - 1; j >= 0 && unicode.IsDigit(runes[j]); j-- {
		leftDigits++
		if leftDigits > 3 {
			return false
		}
	}
	return leftDigits >= 1
}

// normalizeComparable returns a lowercase, diacritic-folded, punctuation-free
// form with trailing Roman sequel numerals normalized to Arabic digits.
func normalizeComparable(s string) string {
	cleaned := cleanSearchText(foldDiacritics(s))
	cleaned = strings.ReplaceAll(cleaned, "'", "")
	fields := strings.Fields(strings.ToLower(cleaned))
	if len(fields) >= 2 {
		if arabic, ok := sequelToken(fields[len(fields)-1]); ok {
			fields[len(fields)-1] = arabic
		}
	}
	return strings.Join(fields, " ")
}

// replaceTrailingRoman converts a trailing Roman rematch numeral ("II" -> "2")
// while preserving original word casing.
func replaceTrailingRoman(s string) string {
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return s
	}
	if arabic, ok := romanSequel[strings.ToLower(fields[len(fields)-1])]; ok {
		fields[len(fields)-1] = arabic
		return strings.Join(fields, " ")
	}
	return s
}

// extractNumberedPrefix detects numbered fight/event identifiers like "UFC 334",
// "UFC Fight Night 293", or fractional specials like "UFC 17.5".
func extractNumberedPrefix(title string) (numberedPrefix, bool) {
	cleaned := cleanSearchText(foldDiacritics(title))
	for _, p := range numberedPromotionPatterns {
		if m := p.re.FindStringSubmatch(cleaned); len(m) == 2 {
			return numberedPrefix{
				Display:   p.display,
				Prefix:    p.display + " " + m[1],
				Promotion: p.promo,
				Number:    m[1],
			}, true
		}
	}
	return numberedPrefix{}, false
}

// stripNumberedPrefix removes a leading promotion+number prefix from title,
// returning the remaining subtitle (e.g. "UFC 17.5 Ultimate Brazil" -> "Ultimate Brazil").
func stripNumberedPrefix(title string, np numberedPrefix) string {
	lowerTitle := strings.ToLower(strings.TrimSpace(title))
	lowerPrefix := strings.ToLower(strings.TrimSpace(np.Prefix))
	if strings.HasPrefix(lowerTitle, lowerPrefix+" ") {
		return strings.TrimSpace(title[len(np.Prefix):])
	}
	return ""
}

// cleanFractionalSubtitleQuery strips leading "The" and trailing event index
// digits ("1", "2", "3") from a fractional special's subtitle so searchevents
// queries match TheSportsDB naming (e.g. "The Ultimate Ultimate" -> "Ultimate Ultimate",
// "Ultimate Japan 1" -> "Ultimate Japan").
func cleanFractionalSubtitleQuery(sub string) string {
	fields := strings.Fields(sub)
	if len(fields) > 1 && strings.EqualFold(fields[0], "the") {
		fields = fields[1:]
	}
	if len(fields) > 1 {
		switch fields[len(fields)-1] {
		case "1", "2", "3":
			fields = fields[:len(fields)-1]
		}
	}
	return strings.Join(fields, " ")
}

// splitMatchup extracts the two sides and optional sequel digit ("2", "3") from
// a title containing "vs", such as "Tyson Fury vs Oleksandr Usyk 2" or
// "UFC 334 Gane vs Hokit".
func splitMatchup(title string) (matchup, bool) {
	comp := normalizeComparable(title)
	if np, hasPrefix := extractNumberedPrefix(comp); hasPrefix {
		if stripped := stripNumberedPrefix(comp, np); stripped != "" {
			comp = stripped
		}
	}
	// Strip unnumbered UFC subtitle prefixes before splitting.
	for _, lead := range []string{"ufc fight night ", "ufc on espn ", "ufc on abc ", "ufc on fox ", "ufc "} {
		if strings.HasPrefix(comp, lead) {
			comp = strings.TrimSpace(strings.TrimPrefix(comp, lead))
			break
		}
	}

	parts := strings.Split(comp, " vs ")
	if len(parts) != 2 {
		return matchup{}, false
	}
	left := strings.TrimSpace(parts[0])
	right := strings.TrimSpace(parts[1])
	if left == "" || right == "" {
		return matchup{}, false
	}

	var sequel string
	rightFields := strings.Fields(right)
	if len(rightFields) >= 2 {
		if arabic, isSeq := sequelToken(rightFields[len(rightFields)-1]); isSeq {
			sequel = arabic
			right = strings.Join(rightFields[:len(rightFields)-1], " ")
		}
	}
	return matchup{Left: left, Right: right, Sequel: sequel}, true
}

// inferKnownLeagueID returns a verified TheSportsDB league ID when the title
// clearly belongs to UFC (4443) or Boxing (4445).
func inferKnownLeagueID(title string) string {
	comp := normalizeComparable(title)
	if strings.HasPrefix(comp, "ufc ") || comp == "ufc" || strings.Contains(comp, "ultimate fighting championship") {
		return leagueIDUFC
	}
	if strings.Contains(comp, "boxing") {
		return leagueIDBoxing
	}
	// Unprefixed "First Last vs First Last" without an MMA promotion prefix is
	// overwhelmingly a boxing headliner.
	if _, hasPrefix := extractNumberedPrefix(comp); !hasPrefix {
		if m, ok := splitMatchup(comp); ok {
			if len(strings.Fields(m.Left)) >= 2 && len(strings.Fields(m.Right)) >= 2 {
				return leagueIDBoxing
			}
		}
	}
	return ""
}

// buildSearchQueries produces a prioritized, deduplicated list of searchevents
// queries tailored to TheSportsDB API v1 (which returns best/newest prefix
// matches and supports an optional season/year filter).
func buildSearchQueries(title string, year int) []eventSearchQuery {
	cleaned := cleanSearchText(title)
	if cleaned == "" {
		return nil
	}
	folded := cleanSearchText(foldDiacritics(title))
	foldedArabic := replaceTrailingRoman(folded)
	season := ""
	if year >= 1900 && year <= 2099 {
		season = strconv.Itoa(year)
	}

	var out []eventSearchQuery
	seen := make(map[string]struct{})
	add := func(q, s string) {
		q = strings.TrimSpace(q)
		if q == "" {
			return
		}
		key := strings.ToLower(q) + "|" + s
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, eventSearchQuery{Query: q, Season: s})
	}

	if np, ok := extractNumberedPrefix(folded); ok {
		if np.isFractional() {
			// TheSportsDB omits ".5" numbers on classic UFC specials (e.g.
			// "UFC 7.5: The Ultimate Ultimate" -> "Ultimate Ultimate 1995",
			// "UFC 17.5: Ultimate Brazil" -> "UFC Ultimate Brazil").
			if sub := cleanFractionalSubtitleQuery(stripNumberedPrefix(foldedArabic, np)); sub != "" {
				if season != "" {
					add(sub, season)
					add(np.Prefix, season)
				}
				add(sub, "")
				add(np.Prefix, "")
				return out
			}
		}
		// Numbered promotion events (UFC 334, UFC Fight Night 293, etc.) resolve
		// in one call by prefix; try unseasoned prefix second so ±1 year dates work.
		if season != "" {
			add(np.Prefix, season)
		}
		add(np.Prefix, "")
		if season != "" {
			add(foldedArabic, season)
		}
		add(foldedArabic, "")
		return out
	}

	// Non-numbered events (e.g. Boxing headliners, "UFC Fight Night: A vs B").
	if season != "" {
		add(foldedArabic, season)
	}

	m, hasVS := splitMatchup(foldedArabic)
	if hasVS {
		baseMatchup := m.Left + " vs " + m.Right
		// If the query had a rematch number ("II"/"2") and a year, also try
		// without the trailing digit in case TheSportsDB omitted it.
		if m.Sequel != "" && season != "" {
			add(baseMatchup, season)
		}
		// If the title had an unnumbered promotion prefix ("UFC Fight Night: A vs B"),
		// also try the bare matchup ("A vs B") since TheSportsDB inserts the card number.
		withSeq := baseMatchup
		if m.Sequel != "" {
			withSeq += " " + m.Sequel
		}
		if !strings.EqualFold(withSeq, foldedArabic) {
			if season != "" {
				add(withSeq, season)
			}
			add(withSeq, "")
		}
		// Reversed billing ("B vs A") catches events listed under the other fighter.
		rev := m.Right + " vs " + m.Left
		if m.Sequel != "" {
			rev += " " + m.Sequel
		}
		if season != "" {
			add(rev, season)
		}
		add(rev, "")
	}

	add(foldedArabic, "")

	if cleaned != foldedArabic {
		if season != "" {
			add(replaceTrailingRoman(cleaned), season)
		}
		add(replaceTrailingRoman(cleaned), "")
	}

	// Surname-only fallback ("Fury vs Usyk") when both sides have first+last names.
	if hasVS {
		lf := strings.Fields(m.Left)
		rf := strings.Fields(m.Right)
		if len(lf) >= 2 && len(rf) >= 2 {
			short := lf[len(lf)-1] + " vs " + rf[len(rf)-1]
			if m.Sequel != "" {
				short += " " + m.Sequel
			}
			if season != "" {
				add(short, season)
			}
			add(short, "")
		}
	}

	return out
}

// parseEventFromFilePath extracts a sports event title and optional year from
// a movie file path (inspecting both parent directory and filename). Returns
// ok=false for auxiliary files (prelims, weigh-ins, countdowns) or paths that
// yield no recognizable title.
func parseEventFromFilePath(filePath string) (title string, year int, ok bool) {
	cleanedPath := strings.TrimSpace(filePath)
	if cleanedPath == "" {
		return "", 0, false
	}
	// Normalize Windows separators if ever passed.
	cleanedPath = strings.ReplaceAll(cleanedPath, `\`, "/")
	base := filepath.Base(cleanedPath)
	if base == "" || base == "." || base == "/" {
		return "", 0, false
	}
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	dir := filepath.Base(filepath.Dir(cleanedPath))

	// Never auto-claim the main event ID for prelims, countdowns, weigh-ins, etc.
	if isAuxiliaryEvent(stem) || isAuxiliaryEvent(dir) {
		return "", 0, false
	}

	dirTitle, dirYear := parsePathSegment(dir)
	fileTitle, fileYear := parsePathSegment(stem)

	dirUsable := dirTitle != "" && !isGenericFolder(dirTitle) && !isGenericFilename(dirTitle)
	fileUsable := fileTitle != "" && !isGenericFilename(fileTitle)

	switch {
	case dirUsable && !fileUsable:
		return dirTitle, firstNonZeroYear(dirYear, fileYear), true
	case !dirUsable && fileUsable:
		return fileTitle, firstNonZeroYear(fileYear, dirYear), true
	case dirUsable && fileUsable:
		// If the parent directory looks like a custom library folder (no year
		// and no numbered/matchup event pattern) while the filename carries a
		// year or event pattern, prefer the filename.
		if dirYear == 0 && !looksLikeEventTitle(dirTitle) && (fileYear > 0 || looksLikeEventTitle(fileTitle)) {
			return fileTitle, fileYear, true
		}
		// Otherwise prefer a human-readable event folder over a dot-separated
		// scene filename (or a dated folder when the filename has no year).
		if !looksLikeSceneName(dir) || (dirYear > 0 && fileYear == 0) {
			return dirTitle, firstNonZeroYear(dirYear, fileYear), true
		}
		return fileTitle, firstNonZeroYear(fileYear, dirYear), true
	default:
		return "", 0, false
	}
}

func parsePathSegment(segment string) (string, int) {
	if segment == "" || segment == "." || segment == "/" {
		return "", 0
	}
	s := bracketTagRe.ReplaceAllString(segment, " ")

	var year int
	if m := parenYearRe.FindStringSubmatchIndex(s); len(m) == 4 {
		if parsed, err := strconv.Atoi(s[m[2]:m[3]]); err == nil {
			year = parsed
		}
		s = s[:m[0]] + " " + s[m[1]:]
	}

	// Cut release metadata (1080p, WEB-DL, HDTV, x264, etc.) before cleaning.
	if loc := releaseCutoffRe.FindStringIndex(s); loc != nil && loc[0] > 0 {
		s = s[:loc[0]]
	}

	// If year was not in parentheses, look for a trailing standalone year token
	// (common in scene filenames like "UFC.334.Gane.vs.Hokit.2026").
	if year == 0 {
		matches := standaloneYearRe.FindAllStringSubmatchIndex(s, -1)
		if len(matches) > 0 {
			last := matches[len(matches)-1]
			if parsed, err := strconv.Atoi(s[last[2]:last[3]]); err == nil {
				// Avoid treating an event number at the very start as a year.
				if last[2] > 0 {
					year = parsed
					tail := s[last[1]:]
					if trailingServiceTagRe.MatchString(tail) {
						s = s[:last[0]]
					} else {
						s = s[:last[0]] + " " + tail
					}
				}
			}
		}
	}

	cleaned := cleanSearchText(s)
	return cleaned, year
}

func isAuxiliaryEvent(s string) bool {
	return auxiliaryEventRe.MatchString(cleanSearchText(s))
}

func looksLikeEventTitle(title string) bool {
	if _, ok := extractNumberedPrefix(title); ok {
		return true
	}
	_, hasVS := splitMatchup(title)
	return hasVS
}

func looksLikeSceneName(segment string) bool {
	return !strings.Contains(segment, " ") && strings.Contains(segment, ".")
}

func isGenericFilename(title string) bool {
	_, ok := genericFilenames[normalizeComparable(title)]
	return ok
}

func isGenericFolder(title string) bool {
	_, ok := genericFolderNames[normalizeComparable(title)]
	return ok
}

func firstNonZeroYear(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}
