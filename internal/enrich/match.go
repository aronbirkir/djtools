package enrich

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Band is how far a match can be trusted.
type Band int

const (
	BandWeak   Band = iota // skipped
	BandMedium             // goes to the review file
	BandStrong             // applied without review
)

// Thresholds on the score. Starting values: tune them against a real dry run.
const (
	StrongThreshold = 0.90
	MediumThreshold = 0.60
)

func (b Band) String() string {
	switch b {
	case BandStrong:
		return "strong"
	case BandMedium:
		return "medium"
	}
	return "weak"
}

// Match is the best candidate for a query and how far to trust it.
type Match struct {
	Candidate Candidate
	Score     float64
	Band      Band
	// OtherVersion is set when the query's title names a version of a track (a
	// remix; see versionBrackets) and no candidate sharing the best score is a
	// release of that version. Candidate is then the best original found, and
	// describes another recording than the one asked for: nothing of it may be
	// used.
	OtherVersion bool
	// Rest is the candidates Candidate was chosen ahead of: those that share
	// the best score and stayed in with it (the other releases of the track
	// when there are any; see Rank), in the order of preference.
	Rest []Candidate
}

// popularityShare is the share of the most popular tied candidate's
// Popularity a candidate needs to stay in the running (see Rank).
const popularityShare = 0.10

// Rank picks the best candidate. The score is the artist similarity (see
// artistSimilarity), times the title similarity when the candidate carries a
// track title.
//
// Candidates sharing the best score are told apart like this. First, when any
// of them is a release of the track itself (isTrack: the single of a plain
// title, the release of that very version for a remix), only those stay in: an
// album's styles describe the whole album. A remix that has no release of its
// own among them is marked Match.OtherVersion; the singles of the original, if
// any, then stay in, so that the best original can be named. Then, when any of
// those left has a Popularity, the ones with at least popularityShare of the
// largest go first: the release everybody owns is the one meant, and an obscure
// pressing must not win on its year. Among those the earliest known year wins,
// which is the original rather than a reissue; then the higher Popularity; then
// source order. With no release title and no Popularity anywhere (MusicBrainz
// has neither) that is the earliest known year, then source order.
func Rank(q Query, cands []Candidate) (Match, bool) {
	q.Title = trackTitle(q)
	var tied []Candidate
	best := 0.0
	for _, c := range cands {
		s := score(q, c)
		if len(tied) > 0 && s < best {
			continue
		}
		if s > best {
			tied = tied[:0]
		}
		best, tied = s, append(tied, c)
	}
	if len(tied) == 0 {
		return Match{}, false
	}
	tied, found := trackReleases(q, tied)
	ordered := orderTied(tied)
	return Match{
		Candidate:    ordered[0],
		Score:        best,
		Band:         bandFor(best),
		OtherVersion: !found && isVersionTitle(q.Title),
		Rest:         ordered[1:],
	}, true
}

// trackReleases narrows tied to the candidates that are releases of the track
// q names (isTrack), and reports whether there were any. When there are none,
// what comes back is the singles of the title without its version, if there
// are any (the originals of a remix), and otherwise tied as it is.
func trackReleases(q Query, tied []Candidate) (kept []Candidate, found bool) {
	for _, c := range tied {
		if isTrack(q, c) {
			kept = append(kept, c)
		}
	}
	if len(kept) > 0 {
		return kept, true
	}
	for _, c := range tied {
		if isSingle(q.Title, c) {
			kept = append(kept, c)
		}
	}
	if len(kept) > 0 {
		return kept, false
	}
	return tied, false
}

// orderTied puts candidates with the same score in the order of preference
// (see Rank): those with at least popularityShare of the largest Popularity
// first; within each of the two groups the earliest known year, then the
// higher Popularity, then the order they came in. tied is not changed.
func orderTied(tied []Candidate) []Candidate {
	most := 0
	for _, c := range tied {
		most = max(most, c.Popularity)
	}
	floor := popularityShare * float64(most)
	enough := func(c Candidate) bool { return float64(c.Popularity) >= floor }
	ordered := append([]Candidate(nil), tied...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		switch {
		case enough(a) != enough(b):
			return enough(a)
		case a.Year != b.Year:
			return earlier(a.Year, b.Year)
		}
		return a.Popularity > b.Popularity
	})
	return ordered
}

// isVersionTitle reports whether title names a version of a track other than
// the one the databases file under the bare title: it has a bracket that is
// not neutral (see versionBrackets).
func isVersionTitle(title string) bool { return len(versionBrackets(title)) > 0 }

// versionBrackets lists, as written, the brackets of title that name another
// version: every bracket that is neither in neutralBrackets nor only a
// featuring credit. "(Seeb Remix)" is one; "(Original Mix)" and "(feat. X)"
// are not. A title that is nothing but brackets has none.
func versionBrackets(title string) []string {
	variants := titleVariants(title)
	return variants[len(variants)-1].Dropped
}

