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

// Rank picks the best candidate. The score is the artist similarity, times the
// title similarity when the candidate carries a track title. Equal scores are
// broken in favour of the earliest known year, which is the original release
// rather than a reissue; after that, source order wins.
func Rank(q Query, cands []Candidate) (Match, bool) {
	var best Match
	found := false
	for _, c := range cands {
		m := Match{Candidate: c, Score: score(q, c)}
		if !found || m.Score > best.Score ||
			(m.Score == best.Score && earlier(c.Year, best.Candidate.Year)) {
			best, found = m, true
		}
	}
	if !found {
		return Match{}, false
	}
	best.Band = bandFor(best.Score)
	return best, true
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
	s := similarity(q.Artist, c.Artist)
	if c.Title != "" {
		s *= similarity(q.Title, c.Title)
	}
	return s
}

// similarity is the Jaccard similarity of the two strings' word sets, after
// lower-casing and dropping brackets, "feat." tails and punctuation.
func similarity(a, b string) float64 {
	if x := strings.ToLower(strings.TrimSpace(a)); x != "" && x == strings.ToLower(strings.TrimSpace(b)) {
		return 1 // covers names with no words in them, such as "!!!"
	}
	sa, sb := wordSet(a), wordSet(b)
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
	s = foldDiacritics(s)
	if stripBrackets {
		s = bracketed.ReplaceAllString(s, " ")
	}
	s = featuring.ReplaceAllString(s, "")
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
