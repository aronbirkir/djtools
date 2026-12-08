package enrich

import (
	"math"
	"reflect"
	"strings"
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

// artistScore is how Rank scores an artist alone: the candidate has no title.
func artistScore(tag, candidate string) float64 {
	return score(Query{Artist: tag, Title: "T"}, Candidate{Artist: candidate})
}

// The first two pairs are from the first real dry run (2026-11-30): the tag's
// spelling on the left, Discogs's on the right.
func TestArtistSimilarityIgnoresConnectiveWords(t *testing.T) {
	tests := []struct {
		name, tag, candidate string
		want                 float64
	}{
		{"& and And", "Prince & The Revolution", "Prince And The Revolution", 1},
		{"comma and Feat.", "Gorillaz, D.R.A.M.", "Gorillaz Feat. D.R.A.M.", 1},
		{"a featuring tail on one side only", "Disclosure feat. Sam Smith", "Disclosure", 1},
		{"a leading The", "The Chemical Brothers", "Chemical Brothers", 1},
		{"another word still counts", "Daft Punk", "Daft Punk Tribute", 2.0 / 3},
		{"disjoint", "Justice", "Daft Punk", 0},
		{"a name of stop-words only keeps its words", "The The", "The The", 1},
		{"a name of stop-words only is not everybody", "The The", "Daft Punk", 0},
		// As before: here the shared "the" is the first name's only word.
		{"a name of stop-words only against one with more", "The The", "The Chemical Brothers", 1.0 / 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := artistScore(tc.tag, tc.candidate)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("artist score of %q against %q = %v, want %v", tc.tag, tc.candidate, got, tc.want)
			}
			if back := artistScore(tc.candidate, tc.tag); math.Abs(back-got) > 1e-9 {
				t.Errorf("the score depends on the side: %v one way, %v the other", got, back)
			}
		})
	}
	if s := artistScore("Daft Punk", "Daft Punk Tribute"); s >= StrongThreshold {
		t.Errorf("an artist with a word more scores %v, which is strong (%v)", s, StrongThreshold)
	}
}

// Every word in the set is ignored between two names, whatever its case.
func TestEveryArtistStopWordIsIgnored(t *testing.T) {
	if len(artistStopWords) == 0 {
		t.Fatal("no stop-words")
	}
	for w := range artistStopWords {
		with := "Alpha " + strings.ToUpper(w) + " Beta"
		if got := artistScore(with, "Alpha Beta"); got != 1 {
			t.Errorf("stop-word %q: %q against %q scores %v, want 1", w, with, "Alpha Beta", got)
		}
	}
}

// Titles are compared as before: a connective word in a title is a word.
func TestTitleSimilarityKeepsConnectiveWords(t *testing.T) {
	q := Query{Artist: "A B", Title: "Me And You"}
	if got, want := score(q, Candidate{Artist: "A B", Title: "Me You"}), 2.0/3; math.Abs(got-want) > 1e-9 {
		t.Errorf("score = %v, want %v: the title lost a word", got, want)
	}
}

// pick is the label of the candidate Rank chooses among cands, which all have
// the query's artist and so the same score.
func pick(t *testing.T, cands ...Candidate) string {
	t.Helper()
	q := Query{Artist: "A B", Title: "T"}
	for i := range cands {
		cands[i].Artist = q.Artist
	}
	m, ok := Rank(q, cands)
	if !ok {
		t.Fatal("no match")
	}
	return m.Candidate.Label
}