// isTrack reports whether c is a release of the very track q names. For a
// plain title that is a single (isSingle). For a version title only a release
// of that version will do (isVersion): the single "Hymn For The Weekend" is
// not the track "Hymn for the Weekend (Seeb Remix)", though it may well hold
// it; its values are the original's.
//
// The title is read without the brackets that only name its artists (see
// trackTitle).
func isTrack(q Query, c Candidate) bool {
	title := trackTitle(q)
	if isVersionTitle(title) {
		return isVersion(title, c)
	}
	return isSingle(title, c)
}

// trackTitle is q's title without the brackets that only repeat its artists:
// every word of the bracket, artistStopWords aside, is a word of the artist.
// "This Girl (Kungs vs Cookin' On 3 Burners)" by "Kungs & Cookin' On 3
// Burners" is "This Girl": the bracket names nobody new and no other version.
// "(Kungs Remix)" stays. A title that would be left empty is returned as it is.
func trackTitle(q Query) string {
	artist := artistWords(q.Artist)
	out := bracketed.ReplaceAllStringFunc(q.Title, func(b string) string {
		inner := artistWords(b[1 : len(b)-1])
		if len(inner) == 0 {
			return b
		}
		for w := range inner {
			if !artist[w] {
				return b
			}
		}
		return " "
	})
	if out == q.Title || strings.TrimSpace(out) == "" {
		return q.Title
	}
	return tidy(out)
}

// releaseTrackSeparator is what Discogs puts between the tracks of a single
// that names several: "Daddy Cool / No Women No Cry".
const releaseTrackSeparator = " / "

// isSingle reports whether c's release carries the title itself, compared as
// titles are (brackets dropped): the track's own single, not an album or a
// compilation it is on. A single that names several tracks ("A / B", see
// releaseTrackSeparator) is one when any of them is the title. A track whose own
// title carries a bracket that is not neutral ("Levels (Some Remix)") is
// another version, not the title's single; neutral ones ("(Radio Edit)") do not
// matter. A candidate with no release title (MusicBrainz's) is never one.
func isSingle(title string, c Candidate) bool {
	for _, part := range releaseParts(c.Release) {
		if !isVersionTitle(part) && similarity(title, part) >= StrongThreshold {
			return true
		}
	}
	return false
}

// releaseParts is the titles a release may be naming: none for an empty
// release, the release for one with no releaseTrackSeparator. With a separator
// it is each part, a track of a single that names several, and then the
// release whole: "One Day / Reckoning Song (Wankelmut Remix)" is one track
// whose title holds the separator.
func releaseParts(release string) []string {
	if strings.TrimSpace(release) == "" {
		return nil
	}
	parts := strings.Split(release, releaseTrackSeparator)
	if len(parts) > 1 {
		parts = append(parts, release)
	}
	return parts
}

// isVersion reports whether c is filed under title with its version kept: the
// release title (the recording's title for a candidate without one) has the
// words of title's version brackets too. Featuring credits and neutral
// brackets count on neither side.
func isVersion(title string, c Candidate) bool {
	parts := releaseParts(c.Release)
	if len(parts) == 0 && c.Title != "" {
		parts = []string{c.Title}
	}
	for _, part := range parts {
		if jaccard(versionWords(title), versionWords(part)) >= StrongThreshold {
			return true
		}
	}
	return false
}

// versionWords is the word set of a title with its featuring credits and
// neutral brackets dropped and the words of every other bracket kept.
func versionWords(title string) map[string]bool {
	kept := bracketed.ReplaceAllStringFunc(withoutFeaturing(title), func(b string) string {
		if neutralBrackets[keyText(b[1:len(b)-1])] {
			return " "
		}
		return b
	})
	set := map[string]bool{}
	for _, w := range words(kept, false, false) {
		if full, ok := versionAbbreviations[w]; ok {
			w = full
		}
		set[w] = true
	}
	return set
}

// versionAbbreviations are the short forms releases use in a version bracket,
// with the word they stand for: "(Wankelmut RMX)" is "(Wankelmut Remix)".
var versionAbbreviations = map[string]string{
	"rmx": "remix",
}

// bandFor maps a score to its band; a score exactly on a threshold counts as
// reaching it.
func bandFor(score float64) Band {
	switch {
	case score >= StrongThreshold:
		return BandStrong
	case score >= MediumThreshold:
		return BandMedium
	}
	return BandWeak
}

func earlier(a, b int) bool {
	if a == 0 {
		return false
	}
	return b == 0 || a < b
}

func score(q Query, c Candidate) float64 {
	s := artistSimilarity(q.Artist, c.Artist)
	if c.Title != "" {
		s *= similarity(q.Title, c.Title)
	}
	return s
}

