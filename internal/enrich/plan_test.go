package enrich

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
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

func TestBuildSkipsWeakMatchesAndSaysHowWeak(t *testing.T) {
	// One word of four in common with the query's artist: a score of 0.25.
	weak := Candidate{Artist: "Test Somebody Else", Styles: []string{"Techno"}, Year: 2001}
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {weak}}}
	p := buildOne(t, Fields{}, src)
	if len(p.Entries) != 0 || len(p.Skipped) != 1 {
		t.Fatalf("entries %d skipped %v", len(p.Entries), p.Skipped)
	}
	reason := p.Skipped[0].Reason
	if !strings.HasPrefix(reason, ReasonWeakMatch) {
		t.Errorf("reason = %q, want %q", reason, ReasonWeakMatch)
	}
	if !strings.Contains(reason, "0.25") || !strings.Contains(reason, weak.Artist) {
		t.Errorf("reason = %q, want the score (0.25) and the candidate's artist", reason)
	}
}

func TestBuildSkipsTracksTheSourceFindsNothingFor(t *testing.T) {
	p := buildOne(t, Fields{}, &fakeSource{})
	if len(p.Skipped) != 1 || p.Skipped[0].Reason != ReasonNoResults {
		t.Errorf("skipped %v, want one with reason %q", p.Skipped, ReasonNoResults)
	}
}

func TestBuildKeepsMediumMatchesMarkedMedium(t *testing.T) {
	c := strongCandidate()
	c.Artist = testArtist + " Tribute"
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}
	p := buildOne(t, Fields{}, src)
	if len(p.Entries) != 1 || p.Entries[0].Band != BandMedium {
		t.Fatalf("entries %+v", p.Entries)
	}
	if p.Entries[0].Matched != c.Artist {
		t.Errorf("Matched = %q, want the candidate's artist %q", p.Entries[0].Matched, c.Artist)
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
	// Three intervals and one track more: a call at every multiple of
	// progressEvery, none at the start and none in between.
	const intervals = 3
	dir := t.TempDir()
	var tracks []Track
	for i := 0; i <= intervals*progressEvery; i++ {
		tracks = append(tracks, Track{Path: filepath.Join(dir, "missing.mp3")})
	}
	var seen, want []int
	for n := 1; n <= intervals; n++ {
		want = append(want, n*progressEvery)
	}
	Build(context.Background(), tracks, &fakeSource{}, func(done, total int) {
		if total != len(tracks) {
			t.Errorf("total = %d", total)
		}
		seen = append(seen, done)
	})
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("progress calls = %v, want %v", seen, want)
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

// libraryGenre is a specific genre the owner chose in rekordbox.
const libraryGenre = "Deep Tech"

func TestBuildKeepsTheLibrarysSpecificGenreOverTheFilesGenericOne(t *testing.T) {
	// Label and year are complete too: nothing to do, and nothing to look up.
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{Genre: GenericGenres[1], Label: "L", Year: "2000"})
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p, err := Build(context.Background(), []Track{{Path: path, Genre: libraryGenre}}, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Unchanged != 1 || len(p.Entries) != 0 || src.calls != 0 {
		t.Errorf("unchanged %d, entries %+v, lookups %d; want the track left alone without a lookup",
			p.Unchanged, p.Entries, src.calls)
	}

	// With the label missing the track is looked up, but its genre stays.
	p = buildTrack(t, Fields{Genre: GenericGenres[1], Year: "2000"}, Track{Genre: libraryGenre}, strongCandidate())
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d, skipped %v", len(p.Entries), p.Skipped)
	}
	e := p.Entries[0]
	if e.New.Genre != "" || e.Old.Genre != libraryGenre {
		t.Errorf("genre %q %s %q; want the library's %q kept", e.Old.Genre, arrow, e.New.Genre, libraryGenre)
	}
	if e.New.Label == "" {
		t.Errorf("the missing label should still be proposed: %+v", e.New)
	}
}