func TestRankTieBreakWeighsPopularity(t *testing.T) {
	const most = 1000
	atShare := int(popularityShare * most)
	if atShare < 2 || float64(atShare) != popularityShare*most {
		t.Fatalf("test is broken: %v of %d is not a whole number above 1", popularityShare, most)
	}
	tests := []struct {
		name  string
		cands []Candidate
		want  string
	}{
		{"an obscure earlier pressing loses to the popular original", []Candidate{
			{Label: "obscure", Year: 1970, Popularity: atShare - 1},
			{Label: "original", Year: 1976, Popularity: most},
			{Label: "reissue", Year: 1979, Popularity: atShare - 1}}, "original"},
		{"among the popular enough, the earliest year wins", []Candidate{
			{Label: "popular reissue", Year: 2000, Popularity: most},
			{Label: "original", Year: 1990, Popularity: atShare}}, "original"},
		{"exactly the share is enough", []Candidate{
			{Label: "later", Year: 2000, Popularity: most},
			{Label: "at the share", Year: 1999, Popularity: atShare}}, "at the share"},
		{"an unknown year loses to a known one", []Candidate{
			{Label: "undated", Popularity: most},
			{Label: "dated", Year: 1985, Popularity: atShare}}, "dated"},
		{"the same year goes to the more popular", []Candidate{
			{Label: "less", Year: 1985, Popularity: atShare},
			{Label: "more", Year: 1985, Popularity: most}}, "more"},
		{"all undated goes to the more popular", []Candidate{
			{Label: "less", Popularity: atShare},
			{Label: "more", Popularity: most}}, "more"},
		{"all equal goes to source order", []Candidate{
			{Label: "first", Year: 1985, Popularity: most},
			{Label: "second", Year: 1985, Popularity: most}}, "first"},
		{"an unknown popularity beside known ones is not popular enough", []Candidate{
			{Label: "unknown", Year: 1960},
			{Label: "known", Year: 1976, Popularity: most}}, "known"},
		{"with no popularity at all the earliest year wins, as before", []Candidate{
			{Label: "later", Year: 2019}, {Label: "earliest", Year: 2010}, {Label: "undated"}}, "earliest"},
		{"with no popularity and no years, source order", []Candidate{
			{Label: "first"}, {Label: "second"}}, "first"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := pick(t, tc.cands...); got != tc.want {
				t.Errorf("picked %q, want %q", got, tc.want)
			}
		})
	}
}

// Popularity only settles ties: a better score still wins.
func TestRankPrefersBetterScoreOverPopularity(t *testing.T) {
	q := Query{Artist: "Daft Punk", Title: "T"}
	m, _ := Rank(q, []Candidate{
		{Artist: "Daft Punk Tribute", Label: "popular", Year: 1990, Popularity: 100000},
		{Artist: "Daft Punk", Label: "right", Year: 2000, Popularity: 1},
	})
	if m.Candidate.Label != "right" {
		t.Errorf("picked %q, want the better score", m.Candidate.Label)
	}
}

// Titles from the first real dry run (2026-11-30): every track that found
// nothing had a bracket in its title.
func TestTitleVariants(t *testing.T) {
	plain := func(title string) titleVariant { return titleVariant{Title: title} }
	tests := []struct {
		title string
		want  []titleVariant
	}{
		{"Stayin Alive 1977 (Disco Purrfection Version)", []titleVariant{
			plain("Stayin Alive 1977 (Disco Purrfection Version)"),
			{Title: "Stayin Alive 1977", Dropped: []string{"(Disco Purrfection Version)"}}}},
		{"Bonga (Original Mix)", []titleVariant{plain("Bonga (Original Mix)"), plain("Bonga")}},
		{"Andromeda (feat. D.R.A.M.) (Purple Disco Machine Remix)", []titleVariant{
			plain("Andromeda (Purple Disco Machine Remix)"),
			{Title: "Andromeda", Dropped: []string{"(Purple Disco Machine Remix)"}}}},
		{"Voyage Voyage (France)", []titleVariant{
			plain("Voyage Voyage (France)"),
			{Title: "Voyage Voyage", Dropped: []string{"(France)"}}}},
		{"Track (DJ Pantelis Remix) [Extended Mix]", []titleVariant{
			plain("Track (DJ Pantelis Remix) [Extended Mix]"),
			{Title: "Track", Dropped: []string{"(DJ Pantelis Remix)"}}}},
		{"Track (One Remix) (Another Version)", []titleVariant{
			plain("Track (One Remix) (Another Version)"),
			{Title: "Track", Dropped: []string{"(One Remix)", "(Another Version)"}}}},
		// No brackets: one variant, the title exactly as tagged.
		{"Latch", []titleVariant{plain("Latch")}},
		{"  Latch  ", []titleVariant{plain("  Latch  ")}},
		// A featuring credit is dropped from the first variant, bracketed or not.
		{"Latch feat. Sam Smith", []titleVariant{plain("Latch")}},
		{"Latch (Feat. Sam Smith)", []titleVariant{plain("Latch")}},
		{"Latch [ft. Sam Smith]", []titleVariant{plain("Latch")}},
		{"Latch featuring Sam Smith (Radio Edit)", []titleVariant{plain("Latch (Radio Edit)"), plain("Latch")}},
		{"Latch (Some Remix feat. Sam Smith)", []titleVariant{
			plain("Latch (Some Remix)"),
			{Title: "Latch", Dropped: []string{"(Some Remix)"}}}},
		// "feat" inside a word is not a credit.
		{"Defeat The Featherweight", []titleVariant{plain("Defeat The Featherweight")}},
		// A title that is all brackets keeps them: there is nothing else to send.
		{"(Intro)", []titleVariant{plain("(Intro)")}},
		{"(feat. Somebody)", []titleVariant{plain("(feat. Somebody)")}},
		{"", []titleVariant{plain("")}},
	}
	for _, tc := range tests {
		got := titleVariants(tc.title)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("titleVariants(%q) =\n%+v\nwant\n%+v", tc.title, got, tc.want)
		}
		if len(got) == 0 || len(got) > maxTitleVariants {
			t.Errorf("titleVariants(%q) has %d variants, want 1 to %d", tc.title, len(got), maxTitleVariants)
		}
	}
}

