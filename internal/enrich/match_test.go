package enrich

import (
	"math"
	"testing"
)

func TestSimilarity(t *testing.T) {
	tests := []struct {
		name, a, b string
		want       float64
	}{
		{"identical", "Daft Punk", "Daft Punk", 1},
		{"case and punctuation", "DAFT-PUNK!", "daft punk", 1},
		{"featuring is dropped", "Disclosure feat. Sam Smith", "Disclosure", 1},
		{"brackets are dropped", "Nirvana (2)", "Nirvana", 1},
		{"disjoint", "Daft Punk", "Justice", 0},
		{"empty", "", "Justice", 0},
		// Tuning candidate: a " - Radio Edit" suffix is not dropped like a
		// bracketed one, so it lowers the score. Pinned, not endorsed.
		{"loose title with dash suffix", "One More Time - Radio Edit", "One More Time", 3.0 / 5},
		{"partial", "Daft Punk", "Daft Punk Tribute", 2.0 / 3},
		{"diaeresis folded", "Röyksopp", "Royksopp", 1},
		{"umlaut folded", "Björk", "Bjork", 1},
		{"NFC vs NFD", "Beyonc\u00e9", "Beyonce\u0301", 1},
		{"combining mark does not split a word", "Bjo\u0308rk", "Bjork", 1},
		{"apostrophe deleted", "Don't Stop", "Dont Stop", 1},
		{"curly apostrophe deleted", "Don\u2019t Stop", "Dont Stop", 1},
		{"dots deleted", "M.I.A.", "MIA", 1},
		{"all-bracket string matches itself", "(Intro)", "(Intro)", 1},
		{"square-bracket string matches itself", "[Untitled]", "[Untitled]", 1},
		{"punctuation-only string matches itself", "!!!", "!!!", 1},
		{"identical up to case and padding with no tokens", " !!! ", "!!!", 1},
		{"different all-bracket strings differ", "(Intro)", "(Outro)", 0},
		{"empty never matches empty", "", "", 0},
		{"feat. without following space", "Disclosure feat.Sam Smith", "Disclosure", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := similarity(tc.a, tc.b); math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("similarity(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestRankBands(t *testing.T) {
	q := Query{Artist: "Daft Punk", Title: "One More Time"}
	tests := []struct {
		name string
		c    Candidate
		want Band
	}{
		{"exact artist", Candidate{Artist: "Daft Punk"}, BandStrong},
		{"partial artist", Candidate{Artist: "Daft Punk Tribute"}, BandMedium},
		{"other artist", Candidate{Artist: "Justice"}, BandWeak},
		{"right artist, wrong track", Candidate{Artist: "Daft Punk", Title: "Something Else Entirely"}, BandWeak},
		{"right artist and track", Candidate{Artist: "Daft Punk", Title: "One More Time (Radio Edit)"}, BandStrong},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := Rank(q, []Candidate{tc.c})
			if !ok || m.Band != tc.want {
				t.Errorf("band = %v (ok=%v), want %v", m.Band, ok, tc.want)
			}
		})
	}
}

func TestRankMatchesTitleThatIsAllBrackets(t *testing.T) {
	m, ok := Rank(Query{Artist: "Daft Punk", Title: "(Intro)"},
		[]Candidate{{Artist: "Daft Punk", Title: "(Intro)"}})
	if !ok || m.Band != BandStrong {
		t.Errorf("band = %v score = %v (ok=%v), want strong", m.Band, m.Score, ok)
	}
}

func TestRankPrefersEarliestYearAmongEqualScores(t *testing.T) {
	q := Query{Artist: "A B", Title: "T"}
	m, ok := Rank(q, []Candidate{
		{Artist: "A B", Year: 2019},
		{Artist: "A B", Year: 2010},
		{Artist: "A B", Year: 0},
	})
	if !ok || m.Candidate.Year != 2010 {
		t.Errorf("Year = %d (ok=%v), want 2010", m.Candidate.Year, ok)
	}
}

func TestRankEarliestYearWhenUnknownYearComesFirst(t *testing.T) {
	q := Query{Artist: "A B", Title: "T"}
	m, ok := Rank(q, []Candidate{
		{Artist: "A B", Year: 0},
		{Artist: "A B", Year: 2005},
	})
	if !ok || m.Candidate.Year != 2005 {
		t.Errorf("Year = %d (ok=%v), want 2005", m.Candidate.Year, ok)
	}
}

func TestRankEmptyQueryArtistIsWeak(t *testing.T) {
	m, ok := Rank(Query{Title: "T"}, []Candidate{{Artist: "Daft Punk", Title: "T"}})
	if !ok || m.Band != BandWeak {
		t.Errorf("band = %v (ok=%v), want %v", m.Band, ok, BandWeak)
	}
}

func TestBandForBoundaries(t *testing.T) {
	tests := []struct {
		name  string
		score float64
		want  Band
	}{
		{"exactly strong", StrongThreshold, BandStrong},
		{"just below strong", math.Nextafter(StrongThreshold, 0), BandMedium},
		{"exactly medium", MediumThreshold, BandMedium},
		{"just below medium", math.Nextafter(MediumThreshold, 0), BandWeak},
		{"zero", 0, BandWeak},
		{"perfect", 1, BandStrong},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := bandFor(tc.score); got != tc.want {
				t.Errorf("bandFor(%v) = %v, want %v", tc.score, got, tc.want)
			}
		})
	}
}

func TestRankPrefersBetterScoreOverEarlierYear(t *testing.T) {
	q := Query{Artist: "Daft Punk", Title: "T"}
	m, _ := Rank(q, []Candidate{
		{Artist: "Daft Punk Tribute", Year: 1990},
		{Artist: "Daft Punk", Year: 2000},
	})
	if m.Candidate.Year != 2000 {
		t.Errorf("Year = %d, want 2000", m.Candidate.Year)
	}
}

func TestRankNoCandidates(t *testing.T) {
	if _, ok := Rank(Query{Artist: "A", Title: "T"}, nil); ok {
		t.Error("Rank with no candidates must report ok=false")
	}
}

func TestBandString(t *testing.T) {
	seen := map[string]bool{}
	for _, b := range []Band{BandWeak, BandMedium, BandStrong} {
		s := b.String()
		if s == "" || seen[s] {
			t.Errorf("Band %d has empty or duplicate name %q", b, s)
		}
		seen[s] = true
	}
}