func TestBuildReplacesAGenreThatIsGenericInBothFileAndLibrary(t *testing.T) {
	c := strongCandidate()
	complete := Fields{Label: "L", Year: "2000"}
	for name, tc := range map[string]struct{ file, library, wantOld string }{
		"generic in both":             {GenericGenres[1], GenericGenres[0], GenericGenres[1]},
		"blank file, generic library": {"", GenericGenres[0], GenericGenres[0]},
	} {
		file := complete
		file.Genre = tc.file
		p := buildTrack(t, file, Track{Genre: tc.library}, c)
		if len(p.Entries) != 1 || p.Entries[0].New != (Fields{Genre: c.Styles[0]}) || p.Entries[0].Old.Genre != tc.wantOld {
			t.Errorf("%s: want only the style proposed over %q: entries %+v skipped %v", name, tc.wantOld, p.Entries, p.Skipped)
		}
	}
}

func TestBuildRecordsWhatTheFileItselfHolds(t *testing.T) {
	// Every Old value here is the library's; File must still be the file's own.
	file := Fields{Genre: GenericGenres[1]}
	track := Track{Genre: libraryGenre, Label: "Library Label"}
	track.Path = filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, track.Path, testArtist, testTitle, file)
	onDisk := readBack(t, track.Path).Fields
	if onDisk != file {
		t.Fatalf("test is broken: the file reads back as %+v, want %+v", onDisk, file)
	}
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p, err := Build(context.Background(), []Track{track}, src, nil)
	if err != nil || len(p.Entries) != 1 {
		t.Fatalf("err %v entries %+v skipped %v", err, p.Entries, p.Skipped)
	}
	e := p.Entries[0]
	if e.File != onDisk {
		t.Errorf("File = %+v, want what the file holds, %+v", e.File, onDisk)
	}
	if want := (Fields{Genre: track.Genre, Label: track.Label}); e.Old != want {
		t.Errorf("Old = %+v, want the effective values %+v", e.Old, want)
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

// numbered writes n tagged files and returns their tracks and queries, in order.
func numbered(t *testing.T, n int) ([]Track, []Query) {
	t.Helper()
	dir := t.TempDir()
	var tracks []Track
	var queries []Query
	for i := 0; i < n; i++ {
		title := fmt.Sprintf("%s %02d", testTitle, i)
		path := filepath.Join(dir, fmt.Sprintf("%02d.mp3", i))
		writeMP3(t, path, testArtist, title, Fields{})
		tracks = append(tracks, Track{Path: path})
		queries = append(queries, Query{Artist: testArtist, Title: title})
	}
	return tracks, queries
}

func TestBuildStopsAfterTooManyFailuresInARow(t *testing.T) {
	tracks, _ := numbered(t, maxConsecutiveFailures+3)
	src := &fakeSource{err: errors.New("network down")}
	p, err := Build(context.Background(), tracks, src, nil)
	if !errors.Is(err, ErrTooManyFailures) {
		t.Fatalf("err = %v, want ErrTooManyFailures", err)
	}
	if src.calls != maxConsecutiveFailures {
		t.Errorf("made %d lookups, want to stop after %d", src.calls, maxConsecutiveFailures)
	}
	if p == nil || len(p.Failed) != maxConsecutiveFailures {
		t.Errorf("want the partial plan with %d failures, got %+v", maxConsecutiveFailures, p)
	}
}

func TestBuildASuccessStartsTheFailureCountAgain(t *testing.T) {
	// Failures on both sides of one success, each run one short of the limit.
	run := maxConsecutiveFailures - 1
	tracks, queries := numbered(t, 2*run+1)
	good := queries[run]
	boom := errors.New("network down")

	failing := map[Query]error{}
	for i, q := range queries {
		if i != run {
			failing[q] = boom
		}
	}
	src := &fakeSource{failing: failing, results: map[Query][]Candidate{good: {strongCandidate()}}}
	p, err := Build(context.Background(), tracks, src, nil)
	if err != nil || len(p.Failed) != 2*run || len(p.Entries) != 1 {
		t.Errorf("a success: err %v, %d failed, %d entries", err, len(p.Failed), len(p.Entries))
	}

	// A cache hit is a success too, though the source behind it is failing.
	cache := mustLoad(t, filepath.Join(t.TempDir(), "c.json"))
	warm := &Cached{Inner: &fakeSource{results: map[Query][]Candidate{good: {strongCandidate()}}}, Cache: cache}
	if _, err := warm.Lookup(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	down := &fakeSource{err: boom}
	p, err = Build(context.Background(), tracks, &Cached{Inner: down, Cache: cache}, nil)
	if err != nil || len(p.Failed) != 2*run || len(p.Entries) != 1 || down.calls != 2*run {
		t.Errorf("a cache hit: err %v, %d failed, %d entries, %d lookups", err, len(p.Failed), len(p.Entries), down.calls)
	}
}

func TestBuildStopsWhenTheCacheCannotBeWritten(t *testing.T) {
	tracks, queries := numbered(t, 3)
	src := &fakeSource{
		results: map[Query][]Candidate{queries[0]: {strongCandidate()}},
		failing: map[Query]error{queries[1]: fmt.Errorf("%w: disk full", ErrCacheWrite)},
	}
	p, err := Build(context.Background(), tracks, src, nil)
	if !errors.Is(err, ErrCacheWrite) {
		t.Fatalf("err = %v, want ErrCacheWrite", err)
	}
	if src.calls != 2 {
		t.Errorf("made %d lookups, want to stop at the second", src.calls)
	}
	if p == nil || len(p.Entries) != 1 || len(p.Failed) != 0 {
		t.Errorf("want the partial plan with the first track's entry, got %+v", p)
	}
}

func TestBuildStopsAtOnceWhenTheSourceStaysThrottled(t *testing.T) {
	tracks, queries := numbered(t, maxConsecutiveFailures+3)
	src := &fakeSource{
		results: map[Query][]Candidate{queries[0]: {strongCandidate()}},
		failing: map[Query]error{},
	}
	// As a source returns it: wrapped under its own prefix.
	for _, q := range queries[1:] {
		src.failing[q] = fmt.Errorf("%s: %w", SourceDiscogs, ErrThrottled)
	}
	p, err := Build(context.Background(), tracks, src, nil)
	if !errors.Is(err, ErrThrottled) {
		t.Fatalf("err = %v, want ErrThrottled", err)
	}
	if errors.Is(err, ErrTooManyFailures) {
		t.Errorf("err = %v; the run should stop on the throttling itself, not on a row of failures", err)
	}
	if src.calls != 2 {
		t.Errorf("made %d lookups, want to stop at the first throttled one (the second)", src.calls)
	}
	if p == nil || len(p.Entries) != 1 || len(p.Failed) != 1 || p.Failed[0].Name != tracks[1].Path || !hasReason(p.Failed, ReasonLookupFailed) {
		t.Errorf("want the partial plan: the first track's entry and the throttled track as failed, got %+v", p)
	}
}

func TestBuildReturnsThePartialPlanWhenCancelled(t *testing.T) {
	for name, cancelDuring := range map[string]int{"between lookups": 0, "during a lookup": 1} {
		tracks, queries := numbered(t, 3)
		ctx, cancel := context.WithCancel(context.Background())
		src := &fakeSource{
			results: map[Query][]Candidate{queries[0]: {strongCandidate()}},
			failing: map[Query]error{queries[1]: context.Canceled},
		}
		src.before = func(q Query) {
			if q == queries[cancelDuring] {
				cancel()
			}
		}
		p, err := Build(ctx, tracks, src, nil)
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: err = %v, want context.Canceled", name, err)
		}
		if p == nil || len(p.Entries) != 1 || len(p.Failed) != 0 {
			t.Errorf("%s: want the partial plan with the first track's entry, got %+v", name, p)
		}
	}
}

// tuningRun is the size of the first real run (dj enrich --dry-run --limit 50).
const tuningRun = 50

func TestBuildReportsProgressDuringTheTuningRun(t *testing.T) {
	calls := 0
	// Tracks with no file are skipped as unreadable, but still counted.
	Build(context.Background(), make([]Track, tuningRun), &fakeSource{}, func(done, total int) { calls++ })
	if calls == 0 {
		t.Errorf("a run of %d tracks reported no progress (progressEvery = %d)", tuningRun, progressEvery)
	}
}