// The first eight are the artist tags that found nothing in the second real
// dry run (2026-11-30).
func TestArtistVariants(t *testing.T) {
	tests := []struct {
		artist string
		want   []string
	}{
		{"Daft Punk feat. Pharrell Williams", []string{"Daft Punk"}},
		{"Major Lazer feat. MØ & DJ Snake", []string{"Major Lazer"}},
		{"Macklemore & Ryan Lewis feat. Wanz", []string{"Macklemore & Ryan Lewis", "Macklemore"}},
		{"Christian Falk Feat. Robyn", []string{"Christian Falk"}},
		{"Erick E Ft. Gina J", []string{"Erick E"}},
		{"Fatboy Slim Feat Lazy Rich", []string{"Fatboy Slim"}},
		{"Kortezman Feat. Rozalla", []string{"Kortezman"}},
		{"Crazibiza, Jerome Robins vs. Hysteric Ego", []string{"Crazibiza, Jerome Robins vs. Hysteric Ego", "Crazibiza"}},
		{"Simon & Garfunkel", []string{"Simon & Garfunkel", "Simon"}},
		// "and" joins nothing: it is part of the name.
		{"Kool And The Gang", []string{"Kool And The Gang"}},
		{"Daft Punk", []string{"Daft Punk"}},
		{"  Daft Punk  ", []string{"  Daft Punk  "}},
		// Every other way of writing the credit, and of joining artists.
		{"Disclosure ft Sam Smith", []string{"Disclosure"}},
		{"Disclosure featuring Sam Smith", []string{"Disclosure"}},
		{"Disclosure FEAT.Sam Smith", []string{"Disclosure"}},
		{"Disclosure (feat. Sam Smith)", []string{"Disclosure"}},
		{"Disclosure [Ft. Sam Smith]", []string{"Disclosure"}},
		{"Alpha vs Beta", []string{"Alpha vs Beta", "Alpha"}},
		{"Alpha VS. Beta", []string{"Alpha VS. Beta", "Alpha"}},
		{"Alpha x Beta", []string{"Alpha x Beta", "Alpha"}},
		{"Alpha X Beta", []string{"Alpha X Beta", "Alpha"}},
		{"Alpha with Beta", []string{"Alpha with Beta", "Alpha"}},
		{"Alpha,Beta", []string{"Alpha,Beta", "Alpha"}},
		// A separator needs something on both sides, and words around it.
		{"Xavier Maxwell", []string{"Xavier Maxwell"}},
		{"Defeat Featherweight", []string{"Defeat Featherweight"}},
		// Nothing would be left: the artist as tagged.
		{"(feat. Somebody)", []string{"(feat. Somebody)"}},
		{"", []string{""}},
	}
	for _, tc := range tests {
		got := artistVariants(tc.artist)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("artistVariants(%q) = %q, want %q", tc.artist, got, tc.want)
		}
		if len(got) == 0 || len(got) > maxArtistVariants {
			t.Errorf("artistVariants(%q) has %d variants, want 1 to %d", tc.artist, len(got), maxArtistVariants)
		}
	}
}

