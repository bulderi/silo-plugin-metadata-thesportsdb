package provider

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// Verified TheSportsDB v1 league IDs used for season-level caching/fallback.
	leagueIDUFC    = "4443"
	leagueIDBoxing = "4445"
)

// knownLeagues are the league IDs by normalized name.
var knownLeagues = map[string]string{
	"ufc":                            leagueIDUFC,
	"ultimate fighting championship": leagueIDUFC,
	"boxing":                         leagueIDBoxing,
}

// normalizedText is a name reduced to the form that matching compares.
type normalizedText struct {
	text   string   // lowercase, without diacritics or punctuation
	tokens []string // distinct significant words of text
}

// eventTitle is a title with everything matching derives from it. Deriving it
// costs far more than comparing it, so cached events carry theirs.
type eventTitle struct {
	normalizedText
	cleaned   string // readable title without punctuation
	folded    string // cleaned, without diacritics
	auxiliary bool   // prelims, weigh-in, countdown, and the like
	card      numberedCard
	matchup   matchup
}

// numberedCard identifies a numbered event such as "UFC 334". The zero value
// means the title has none.
type numberedCard struct {
	promotion string
	number    string
}

// writtenCard returns the numbered card spelled with digits in the title. card
// also counts a trailing Roman numeral ("KSW II"), which is too weak a hint for
// recognizing or searching an event by number alone.
func (t eventTitle) writtenCard() numberedCard { return findNumberedCard(lowerWords(t.folded)) }

func (n numberedCard) String() string     { return n.promotion + " " + n.number }
func (n numberedCard) isFractional() bool { return strings.Contains(n.number, ".") }

// matchup holds the two sides of an "A vs B" title and its rematch number. The
// zero value means the title has none.
type matchup struct {
	left   side
	right  side
	sequel string
}

func (m matchup) names() string { return m.left.name + " " + m.right.name }

type side struct {
	name   string
	tokens []string // significant words of name
}

type eventSearchQuery struct {
	Query  string
	Season string
}

