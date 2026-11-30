package enrich

import (
	"regexp"
	"strings"
	"unicode"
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
	switch {
	case best.Score >= StrongThreshold:
		best.Band = BandStrong
	case best.Score >= MediumThreshold:
		best.Band = BandMedium
	}
	return best, true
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

func wordSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range tokens(s) {
		set[w] = true
	}
	return set
}

var (
	bracketed = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	featuring = regexp.MustCompile(`\s(?:feat\.?|ft\.?|featuring)\s.*$`)
)

func tokens(s string) []string {
	s = strings.ToLower(s)
	s = bracketed.ReplaceAllString(s, " ")
	s = featuring.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, s)
	return strings.Fields(s)
}