// Every bracket in the neutral set is dropped without naming a version,
// however it is cased or punctuated; a remix beside it still is one.
func TestNeutralBracketsAreDroppedWithoutANote(t *testing.T) {
	if len(neutralBrackets) == 0 {
		t.Fatal("no neutral brackets")
	}
	for n := range neutralBrackets {
		for _, bracket := range []string{"(" + strings.ToUpper(n) + ")", "[" + strings.ReplaceAll(n, " ", "-") + "]"} {
			got := titleVariants("Track " + bracket)
			if len(got) != 2 || got[1].Title != "Track" || got[1].Dropped != nil || isVersionTitle("Track "+bracket) {
				t.Errorf("%s: variants %+v; want %q, and no version named", bracket, got, "Track")
			}
			got = titleVariants("Track (Somebody Remix) " + bracket)
			if len(got) != 2 || !reflect.DeepEqual(got[1].Dropped, []string{"(Somebody Remix)"}) {
				t.Errorf("%s beside a remix: variants %+v; want only the remix noted", bracket, got)
			}
		}
	}
}

// In the second real dry run "Acid As 303 (Original Club Mix)" was taken for
// a remix.
func TestAnOriginalClubMixIsNotAVersion(t *testing.T) {
	const title = "Acid As 303 (Original Club Mix)"
	want := []titleVariant{{Title: title}, {Title: "Acid As 303"}}
	if got := titleVariants(title); !reflect.DeepEqual(got, want) || isVersionTitle(title) {
		t.Errorf("titleVariants(%q) = %+v (a version title: %v); want %+v and no version", title, got, isVersionTitle(title), want)
	}
}

func TestVersionBracketsAreTheOnesThatAreNotNeutral(t *testing.T) {
	for title, want := range map[string][]string{
		"Andromeda (feat. D.R.A.M.) (Purple Disco Machine Remix)": {"(Purple Disco Machine Remix)"},
		"Hymn for the Weekend (Seeb Remix)":                       {"(Seeb Remix)"},
		"Track (One Remix) [Another Version] (Radio Edit)":        {"(One Remix)", "[Another Version]"},
		"Levels (Original Mix)":                                   nil,
		"Latch (feat. Sam Smith)":                                 nil,
		"Latch":                                                   nil,
		"(Intro)":                                                 nil,
	} {
		if got := versionBrackets(title); !reflect.DeepEqual(got, want) || isVersionTitle(title) != (want != nil) {
			t.Errorf("versionBrackets(%q) = %q (a version title: %v), want %q", title, got, isVersionTitle(title), want)
		}
	}
}

// A release is the track when it is filed under the track's own title: for a
// remix, with the remix named.
func TestIsTrack(t *testing.T) {
	release := func(title string) Candidate { return Candidate{Artist: "A", Release: title} }
	tests := []struct {
		title string
		c     Candidate
		want  bool
	}{
		{"Valerie Ft. Amy Winehouse", release("Valerie"), true},
		{"Valerie Ft. Amy Winehouse", release("Version"), false},
		{"Levels (Original Mix)", release("Levels"), true},
		{"Levels", release("Levels (Radio Edit)"), true},
		{"Hymn for the Weekend (Seeb Remix)", release("Hymn For The Weekend"), false},
		{"Hymn for the Weekend (Seeb Remix)", release("A Head Full Of Dreams"), false},
		{"Hymn for the Weekend (Seeb Remix)", release("Hymn For The Weekend (Seeb Remix)"), true},
		{"Hymn for the Weekend (Seeb Remix)", release("Hymn For The Weekend [Seeb Remix] (Radio Edit)"), true},
		{"Hymn for the Weekend (Seeb Remix)", release("Hymn For The Weekend (Another Remix)"), false},
		{"Andromeda (feat. D.R.A.M.) (Bonobo Remix)", release("Andromeda (Bonobo Remix)"), true},
		// A candidate with no release title: a recording titled as the version
		// is that version; for a plain title there is nothing to tell by.
		{"Hymn for the Weekend (Seeb Remix)", Candidate{Artist: "A", Title: "Hymn for the Weekend (Seeb Remix)"}, true},
		{"Hymn for the Weekend (Seeb Remix)", Candidate{Artist: "A", Title: "Hymn for the Weekend"}, false},
		{"Hymn for the Weekend (Seeb Remix)", Candidate{Artist: "A"}, false},
		{"Valerie", Candidate{Artist: "A", Title: "Valerie"}, false},
	}
	for _, tc := range tests {
		if got := isTrack(Query{Artist: "A", Title: tc.title}, tc.c); got != tc.want {
			t.Errorf("isTrack(%q, release %q, title %q) = %v, want %v", tc.title, tc.c.Release, tc.c.Title, got, tc.want)
		}
	}
}

