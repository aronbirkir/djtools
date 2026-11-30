package enrich

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testArtist = "Test Artist"
	testTitle  = "Test Track"
)

var testQuery = Query{Artist: testArtist, Title: testTitle}

func strongCandidate() Candidate {
	return Candidate{Source: "fake", Artist: testArtist, Genres: []string{"Electronic"},
		Styles: []string{"Deep House"}, Label: "Test Label", Year: 2015}
}

func buildOne(t *testing.T, f Fields, src Source) *Plan {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, f)
	p, err := Build(context.Background(), []Track{{Path: path}}, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func hasReason(skips []Skip, reason string) bool {
	for _, s := range skips {
		if strings.HasPrefix(s.Reason, reason) {
			return true
		}
	}
	return false
}

func TestBuildProposesStyleLabelAndYear(t *testing.T) {
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p := buildOne(t, Fields{Genre: GenericGenres[0]}, src)
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d, skipped %v", len(p.Entries), p.Skipped)
	}
	e := p.Entries[0]
	if e.Band != BandStrong {
		t.Errorf("band = %v", e.Band)
	}
	if e.Old.Genre != GenericGenres[0] || e.New != (Fields{Genre: "Deep House", Label: "Test Label", Year: "2015"}) {
		t.Errorf("old %+v new %+v", e.Old, e.New)
	}
}

func TestBuildKeepsSpecificGenreAndExistingValues(t *testing.T) {
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p := buildOne(t, Fields{Genre: "Techno", Year: "1999"}, src)
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d", len(p.Entries))
	}
	if want := (Fields{Label: "Test Label"}); p.Entries[0].New != want {
		t.Errorf("New = %+v, want only the missing label %+v", p.Entries[0].New, want)
	}
}

func TestBuildBroadGenreOnlyReplacesAnEmptyGenre(t *testing.T) {
	c := strongCandidate()
	c.Styles = nil
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}

	p := buildOne(t, Fields{Genre: GenericGenres[0], Label: "L", Year: "2000"}, src)
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("a generic genre must not be replaced by a broad one: %+v %v", p.Entries, p.Skipped)
	}
	p = buildOne(t, Fields{Label: "L", Year: "2000"}, src)
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != c.Genres[0] {
		t.Errorf("an empty genre should take the broad genre: %+v", p.Entries)
	}
}

func TestBuildLeavesCompleteFilesAlone(t *testing.T) {
	src := &fakeSource{}
	p := buildOne(t, Fields{Genre: "Techno", Label: "L", Year: "2000"}, src)
	if p.Unchanged != 1 || len(p.Entries) != 0 || src.calls != 0 {
		t.Errorf("unchanged %d entries %d lookups %d", p.Unchanged, len(p.Entries), src.calls)
	}
}

func TestBuildSkipsWeakMatches(t *testing.T) {
	weak := Candidate{Artist: "Somebody Else", Styles: []string{"Techno"}, Year: 2001}
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {weak}}}
	p := buildOne(t, Fields{}, src)
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNoMatch) {
		t.Errorf("entries %d skipped %v", len(p.Entries), p.Skipped)
	}
}

func TestBuildKeepsMediumMatchesMarkedMedium(t *testing.T) {
	c := strongCandidate()
	c.Artist = testArtist + " Tribute"
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}
	p := buildOne(t, Fields{}, src)
	if len(p.Entries) != 1 || p.Entries[0].Band != BandMedium {
		t.Errorf("entries %+v", p.Entries)
	}
}

func TestBuildReportsLookupFailuresAndContinues(t *testing.T) {
	src := &fakeSource{err: errors.New("network down")}
	p := buildOne(t, Fields{}, src)
	if len(p.Failed) != 1 || !hasReason(p.Failed, ReasonLookupFailed) {
		t.Errorf("failed %v", p.Failed)
	}
}

func TestBuildStopsOnUnauthorized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	_, err := Build(context.Background(), []Track{{Path: path}}, &fakeSource{err: ErrUnauthorized}, nil)
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v", err)
	}
}

func TestBuildFallsBackToXMLArtistAndTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, "", "", Fields{})
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p, err := Build(context.Background(), []Track{{Path: path, Artist: testArtist, Title: testTitle}}, src, nil)
	if err != nil || len(p.Entries) != 1 {
		t.Fatalf("err %v entries %+v skipped %v", err, p.Entries, p.Skipped)
	}
}

func TestBuildSkipsTracksWithNoArtistOrTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, "", "", Fields{})
	p, _ := Build(context.Background(), []Track{{Path: path}}, &fakeSource{}, nil)
	if !hasReason(p.Skipped, ReasonNoQuery) {
		t.Errorf("skipped %v", p.Skipped)
	}
}