var (
	bracketTagRe     = regexp.MustCompile(`[\[\{][^\]\}]*[\]\}]`)
	parenYearRe      = regexp.MustCompile(`\(\s*((?:19|20)\d{2})\s*\)`)
	standaloneYearRe = regexp.MustCompile(`(?:^|[\s._-])((?:19|20)\d{2})(?:$|[\s._-])`)

	isoDateRe  = regexp.MustCompile(`(?:^|[\s._-])((?:19|20)\d{2})[\s._-](?:0[1-9]|1[0-2])[\s._-](?:0[1-9]|[12]\d|3[01])(?:$|[\s._-])`)
	espnPlusRe = regexp.MustCompile(`(?i)\bespn\+`)

	// Longer names come first so "UFC Fight Night 293" is not read as "UFC 293".
	numberedPromotions = []struct{ name, lead string }{
		{"UFC Fight Night", "ufc fight night "},
		{"UFC on ESPN Plus", "ufc on espn plus "},
		{"UFC on ESPN", "ufc on espn "},
		{"UFC on ABC", "ufc on abc "},
		{"UFC on FOX", "ufc on fox "},
		{"UFC Freedom", "ufc freedom "},
		{"UFC", "ufc "},
		{"ONE Fight Night", "one fight night "},
		{"ONE Friday Fights", "one friday fights "},
		{"ONE", "one "},
		{"Bellator", "bellator "},
		{"BKFC", "bkfc "},
		{"Cage Warriors", "cage warriors "},
		{"KSW", "ksw "},
		{"RIZIN", "rizin "},
		{"OKTAGON", "oktagon "},
		{"PFL", "pfl "},
	}

	// auxiliaryPhrases mark events around the main card.
	auxiliaryPhrases = []string{
		"prelim", "prelims", "preliminary card", "countdown", "embedded",
		"weighin", "weighins", "weigh in", "weigh ins", "press conference",
		"postfight", "post fight", "prefight", "pre fight",
		"faceoff", "faceoffs", "face off", "face offs",
		"preview", "highlight", "highlights", "recap", "bonus", "promo",
		"interview", "interviews", "behind the scenes", "trailer",
	}

	// releaseTagRe matches tags that reliably signal the end of a title in a
	// filename. It leaves out broadcast brands like ESPN/FOX/ABC, which appear
	// inside legitimate event names such as "UFC on ESPN 65".
	releaseTagRe = regexp.MustCompile(`(?i)(?:^|[\s._-])(?:` +
		`2160p|1080[pi]|720p|576p|480p|4k|uhd|` +
		`web[\s._-]?dl|webrip|hdtv|pdtv|dsr|blu[\s._-]?ray|bdrip|dvdrip|remux|` +
		`[xh]26[45]|h\.26[45]|avc|hevc|av1|xvid|` +
		`aac|e?ac3|ddp|dts|flac|opus|mp3|hdr10|hdr|sdr|10bit|8bit|` +
		`proper|repack|internal)(?:$|[\s._-])`)

	// Trailing streaming service tags that appear immediately after a year
	// token in scene filenames (e.g. "Title.2026.NF.1080p.WEB-DL").
	trailingServiceTagRe = regexp.MustCompile(`(?i)^[\s._-]*(?:nf|amzn|dsnp|atvp|hmax|max|hulu|pcok|pmtp|stan|crav|itunes|web)[\s._-]*$`)

	genericFilenames = map[string]bool{
		"main card":  true,
		"main event": true,
		"event":      true,
		"fight":      true,
		"full event": true,
		"full fight": true,
		"broadcast":  true,
		"video":      true,
		"movie":      true,
		"feature":    true,
		"ppv":        true,
		"replay":     true,
		"show":       true,
	}

	genericFolderNames = map[string]bool{
		"movies":        true,
		"movie":         true,
		"sports":        true,
		"sport":         true,
		"sports fights": true,
		"fights":        true,
		"fighting":      true,
		"ufc":           true,
		"boxing":        true,
		"mma":           true,
		"ufc boxing":    true,
		"videos":        true,
		"video":         true,
		"media":         true,
		"library":       true,
		"downloads":     true,
		"complete":      true,
		"data":          true,
		"mnt":           true,
		"root":          true,
	}

	romanSequel = map[string]string{
		"ii":  "2",
		"iii": "3",
		"iv":  "4",
		"v":   "5",
		"vi":  "6",
		"vii": "7",
	}

	// foldLetters covers letters that do not decompose into a base and an accent.
	foldLetters = strings.NewReplacer(
		"ł", "l", "Ł", "L", "ø", "o", "Ø", "O", "đ", "d", "Đ", "D", "ı", "i",
		"æ", "ae", "Æ", "AE", "œ", "oe", "Œ", "OE", "ß", "ss",
	)
)

// foldDiacritics strips accents and folds common European letters to ASCII
// equivalents so fighter names like "Procházka" or "Álvarez" match cleanly.
func foldDiacritics(s string) string {
	if isASCII(s) {
		return s
	}
	return foldLetters.Replace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// cleanSearchText normalizes punctuation for TheSportsDB queries while keeping
// readable casing, words, and fractional event numbers like "7.5". Words are
// separated by single spaces.
func cleanSearchText(s string) string {
	s = espnPlusRe.ReplaceAllString(stripBracketTags(s), "ESPN Plus")
	var b strings.Builder
	b.Grow(len(s))
	start := -1 // of the current word in s, or -1 between words
	endWord := func(end int) {
		if start < 0 {
			return
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		if isVersus(s, start, end) {
			b.WriteString("vs")
		} else {
			// Keep names like O'Malley intact.
			b.WriteString(strings.ReplaceAll(s[start:end], "’", "'"))
		}
		start = -1
	}
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' || r == '’' || (r == '.' && isFractionalNumberDot(s, i)) {
			if start < 0 {
				start = i
			}
		} else {
			endWord(i)
		}
	}
	endWord(len(s))
	return b.String()
}

func stripBracketTags(s string) string {
	if !strings.ContainsAny(s, "[{") {
		return s
	}
	return bracketTagRe.ReplaceAllString(s, " ")
}

// isVersus reports whether the word s[start:end] is "vs", "versus", or "v.".
func isVersus(s string, start, end int) bool {
	word := s[start:end]
	return strings.EqualFold(word, "vs") || strings.EqualFold(word, "versus") ||
		(strings.EqualFold(word, "v") && strings.HasPrefix(s[end:], ".") && (end+1 == len(s) || isSeparator(s[end+1])))
}

// isSeparator reports whether b separates words in a filename.
func isSeparator(b byte) bool { return strings.IndexByte(" \t\n\f\r._-", b) >= 0 }