// A single that names several tracks ("A / B", how Discogs titles a double
// A-side) is the track when any of its parts is.
func TestIsTrackSplitsAMultiTrackRelease(t *testing.T) {
	join := func(parts ...string) string { return strings.Join(parts, releaseTrackSeparator) }
	tests := []struct {
		name, title, release string
		want                 bool
	}{
		{"first part", "Daddy Cool", join("Daddy Cool", "No Women No Cry"), true},
		{"second part", "No Women No Cry", join("Daddy Cool", "No Women No Cry"), true},
		{"no part", "Rasputin", join("Daddy Cool", "No Women No Cry"), false},
		{"punctuated title", "Dr. Love", join("Dr Love", "Let No Man Put Asunder"), true},
		{"three parts, the last", "Dr. Love", join("Let No Man Put Asunder", "Love Thang", "Dr. Love"), true},
		{"three parts, the middle", "Love Thang", join("Let No Man Put Asunder", "Love Thang", "Dr. Love"), true},
		{"a slash with no spaces is not a separator", "Daddy Cool", "Daddy Cool/No Women No Cry", false},
		{"no separator, as before", "Daddy Cool", "Daddy Cool", true},
		{"a version query, the matching part", "Andromeda (Bonobo Remix)", join("Andromeda (Bonobo Remix)", "Andromeda (ZHU Remix)"), true},
		{"a version query, the other part", "Andromeda (ZHU Remix)", join("Andromeda (Bonobo Remix)", "Andromeda (ZHU Remix)"), true},
		{"a version query, neither part", "Andromeda (Seeb Remix)", join("Andromeda (Bonobo Remix)", "Andromeda (ZHU Remix)"), false},
		{"a version query, the original only", "Andromeda (Bonobo Remix)", join("Andromeda", "Andromeda (ZHU Remix)"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := Candidate{Artist: "A", Release: tc.release}
			if got := isTrack(Query{Artist: "A", Title: tc.title}, c); got != tc.want {
				t.Errorf("isTrack(%q, release %q) = %v, want %v", tc.title, tc.release, got, tc.want)
			}
		})
	}
}

// A release named as a remix is another version: it is not the single of the
// plain title, whatever it is compared with.
func TestARemixReleaseIsNotTheSingleOfThePlainTitle(t *testing.T) {
	join := func(parts ...string) string { return strings.Join(parts, releaseTrackSeparator) }
	tests := []struct {
		name, title, release string
		want                 bool
	}{
		{"plain", "Levels", "Levels", true},
		{"a neutral bracket", "Levels", "Levels (Radio Edit)", true},
		{"a remix", "Levels", "Levels (Some Remix)", false},
		{"a square-bracketed remix", "Levels", "Levels [Some Remix]", false},
		{"a neutral query bracket, a remix release", "Levels (Original Mix)", "Levels (Some Remix)", false},
		{"a remix and a neutral bracket", "Levels", "Levels (Some Remix) (Radio Edit)", false},
		{"a remix part beside the plain one", "Levels", join("Levels (Some Remix)", "Levels"), true},
		{"a remix part beside another track", "Levels", join("Levels (Some Remix)", "Other"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := Candidate{Artist: "A", Release: tc.release}
			if got := isTrack(Query{Artist: "A", Title: tc.title}, c); got != tc.want {
				t.Errorf("isTrack(%q, release %q) = %v, want %v", tc.title, tc.release, got, tc.want)
			}
		})
	}
}

