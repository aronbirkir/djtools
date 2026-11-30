package enrich

import (
	"regexp"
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
}

// popularityShare is the share of the most popular tied candidate's
// Popularity a candidate needs to stay in the running (see Rank).
const popularityShare = 0.10

// Rank picks the best candidate. The score is the artist similarity (see
// artistSimilarity), times the title similarity when the candidate carries a
// track title.
//
// Candidates sharing the best score are told apart like this. When any of them
// has a Popularity, only those with at least popularityShare of the largest
// stay in: the release everybody owns is the one meant, and an obscure
// pressing must not win on its year. Among those left the earliest known year
// wins, which is the original rather than a reissue; then the higher
// Popularity; then source order. With no Popularity anywhere (MusicBrainz has
// none) that is the earliest known year, then source order.
func Rank(q Query, cands []Candidate) (Match, bool) {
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
	return Match{Candidate: pickTied(tied), Score: best, Band: bandFor(best)}, true
}

// pickTied chooses among candidates with the same score (see Rank). tied is
// not empty.
func pickTied(tied []Candidate) Candidate {
	most := 0
	for _, c := range tied {
		most = max(most, c.Popularity)
	}
	floor := popularityShare * float64(most)
	var pick Candidate
	found := false
	for _, c := range tied {
		if float64(c.Popularity) < floor {
			continue
		}
		if !found || earlier(c.Year, pick.Year) || (c.Year == pick.Year && c.Popularity > pick.Popularity) {
			pick, found = c, true
		}
	}
	return pick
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

// approxPrefix opens the note on a candidate that was found only by leaving
// brackets out of the search; the brackets left out follow it.
const approxPrefix = "without "

// neutralBrackets are the bracketed parts of a title that name no other
// version of the track than the one the databases file it under: leaving one
// out of a search finds the same recording. They are compared as keyText folds
// them. A bracket that is only a featuring credit is neutral too (see
// featuringCredit). Every other bracket ("... Remix", "... Version", a
// country) names something else, and a match found without it is approximate.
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

// approx is the note for a candidate found under this variant (see
// Candidate.Approx): empty unless a bracket that is not neutral was dropped.
func (v titleVariant) approx() string {
	if len(v.Dropped) == 0 {
		return ""
	}
	return approxPrefix + strings.Join(v.Dropped, " ")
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

// noted returns cands with Approx set to approx on each; cands itself when
// there is nothing to note.
func noted(cands []Candidate, approx string) []Candidate {
	if approx == "" {
		return cands
	}
	for i := range cands {
		cands[i].Approx = approx
	}
	return cands
}