// isFractionalNumberDot reports whether the dot at s[i] sits inside a
// fractional event number such as "7.5" or "17.5" (1-3 digits, dot, 1 digit,
// not followed by another digit so scene years like "300.2024" stay split).
func isFractionalNumberDot(s string, i int) bool {
	left := 0
	for left < i && isDigit(s[i-1-left]) {
		left++
	}
	right := 0
	for i+1+right < len(s) && isDigit(s[i+1+right]) {
		right++
	}
	return left >= 1 && left <= 3 && right == 1
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// comparableText returns cleaned, folded text in lowercase, without apostrophes
// and with a trailing Roman sequel numeral as an Arabic digit.
func comparableText(folded string) string {
	return replaceTrailingRoman(lowerWords(folded))
}

func lowerWords(folded string) string {
	return strings.ToLower(strings.ReplaceAll(folded, "'", ""))
}

func normalizeText(s string) normalizedText {
	text := comparableText(cleanSearchText(foldDiacritics(s)))
	return normalizedText{text: text, tokens: distinct(significantTokens(text))}
}

func parseTitle(raw string) eventTitle {
	t := eventTitle{cleaned: cleanSearchText(raw)}
	t.folded = t.cleaned
	if !isASCII(raw) {
		t.folded = cleanSearchText(foldDiacritics(raw))
	}
	t.text = comparableText(t.folded)
	t.tokens = distinct(significantTokens(t.text))
	t.auxiliary = hasAuxiliaryPhrase(t.cleaned)
	t.card = findNumberedCard(t.text)
	t.matchup = splitMatchup(t.text, t.card)
	return t
}

// replaceTrailingRoman converts a trailing Roman rematch numeral ("II" -> "2")
// while preserving original word casing.
func replaceTrailingRoman(s string) string {
	fields := strings.Fields(s)
	if last := len(fields) - 1; last > 0 {
		if arabic, ok := romanSequel[strings.ToLower(fields[last])]; ok {
			fields[last] = arabic
		}
	}
	return strings.Join(fields, " ")
}

// findNumberedCard detects numbered events like "ufc 334", "ufc fight night 293",
// or fractional specials like "ufc 17.5" anywhere in normalized text.
func findNumberedCard(text string) numberedCard {
	if !strings.ContainsAny(text, "0123456789") {
		return numberedCard{}
	}
	for _, promotion := range numberedPromotions {
		for from := 0; ; {
			i := strings.Index(text[from:], promotion.lead)
			if i < 0 {
				break
			}
			i += from
			from = i + len(promotion.lead)
			if i > 0 && isWordByte(text[i-1]) {
				continue
			}
			// "Formula One 2024" is a year, not a ONE card.
			if number := leadingCardNumber(text[from:]); number != "" && !isYear(number) {
				return numberedCard{promotion: promotion.name, number: number}
			}
		}
	}
	return numberedCard{}
}

// leadingCardNumber returns the "300" or "17.5" that text starts with, or "" if
// the number runs into a letter. "300.4k" still reads as 300.
func leadingCardNumber(text string) string {
	n := 0
	for n < len(text) && isDigit(text[n]) {
		n++
	}
	ends := func(i int) bool { return i == len(text) || !isWordByte(text[i]) }
	switch {
	case n == 0:
		return ""
	case n+1 < len(text) && text[n] == '.' && isDigit(text[n+1]) && ends(n+2):
		return text[:n+2]
	case ends(n):
		return text[:n]
	}
	return ""
}

// isYear reports whether word is a year from 1900 to 2099.
func isYear(word string) bool {
	return len(word) == 4 && isDigitsOnly(word) && (word[:2] == "19" || word[:2] == "20")
}

func isWordByte(b byte) bool { return isDigit(b) || isASCIILetter(b) }

// stripNumberedCard removes a leading card from title and returns the remaining
// subtitle ("UFC 17.5 Ultimate Brazil" -> "Ultimate Brazil"), or "".
func stripNumberedCard(title string, card numberedCard) string {
	lead := card.String() + " "
	if len(title) <= len(lead) || !strings.EqualFold(title[:len(lead)], lead) {
		return ""
	}
	return title[len(lead):]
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
// normalized text containing "vs", such as "tyson fury vs oleksandr usyk 2" or
// "ufc 334 gane vs hokit".
func splitMatchup(text string, card numberedCard) matchup {
	if stripped := stripNumberedCard(text, card); stripped != "" {
		text = stripped
	}
	// Strip unnumbered UFC subtitle prefixes before splitting.
	for _, lead := range []string{"ufc fight night ", "ufc on espn plus ", "ufc on espn ", "ufc on abc ", "ufc on fox ", "ufc "} {
		if rest, ok := strings.CutPrefix(text, lead); ok {
			text = rest
			break
		}
	}

	left, right, ok := strings.Cut(text, " vs ")
	if !ok || left == "" || right == "" || strings.Contains(right, " vs ") {
		return matchup{}
	}
	var sequel string
	if i := len(right) - 2; i > 0 && right[i] == ' ' && right[i+1] >= '2' && right[i+1] <= '7' {
		right, sequel = right[:i], right[i+1:]
	}
	return matchup{
		left:   side{name: left, tokens: nameTokens(left)},
		right:  side{name: right, tokens: nameTokens(right)},
		sequel: sequel,
	}
}

// inferKnownLeagueID returns a verified TheSportsDB league ID when the title
// clearly belongs to UFC (4443) or Boxing (4445).
func inferKnownLeagueID(t eventTitle) string {
	switch {
	case strings.HasPrefix(t.text, "ufc ") || t.text == "ufc" || strings.Contains(t.text, "ultimate fighting championship"):
		return leagueIDUFC
	case strings.Contains(t.text, "boxing"):
		return leagueIDBoxing
	case t.card == numberedCard{} && strings.Contains(t.matchup.left.name, " ") && strings.Contains(t.matchup.right.name, " "):
		// Unprefixed "First Last vs First Last" without an MMA promotion prefix
		// is overwhelmingly a boxing headliner.
		return leagueIDBoxing
	}
	return ""
}

// buildSearchQueries produces a prioritized, deduplicated list of searchevents
// queries tailored to TheSportsDB API v1 (which returns best/newest prefix
// matches and supports an optional season/year filter).
func buildSearchQueries(t eventTitle, season string) []eventSearchQuery {
	title := replaceTrailingRoman(t.folded)

	var out []eventSearchQuery
	add := func(q, s string) {
		if !slices.ContainsFunc(out, func(have eventSearchQuery) bool { return have.Season == s && strings.EqualFold(have.Query, q) }) {
			out = append(out, eventSearchQuery{Query: q, Season: s})
		}
	}
	addBoth := func(q string) {
		add(q, season)
		add(q, "")
	}

	if numbered := t.writtenCard(); numbered != (numberedCard{}) {
		card := numbered.String()
		if numbered.isFractional() {
			// TheSportsDB omits ".5" numbers on classic UFC specials (e.g.
			// "UFC 7.5: The Ultimate Ultimate" -> "Ultimate Ultimate 1995",
			// "UFC 17.5: Ultimate Brazil" -> "UFC Ultimate Brazil").
			if sub := cleanFractionalSubtitleQuery(stripNumberedCard(title, numbered)); sub != "" {
				add(sub, season)
				add(card, season)
				add(sub, "")
				add(card, "")
				return out
			}
		}
		// Numbered promotion events (UFC 334, UFC Fight Night 293, etc.) resolve
		// in one call by prefix; try unseasoned prefix second so ±1 year dates work.
		addBoth(card)
		addBoth(title)
		return out
	}

	accented := replaceTrailingRoman(t.cleaned)
	m := t.matchup
	if m.left.name == "" {
		addBoth(title)
		addBoth(accented)
		return out
	}

	// Non-numbered matchups (e.g. Boxing headliners, "UFC Fight Night: A vs B").
	withSequel := func(base string) string { return strings.TrimSpace(base + " " + m.sequel) }
	matchup := m.left.name + " vs " + m.right.name
	variants := []string{
		title,
		// Without an unnumbered promotion prefix, since TheSportsDB inserts the
		// card number ("UFC Fight Night 240 A vs B").
		withSequel(matchup),
		// Listed under the other fighter.
		withSequel(m.right.name + " vs " + m.left.name),
	}
	add(title, season)
	if season != "" {
		add(matchup, season) // TheSportsDB may omit the rematch number.
	}
	for _, q := range variants {
		add(q, season)
	}
	for _, q := range append(variants, accented) {
		add(q, "")
	}
	// Surnames only ("Fury vs Usyk") when both sides have first and last names.
	l, r := strings.LastIndexByte(m.left.name, ' '), strings.LastIndexByte(m.right.name, ' ')
	if l >= 0 && r >= 0 {
		add(withSequel(m.left.name[l+1:]+" vs "+m.right.name[r+1:]), "")
	}
	return out
}

// parseEventFromFilePath extracts a sports event title and optional year from
// a movie file path (inspecting both parent directory and filename). Returns
// ok=false for auxiliary files (prelims, weigh-ins, countdowns) or paths that
// yield no recognizable title.
func parseEventFromFilePath(filePath string) (title eventTitle, year int, ok bool) {
	// Normalize Windows separators if ever passed.
	dir, base := path.Split(path.Clean(strings.ReplaceAll(strings.TrimSpace(filePath), `\`, "/")))
	stem := strings.TrimSuffix(base, path.Ext(base))
	dir = path.Base(dir)

	// Never auto-claim the main event ID for prelims, countdowns, weigh-ins, etc.
	if isAuxiliaryEvent(stem) || isAuxiliaryEvent(dir) {
		return eventTitle{}, 0, false
	}

	dirTitle, dirYear := parsePathSegment(dir)
	fileTitle, fileYear := parsePathSegment(stem)
	dirUsable := dirTitle.cleaned != "" && !genericFolderNames[dirTitle.text] && !genericFilenames[dirTitle.text]
	fileUsable := fileTitle.cleaned != "" && !genericFilenames[fileTitle.text]

	useDir := dirUsable
	if dirUsable && fileUsable {
		if dirYear == 0 && !dirTitle.looksLikeEvent() && (fileYear > 0 || fileTitle.looksLikeEvent()) {
			// The parent directory looks like a custom library folder while the
			// filename carries a year or event pattern.
			return fileTitle, fileYear, true
		}
		// Otherwise prefer a human-readable event folder over a dot-separated
		// scene filename (or a dated folder when the filename has no year).
		useDir = !looksLikeSceneName(dir) || (dirYear > 0 && fileYear == 0)
	}
	switch {
	case useDir:
		return dirTitle, cmp.Or(dirYear, fileYear), true
	case fileUsable:
		return fileTitle, cmp.Or(fileYear, dirYear), true
	default:
		return eventTitle{}, 0, false
	}
}

func parsePathSegment(segment string) (eventTitle, int) {
	s := stripBracketTags(segment)

	var year int
	if m := parenYearRe.FindStringSubmatchIndex(s); len(m) == 4 {
		if parsed, err := strconv.Atoi(s[m[2]:m[3]]); err == nil {
			year = parsed
		}
		s = s[:m[0]] + " " + s[m[1]:]
	}

	// Cut release metadata (1080p, WEB-DL, HDTV, x264, etc.) before cleaning.
	s = cutReleaseTags(s)

	// Drop a full date whole, or its month would read as an event number.
	if m := isoDateRe.FindStringSubmatchIndex(s); m != nil {
		if parsed, err := strconv.Atoi(s[m[2]:m[3]]); err == nil && year == 0 {
			year = parsed
		}
		s = s[:m[0]] + " " + s[m[1]:]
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

	return parseTitle(s), year
}

// cutReleaseTags cuts s at its first release tag, unless s starts with one.
func cutReleaseTags(s string) string {
	if m := releaseTagRe.FindStringIndex(s); m != nil && m[0] > 0 {
		return s[:m[0]]
	}
	return s
}

func isAuxiliaryEvent(s string) bool {
	return hasAuxiliaryPhrase(cleanSearchText(s))
}

// hasAuxiliaryPhrase looks for whole phrases in cleaned text.
func hasAuxiliaryPhrase(cleaned string) bool {
	words := strings.Fields(strings.ReplaceAll(strings.ToLower(cleaned), "'", " "))
	text := " " + strings.Join(words, " ") + " "
	return slices.ContainsFunc(auxiliaryPhrases, func(phrase string) bool { return strings.Contains(text, " "+phrase+" ") })
}

func (t eventTitle) looksLikeEvent() bool {
	return t.writtenCard() != numberedCard{} || t.matchup.left.name != ""
}

func looksLikeSceneName(segment string) bool {
	return !strings.Contains(segment, " ") && strings.Contains(segment, ".")
}