// artistStopWords are the words that join or decorate artist names without
// naming anybody: one database writes "Prince & The Revolution" and another
// "Prince And The Revolution", one "Gorillaz, D.R.A.M." and another "Gorillaz
// Feat. D.R.A.M.". They are compared as tokens gives them, lower-cased and
// without dots. "&" never survives tokens (punctuation separates words); it is
// listed so the set says everything that is ignored.
var artistStopWords = map[string]bool{
	"and":       true,
	"&":         true,
	"feat":      true,
	"ft":        true,
	"featuring": true,
	"vs":        true,
	"x":         true,
	"with":      true,
	"the":       true,
}

// artistSimilarity compares two artist names. It is the larger of two
// readings: similarity, which drops a featuring tail ("Disclosure feat. Sam
// Smith" is "Disclosure"), and the Jaccard similarity of all the words, the
// featured names included, without artistStopWords. Titles are not compared
// this way: in a title "and" and "the" are words like any other.
func artistSimilarity(a, b string) float64 {
	return max(similarity(a, b), jaccard(artistWords(a), artistWords(b)))
}

// artistWords is the word set of an artist name with brackets dropped, any
// featuring tail kept and artistStopWords removed. A name made of stop-words
// only (the band "The The") keeps its words.
func artistWords(s string) map[string]bool {
	all := words(s, true, false)
	if len(all) == 0 {
		all = words(s, false, false)
	}
	set := map[string]bool{}
	for _, w := range all {
		if !artistStopWords[w] {
			set[w] = true
		}
	}
	if len(set) == 0 {
		for _, w := range all {
			set[w] = true
		}
	}
	return set
}

// similarity is the Jaccard similarity of the two strings' word sets, after
// lower-casing and dropping brackets, "feat." tails and punctuation.
func similarity(a, b string) float64 {
	if x := strings.ToLower(strings.TrimSpace(a)); x != "" && x == strings.ToLower(strings.TrimSpace(b)) {
		return 1 // covers names with no words in them, such as "!!!"
	}
	return jaccard(wordSet(a), wordSet(b))
}

// jaccard is the share of the two sets' words that both hold; 0 when either
// is empty.
func jaccard(sa, sb map[string]bool) float64 {
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for w := range sa {
		if sb[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(sa)+len(sb)-inter)
}

// wordSet falls back to keeping bracketed text when dropping it leaves nothing,
// so a title like "(Intro)" still has words to compare.
func wordSet(s string) map[string]bool {
	words := tokens(s, true)
	if len(words) == 0 {
		words = tokens(s, false)
	}
	set := map[string]bool{}
	for _, w := range words {
		set[w] = true
	}
	return set
}

var (
	bracketed = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	// "feat." and "ft." end the name even with no space after the dot; the bare
	// words need one, so "feat" inside a name is left alone.
	featuring = regexp.MustCompile(`\s(?:(?:feat|ft)\.|(?:feat|ft|featuring)\s).*$`)
)

// foldDiacritics lower-cases s, decomposes it and drops the combining marks, so
// "Björk" and "Bjork" (or NFC and NFD spellings of one name) agree.
func foldDiacritics(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, strings.ToLower(norm.NFD.String(s)))
}

// tokens lower-cases s and folds it to a comparable form: decomposed, with
// combining marks dropped so "Björk" and "Bjork" (or NFC and NFD spellings of
// the same name) agree. Featuring tails and brackets go first, then apostrophes
// and dots are deleted inside words ("Don't" is "dont", "M.I.A." is "mia") and
// any other punctuation separates words.
func tokens(s string, stripBrackets bool) []string {
	return words(s, stripBrackets, true)
}

// words is tokens with the featuring tail kept when stripFeaturing is false.
func words(s string, stripBrackets, stripFeaturing bool) []string {
	s = foldDiacritics(s)
	if stripBrackets {
		s = bracketed.ReplaceAllString(s, " ")
	}
	if stripFeaturing {
		s = featuring.ReplaceAllString(s, "")
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\'' || r == '\u2019' || r == '.':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return r
		}
		return ' '
	}, s)
	return strings.Fields(s)
}

// maxTitleVariants is the most forms of one title a source is asked for.
const maxTitleVariants = 2

// neutralBrackets are the bracketed parts of a title that name no other
// version of the track than the one the databases file it under: leaving one
// out of a search finds the same recording. They are compared as keyText folds
// them. A bracket that is only a featuring credit is neutral too (see
// featuringCredit). Every other bracket ("... Remix", "... Version", a
// country) names something else: the title is a version title (see
// versionBrackets), and what is filed under the bare title is not that track.
var neutralBrackets = map[string]bool{
	"original mix":     true,
	"original":         true,
	"original version": true,
	"extended mix":     true,
	"extended":         true,
	"extended version": true,
	"radio edit":       true,
	"radio version":    true,
	"album version":    true,
	"single version":   true,
	// Added after the second real dry run, where "(Original Club Mix)" was
	// taken for a remix.
	"original club mix":     true,
	"club mix":              true,
	"original extended mix": true,
	"original radio edit":   true,
	"radio mix":             true,
	"main mix":              true,
	"album mix":             true,
	"single edit":           true,
	"explicit":              true,
	"clean":                 true,
}