// Among equal scores a release of the track goes before any album, whatever
// the album's popularity or year; with none, the order is as it was.
func TestRankPrefersTheReleaseThatIsTheTrack(t *testing.T) {
	q := Query{Artist: "A B", Title: "The Track"}
	album := Candidate{Artist: q.Artist, Release: "The Album", Year: 1990, Popularity: 100000}
	single := Candidate{Artist: q.Artist, Release: q.Title, Year: 1991, Popularity: 1}
	reissue := Candidate{Artist: q.Artist, Release: q.Title, Year: 2005, Popularity: 500}
	if m, _ := Rank(q, []Candidate{album, reissue, single}); !reflect.DeepEqual(m.Candidate, reissue) || m.OtherVersion {
		// Among the singles the usual order: the first single has too few owners.
		t.Errorf("picked %+v, want the popular enough single %+v", m.Candidate, reissue)
	}
	if m, _ := Rank(q, []Candidate{album, single}); !reflect.DeepEqual(m.Candidate, single) {
		t.Errorf("picked %+v, want the single %+v", m.Candidate, single)
	}
	other := Candidate{Artist: q.Artist, Release: "Another Album", Year: 1980, Popularity: 20000}
	if m, _ := Rank(q, []Candidate{album, other}); !reflect.DeepEqual(m.Candidate, other) {
		t.Errorf("with no single: picked %+v, want the earliest popular enough %+v", m.Candidate, other)
	}
	// A better score still wins over a single.
	tribute := Candidate{Artist: "A B Tribute", Release: q.Title}
	if m, _ := Rank(q, []Candidate{tribute, album}); !reflect.DeepEqual(m.Candidate, album) {
		t.Errorf("picked %+v, want the better score %+v", m.Candidate, album)
	}
}

// A bracket that only repeats the track's artists names no other version:
// "This Girl (Kungs vs Cookin' On 3 Burners)" is the single "This Girl". A
// bracket with any other word in it still does.
func TestABracketNamingTheArtistsIsNotAVersion(t *testing.T) {
	kungs := "Kungs & Cookin' On 3 Burners"
	tests := []struct {
		name, artist, title, release string
		want                         bool
	}{
		{"the artists", kungs, "This Girl (Kungs vs Cookin' On 3 Burners) [Extended]", "This Girl", true},
		{"one of the artists", kungs, "This Girl (Kungs)", "This Girl", true},
		{"the artist's own remix", "Avicii", "Levels (Avicii Remix)", "Levels", false},
		{"somebody else", kungs, "This Girl (Seeb)", "This Girl", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q := Query{Artist: tc.artist, Title: tc.title}
			c := Candidate{Artist: tc.artist, Release: tc.release}
			if got := isTrack(q, c); got != tc.want {
				t.Errorf("isTrack(%q by %q, release %q) = %v, want %v", tc.title, tc.artist, tc.release, got, tc.want)
			}
			if m, ok := Rank(q, []Candidate{c}); !ok || m.OtherVersion == tc.want {
				t.Errorf("Rank(%q by %q).OtherVersion = %v, want %v", tc.title, tc.artist, m.OtherVersion, !tc.want)
			}
		})
	}
}

// A release whose one title holds the separator ("One Day / Reckoning Song
// (Wankelmut Remix)") is compared whole as well as part by part, and "RMX" is
// read as "Remix".
func TestIsTrackReadsAReleaseWithASeparatorWholeToo(t *testing.T) {
	join := func(parts ...string) string { return strings.Join(parts, releaseTrackSeparator) }
	title := "One Day Reckoning Song (Wankelmut Remix) (Club Mix)"
	tests := []struct {
		name, title, release string
		want                 bool
	}{
		{"whole, version in the last part", title, join("One Day", "Reckoning Song (Wankelmut Remix)"), true},
		{"whole, parts the other way round, RMX", title, join("Reckoning Song", "One Day (Wankelmut RMX)"), true},
		{"whole, without the version", title, join("One Day", "Reckoning Song"), false},
		{"plain title, whole", "One Day Reckoning Song", join("One Day", "Reckoning Song"), true},
		{"plain title, whole is a remix", "One Day Reckoning Song", join("One Day", "Reckoning Song (Wankelmut Remix)"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := Candidate{Artist: "A", Release: tc.release}
			if got := isTrack(Query{Artist: "A", Title: tc.title}, c); got != tc.want {
				t.Errorf("isTrack(%q, release %q) = %v, want %v", tc.title, tc.release, got, tc.want)
			}
		})
	}
}
