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