var (
	// featuringCredit matches text that starts with a featuring credit, as the
	// inside of "(feat. D.R.A.M.)" does.
	featuringCredit = regexp.MustCompile(`(?i)^\s*(?:(?:feat|ft)\.|(?:feat|ft|featuring)\s)`)
	// featuringPart is a featuring credit outside brackets, up to the next
	// bracket or the end; inside a bracket, up to its end.
	featuringPart = regexp.MustCompile(`(?i)\s(?:(?:feat|ft)\.|(?:feat|ft|featuring)\s)[^()\[\]]*`)
)

// titleVariant is one form of a tag title to search a source for.
type titleVariant struct {
	Title string
	// Dropped lists, as written, the brackets left out of Title that are not
	// neutral (see neutralBrackets); nil when there are none.
	Dropped []string
}

// titleVariants derives from a tag title the titles to search for, in the
// order to try them, at most maxTitleVariants. The databases file a track
// under its bare title and seldom under what a tag adds in brackets, so a
// search for "Stayin Alive 1977 (Disco Purrfection Version)" finds nothing.
//
// The first is the title as tagged, without featuring credits: "(feat. X)"
// and "feat. X" name a guest, who belongs to the artist. The second, when it
// differs, has every bracketed part removed as well, and says which of them
// were not neutral. A title with no credit and no bracket yields itself alone,
// unchanged; so does one that would be left empty.
func titleVariants(title string) []titleVariant {
	first := withoutFeaturing(title)
	if strings.TrimSpace(first) == "" {
		first = title
	}
	variants := []titleVariant{{Title: first}}

	var dropped []string
	for _, b := range bracketed.FindAllString(first, -1) {
		if inner := keyText(b[1 : len(b)-1]); inner != "" && !neutralBrackets[inner] {
			dropped = append(dropped, b)
		}
	}
	if second := tidy(bracketed.ReplaceAllString(first, " ")); second != "" && second != tidy(first) {
		variants = append(variants, titleVariant{Title: second, Dropped: dropped})
	}
	return variants
}

// withoutFeaturing is s without its featuring credits, a bracketed "(feat. X)"
// and a bare "feat. X" alike, tidied; s itself, untouched, when it has none.
func withoutFeaturing(s string) string {
	out := bracketed.ReplaceAllStringFunc(s, func(b string) string {
		if featuringCredit.MatchString(b[1 : len(b)-1]) {
			return " "
		}
		return b
	})
	out = featuringPart.ReplaceAllString(out, " ")
	if out != s {
		out = tidy(out)
	}
	return out
}

// maxArtistVariants is the most forms of one artist a source is asked for.
const maxArtistVariants = 2

// artistSeparator is what joins several artists in one tag: a comma, "&",
// "vs", "vs.", "x" or "with" between spaces. "and" is not one: it is as often
// part of a name ("Kool And The Gang").
var artistSeparator = regexp.MustCompile(`(?i)\s*[,&]\s*|\s+(?:vs\.?|x|with)\s+`)

// artistVariants derives from a tag artist the artists to search for, in the
// order to try them, at most maxArtistVariants. A search for the artist with a
// featuring credit finds nothing ("Daft Punk feat. Pharrell Williams" found no
// master of "Get Lucky", "Daft Punk" two), so the artist as tagged is not
// among them when it carries one.
//
// The first is the artist without featuring credits. The second, when the
// first still joins several artists (see artistSeparator), is the first of
// them alone: "Macklemore & Ryan Lewis feat. Wanz" gives "Macklemore & Ryan
// Lewis" and then "Macklemore". An artist that would be left empty yields
// itself. Candidates are still scored against the artist as tagged, so a hit
// for the first artist alone may well score lower.
func artistVariants(artist string) []string {
	first := withoutFeaturing(artist)
	if strings.TrimSpace(first) == "" {
		first = artist
	}
	variants := []string{first}
	if at := artistSeparator.FindStringIndex(first); at != nil {
		if lead := strings.TrimSpace(first[:at[0]]); lead != "" && lead != strings.TrimSpace(first) {
			variants = append(variants, lead)
		}
	}
	return variants
}

// tidy trims s, collapses its whitespace and closes the gap a removed part
// left before a closing bracket.
func tidy(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer(" )", ")", " ]", "]").Replace(s)
}