func TestBuildSkipsUnreadableFiles(t *testing.T) {
	p, _ := Build(context.Background(), []Track{{Path: filepath.Join(t.TempDir(), "missing.mp3")}}, &fakeSource{}, nil)
	if !hasReason(p.Skipped, ReasonUnreadable) {
		t.Errorf("skipped %v", p.Skipped)
	}
}

func TestBuildReportsProgress(t *testing.T) {
	dir := t.TempDir()
	var tracks []Track
	for i := 0; i <= progressEvery; i++ {
		tracks = append(tracks, Track{Path: filepath.Join(dir, "missing.mp3")})
	}
	var seen []int
	Build(context.Background(), tracks, &fakeSource{}, func(done, total int) {
		if total != len(tracks) {
			t.Errorf("total = %d", total)
		}
		seen = append(seen, done)
	})
	if len(seen) != 1 || seen[0] != progressEvery {
		t.Errorf("progress calls = %v", seen)
	}
}

// buildTrack is buildOne for a track that also carries the library's values.
func buildTrack(t *testing.T, file Fields, track Track, c Candidate) *Plan {
	t.Helper()
	track.Path = filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, track.Path, testArtist, testTitle, file)
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}
	p, err := Build(context.Background(), []Track{track}, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildKeepsASpecificGenreKnownOnlyToTheLibrary(t *testing.T) {
	// A file with only an ID3v1 tag reads as empty, but the library has values.
	p := buildTrack(t, Fields{}, Track{Genre: "Techno"}, strongCandidate())
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d, skipped %v", len(p.Entries), p.Skipped)
	}
	e := p.Entries[0]
	if e.New.Genre != "" {
		t.Errorf("proposed genre %q over the library's specific genre", e.New.Genre)
	}
	if e.Old.Genre != "Techno" {
		t.Errorf("Old.Genre = %q, want the library's value", e.Old.Genre)
	}
	if e.New.Label == "" || e.New.Year == "" {
		t.Errorf("label and year are missing everywhere and should be proposed: %+v", e.New)
	}
}

func TestBuildReplacesAGenericLibraryGenreOnlyWithAStyle(t *testing.T) {
	generic := Track{Genre: GenericGenres[0], Label: "L", Year: 2000}
	broadOnly := strongCandidate()
	broadOnly.Styles = nil
	p := buildTrack(t, Fields{}, generic, broadOnly)
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("the library's generic genre must not be replaced by a broad one: %+v %v", p.Entries, p.Skipped)
	}
	c := strongCandidate()
	p = buildTrack(t, Fields{}, generic, c)
	if len(p.Entries) != 1 || p.Entries[0].New != (Fields{Genre: c.Styles[0]}) || p.Entries[0].Old.Genre != GenericGenres[0] {
		t.Errorf("want only the style proposed over the library's generic genre: %+v", p.Entries)
	}
}

func TestBuildKeepsLabelAndYearKnownOnlyToTheLibrary(t *testing.T) {
	p := buildTrack(t, Fields{}, Track{Label: "Library Label", Year: 1998}, strongCandidate())
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d, skipped %v", len(p.Entries), p.Skipped)
	}
	e := p.Entries[0]
	if e.New.Year != "" || e.New.Label != "" {
		t.Errorf("proposed label %q and year %q over the library's values", e.New.Label, e.New.Year)
	}
	if e.Old.Label != "Library Label" || e.Old.Year != "1998" {
		t.Errorf("Old = %+v, want the library's label and year", e.Old)
	}
}

func TestBuildLeavesTracksCompleteInTheLibraryAlone(t *testing.T) {
	src := &fakeSource{}
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{Genre: "Techno"})
	p, err := Build(context.Background(), []Track{{Path: path, Label: "L", Year: 2000}}, src, nil)
	if err != nil || p.Unchanged != 1 || src.calls != 0 {
		t.Errorf("err %v unchanged %d lookups %d", err, p.Unchanged, src.calls)
	}
}

func TestBuildPrefersTheFilesOwnValues(t *testing.T) {
	p := buildTrack(t, Fields{Genre: "House", Year: "2001"}, Track{Genre: GenericGenres[0], Year: 1990}, strongCandidate())
	if len(p.Entries) != 1 || p.Entries[0].Old != (Fields{Genre: "House", Year: "2001"}) {
		t.Errorf("entries %+v", p.Entries)
	}
}

func TestBuildTakesTheFirstStyleThatIsNotGeneric(t *testing.T) {
	c := strongCandidate()
	c.Styles = []string{GenericGenres[0], "Euro House"}
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}
	p := buildOne(t, Fields{Genre: GenericGenres[1], Label: "L", Year: "2000"}, src)
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != "Euro House" {
		t.Errorf("want the second style, the first being generic: entries %+v skipped %v", p.Entries, p.Skipped)
	}
}
