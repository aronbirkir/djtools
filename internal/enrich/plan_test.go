package enrich

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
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
	p, err := Build(context.Background(), []Track{{Path: path}}, src, AllFields(), nil)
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
	_, err := Build(context.Background(), []Track{{Path: path}}, &fakeSource{err: ErrUnauthorized}, AllFields(), nil)
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v", err)
	}
}

func TestBuildFallsBackToXMLArtistAndTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, "", "", Fields{})
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p, err := Build(context.Background(), []Track{{Path: path, Artist: testArtist, Title: testTitle}}, src, AllFields(), nil)
	if err != nil || len(p.Entries) != 1 {
		t.Fatalf("err %v entries %+v skipped %v", err, p.Entries, p.Skipped)
	}
}

func TestBuildSkipsTracksWithNoArtistOrTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, "", "", Fields{})
	p, _ := Build(context.Background(), []Track{{Path: path}}, &fakeSource{}, AllFields(), nil)
	if !hasReason(p.Skipped, ReasonNoQuery) {
		t.Errorf("skipped %v", p.Skipped)
	}
}

func TestBuildSkipsUnreadableFiles(t *testing.T) {
	p, _ := Build(context.Background(), []Track{{Path: filepath.Join(t.TempDir(), "missing.mp3")}}, &fakeSource{}, AllFields(), nil)
	if !hasReason(p.Skipped, ReasonUnreadable) {
		t.Errorf("skipped %v", p.Skipped)
	}
}

// Every track is reported as soon as it is dealt with, with what came of it,
// so a run that is paced at a second a lookup is never silent for long.
func TestBuildReportsEveryTrackAsItIsDealtWith(t *testing.T) {
	dir := t.TempDir()
	boom := errors.New("network down")
	src := &fakeSource{results: map[Query][]Candidate{}, failing: map[Query]error{}}
	type want struct {
		track, status string // status is a prefix: a reason may carry detail
		lookedUp      bool
	}
	var tracks []Track
	var wants []want
	// add writes a tagged file whose lookup answers cands (or fails with err).
	add := func(name string, f Fields, cands []Candidate, err error, status string) {
		q := Query{Artist: testArtist, Title: name}
		path := filepath.Join(dir, name+".mp3")
		writeMP3(t, path, q.Artist, q.Title, f)
		src.results[q], src.failing[q] = cands, err
		tracks = append(tracks, Track{Path: path})
		wants = append(wants, want{q.Artist + trackSeparator + q.Title, status, true})
	}
	strong, medium, weak := strongCandidate(), strongCandidate(), strongCandidate()
	medium.Artist, weak.Artist = testArtist+" Tribute", "Somebody Else"
	nothing := Candidate{Source: strong.Source, Artist: testArtist}
	matched := func(b Band) string { return b.String() + " (" + strong.Source + ")" }

	add("Strong", Fields{}, []Candidate{strong}, nil, matched(BandStrong))
	// A file that is not there: named by its file name, and not looked up.
	tracks = append(tracks, Track{Path: filepath.Join(dir, "missing.mp3")})
	wants = append(wants, want{"missing.mp3", ReasonUnreadable, false})
	add("Medium", Fields{}, []Candidate{medium}, nil, matched(BandMedium))
	add("Weak", Fields{}, []Candidate{weak}, nil, ReasonWeakMatch)
	add("Unknown", Fields{}, nil, nil, ReasonNoResults)
	add("Nothing New", Fields{}, []Candidate{nothing}, nil, ReasonNothingToAdd)
	add("Failing", Fields{}, nil, boom, ReasonLookupFailed)
	add("Complete", Fields{Genre: "Techno", Label: "L", Year: "2000"}, nil, nil, StatusComplete)
	wants[len(wants)-1].lookedUp = false
	// Tags with no artist or title, and none in the library either.
	untagged := filepath.Join(dir, "untagged.mp3")
	writeMP3(t, untagged, "", "", Fields{})
	tracks = append(tracks, Track{Path: untagged})
	wants = append(wants, want{"untagged.mp3", ReasonNoQuery, false})

	var seen []Progress
	lookupsAtCall := []int{}
	p, err := Build(context.Background(), tracks, src, AllFields(), func(pr Progress) {
		seen = append(seen, pr)
		lookupsAtCall = append(lookupsAtCall, src.calls)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(tracks) {
		t.Fatalf("%d progress calls for %d tracks: %+v", len(seen), len(tracks), seen)
	}
	lookups := 0
	for i, w := range wants {
		got := seen[i]
		if got.Done != i+1 || got.Total != len(tracks) {
			t.Errorf("call %d: %d/%d, want %d/%d", i, got.Done, got.Total, i+1, len(tracks))
		}
		if got.Track != w.track || !strings.HasPrefix(got.Status, w.status) || got.LookedUp != w.lookedUp {
			t.Errorf("call %d: %+v; want track %q, a status starting %q, looked up: %v", i, got, w.track, w.status, w.lookedUp)
		}
		if w.lookedUp {
			lookups++
		}
		// Reported after its own lookup and before the next track's.
		if lookupsAtCall[i] != lookups {
			t.Errorf("call %d (%s) came after %d lookups, want %d", i, w.track, lookupsAtCall[i], lookups)
		}
	}
	if !strings.Contains(seen[len(seen)-3].Status, boom.Error()) {
		t.Errorf("the failed lookup's status is %q; want it to say why (%v)", seen[len(seen)-3].Status, boom)
	}
	// The statuses are the plan's own words, not a second set.
	if len(p.Entries) != 2 || len(p.Skipped) != 5 || len(p.Failed) != 1 || p.Unchanged != 1 {
		t.Errorf("the plan is not what the statuses describe: %+v", p)
	}
}

// A track the run stops on is reported when it went into the plan (a throttled
// lookup is listed as failed) and not when it was left undone (an interrupt).
func TestBuildReportsATrackTheRunStopsOnOnlyWhenItIsInThePlan(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"throttled":   {fmt.Errorf("%s: %w", SourceDiscogs, ErrThrottled), 2},
		"cancelled":   {context.Canceled, 1},
		"cache write": {fmt.Errorf("%w: disk full", ErrCacheWrite), 1},
	} {
		tracks, queries := numbered(t, 3)
		src := &fakeSource{
			results: map[Query][]Candidate{queries[0]: {strongCandidate()}},
			failing: map[Query]error{queries[1]: tc.err},
		}
		ctx, cancel := context.WithCancel(context.Background())
		if errors.Is(tc.err, context.Canceled) {
			src.before = func(q Query) {
				if q == queries[1] {
					cancel()
				}
			}
		}
		var seen []Progress
		p, err := Build(ctx, tracks, src, AllFields(), func(pr Progress) { seen = append(seen, pr) })
		cancel()
		if !errors.Is(err, tc.err) {
			t.Fatalf("%s: err = %v", name, err)
		}
		if len(seen) != tc.want || len(seen) != len(p.Entries)+len(p.Failed) {
			t.Errorf("%s: %d progress calls, want %d, one for each track in the plan (%d entries, %d failed)",
				name, len(seen), tc.want, len(p.Entries), len(p.Failed))
		}
	}
}

// buildTrack is buildOne for a track that also carries the library's values.
func buildTrack(t *testing.T, file Fields, track Track, c Candidate) *Plan {
	t.Helper()
	track.Path = filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, track.Path, testArtist, testTitle, file)
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}
	p, err := Build(context.Background(), []Track{track}, src, AllFields(), nil)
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
	p, err := Build(context.Background(), []Track{{Path: path, Label: "L", Year: 2000}}, src, AllFields(), nil)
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
	p, err := Build(context.Background(), []Track{{Path: path, Genre: libraryGenre}}, src, AllFields(), nil)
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
	p, err := Build(context.Background(), []Track{track}, src, AllFields(), nil)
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
	p, err := Build(context.Background(), tracks, src, AllFields(), nil)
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
	p, err := Build(context.Background(), tracks, src, AllFields(), nil)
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
	p, err = Build(context.Background(), tracks, &Cached{Inner: down, Cache: cache}, AllFields(), nil)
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
	p, err := Build(context.Background(), tracks, src, AllFields(), nil)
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
	p, err := Build(context.Background(), tracks, src, AllFields(), nil)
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
		p, err := Build(ctx, tracks, src, AllFields(), nil)
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: err = %v, want context.Canceled", name, err)
		}
		if p == nil || len(p.Entries) != 1 || len(p.Failed) != 0 {
			t.Errorf("%s: want the partial plan with the first track's entry, got %+v", name, p)
		}
	}
}

// buildQuery is Build for one file tagged with q, with the progress it reports.
func buildQuery(t *testing.T, q Query, cands ...Candidate) (*Plan, []Progress) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, q.Artist, q.Title, Fields{})
	var seen []Progress
	src := &fakeSource{results: map[Query][]Candidate{q: cands}}
	p, err := Build(context.Background(), []Track{{Path: path}}, src, AllFields(), func(pr Progress) { seen = append(seen, pr) })
	if err != nil {
		t.Fatal(err)
	}
	return p, seen
}

// A remix for which only the original was found is skipped, whatever the
// original scores: nothing of the original is proposed, for any field. The
// plan and the progress line give the same reason.
func TestBuildSkipsAVersionWhenOnlyTheOriginalWasFound(t *testing.T) {
	const bracket = "(Some Remix)"
	q := Query{Artist: testArtist, Title: testTitle + " " + bracket}
	original := strongCandidate()
	original.Release = testTitle
	album := strongCandidate()
	album.Release = "Some Album"

	p, seen := buildQuery(t, q, album, original)
	want := ReasonOtherVersion + ": " + fmt.Sprintf(otherVersionDetail, testTitle, bracket)
	if len(p.Entries) != 0 || len(p.Failed) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Reason != want {
		t.Fatalf("entries %+v, skipped %+v, failed %+v; want one skip: %s", p.Entries, p.Skipped, p.Failed, want)
	}
	if len(seen) != 1 || seen[0].Status != want || !seen[0].LookedUp {
		t.Errorf("progress %+v; want the status %q", seen, want)
	}

	// With a release of that version among them, that one is used: strong, and
	// with nothing to note.
	remix := strongCandidate()
	remix.Release, remix.Styles = q.Title, []string{"Tropical House"}
	p, _ = buildQuery(t, q, album, original, remix)
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != remix.Styles[0] || p.Entries[0].Band != BandStrong || p.Entries[0].Note != "" {
		t.Errorf("with the remix's release: entries %+v, skipped %+v; want its style, %s, no note", p.Entries, p.Skipped, BandStrong)
	}

	// A weak match is reported as weak, version or not.
	weak := original
	weak.Artist = "Somebody Else"
	if p, _ = buildQuery(t, q, weak); len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonWeakMatch) {
		t.Errorf("a weak original: entries %+v, skipped %v", p.Entries, p.Skipped)
	}
}

// release is a candidate by the test artist filed under title, with styles.
func release(title string, year, popularity int, styles ...string) Candidate {
	return Candidate{Source: SourceDiscogs, Artist: testArtist, Release: title, Label: title + " Label",
		Year: year, Popularity: popularity, Styles: styles}
}

// The chosen release has no styles (in the second real dry run "Essentials"
// sat, with none, among Major Lazer's styled masters): the genre is taken from
// the next single, and the label and year still from the chosen one.
func TestBuildBorrowsTheGenreWhenTheChosenReleaseHasNoStyles(t *testing.T) {
	chosen := release(testTitle, 2015, 5000)
	generic := release(testTitle+" (Radio Edit)", 2016, 4000, GenericGenres[0])
	lender := release(testTitle+" (Extended Mix)", 2017, 3000, "Moombahton", "Dancehall")
	p, _ := buildQuery(t, testQuery, lender, generic, chosen)
	if len(p.Entries) != 1 {
		t.Fatalf("entries %+v, skipped %v", p.Entries, p.Skipped)
	}
	e := p.Entries[0]
	if want := (Fields{Genre: lender.Styles[0], Label: chosen.Label, Year: strconv.Itoa(chosen.Year)}); e.New != want {
		t.Errorf("proposed %+v, want %+v: the genre borrowed, the rest the chosen release's", e.New, want)
	}
	// It goes to review, and says where the genre is from.
	if want := fmt.Sprintf(noteBorrowedFormat, lender.Release); e.Band != BandMedium || e.Note != want || e.Score < StrongThreshold {
		t.Errorf("band %s, note %q, score %v; want %s noted %q", e.Band, e.Note, e.Score, BandMedium, want)
	}
}

// The live masters of "Boney M" / "Daddy Cool": the original is the Hansa
// single "Daddy Cool / No Women No Cry", which is the track and not an album,
// so the match is strong with no note.
func TestBuildTakesADoubleASideSingleForTheTrack(t *testing.T) {
	cands, err := parseDiscogs([]byte(boneyMMasters), testMaxYear)
	if err != nil {
		t.Fatal(err)
	}
	q := Query{Artist: "Boney M", Title: "Daddy Cool"}
	p := buildGenre(t, q, cands...)
	if len(p.Entries) != 1 {
		t.Fatalf("entries %+v, skipped %v", p.Entries, p.Skipped)
	}
	e := p.Entries[0]
	if e.Band != BandStrong || e.Note != "" || e.New.Genre != "Disco" {
		t.Errorf("band %s, note %q, genre %q; want %s, no note, the single's genre", e.Band, e.Note, e.New.Genre, BandStrong)
	}
}

// buildGenre is Build of the genre alone for one file tagged with q.
func buildGenre(t *testing.T, q Query, cands ...Candidate) *Plan {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, q.Artist, q.Title, Fields{})
	src := &fakeSource{results: map[Query][]Candidate{q: cands}}
	p, err := Build(context.Background(), []Track{{Path: path}}, src, FieldSet{Genre: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A genre is borrowed only from a candidate that stayed in with the chosen
// one: when the chosen release is the track's single, never from an album.
func TestBuildBorrowsOnlyFromACandidateOfTheSameStanding(t *testing.T) {
	single := release(testTitle, 2015, 5000)
	album := release("Some Album", 2015, 9000, "Dancehall")
	p := buildGenre(t, testQuery, album, single)
	if len(p.Entries) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Reason != ReasonNothingToAdd {
		t.Errorf("a single with no styles beside an album: entries %+v, skipped %+v; want %q", p.Entries, p.Skipped, ReasonNothingToAdd)
	}

	// With no single, the albums stand alike: the chosen one's note and the
	// borrowed genre's are both there.
	bare := release("Essential Tracks", 2014, 9000)
	p = buildGenre(t, testQuery, album, bare)
	want := fmt.Sprintf(noteAlbumFormat, bare.Release) + noteSeparator + fmt.Sprintf(noteBorrowedFormat, album.Release)
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != album.Styles[0] || p.Entries[0].Band != BandMedium || p.Entries[0].Note != want {
		t.Errorf("an album with no styles beside another: entries %+v, skipped %+v; want %q, %s, noted %q",
			p.Entries, p.Skipped, album.Styles[0], BandMedium, want)
	}

	// A candidate that scores lower lends nothing.
	lower := release(testTitle, 2015, 5000, "Dancehall")
	lower.Artist = testArtist + " Tribute"
	p = buildGenre(t, testQuery, lower, single)
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("a lower score beside the single: entries %+v, skipped %+v; want %q", p.Entries, p.Skipped, ReasonNothingToAdd)
	}

	// A remix with a release of its own borrows from another such release, for
	// review; never from the original.
	const title = testTitle + " (Some Remix)"
	q := Query{Artist: testArtist, Title: title}
	remix := release(title, 2016, 500)
	other := release(title+" [Radio Edit]", 2017, 400, "Tropical House")
	original := release(testTitle, 2015, 600, "Pop Rock")
	p = buildGenre(t, q, original, other, remix)
	if len(p.Entries) != 1 || p.Entries[0].New.Genre != other.Styles[0] || p.Entries[0].Band != BandMedium {
		t.Errorf("a remix borrowing from its other release: entries %+v, skipped %+v", p.Entries, p.Skipped)
	}
	p = buildGenre(t, q, original, remix)
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("a remix with no styles beside the original: entries %+v, skipped %+v; want %q", p.Entries, p.Skipped, ReasonNothingToAdd)
	}
}

// "Seeb - Breathe" had one master in the second real dry run, "SeeB Feat. Neev
// - Breathe", with no styles: there is nobody to borrow from.
func TestBuildHasNothingToAddWhenTheOnlyReleaseHasNoStyles(t *testing.T) {
	q := Query{Artist: "Seeb", Title: "Breathe"}
	p := buildGenre(t, q, Candidate{Source: SourceDiscogs, Artist: "SeeB Feat. Neev", Release: "Breathe"})
	if len(p.Entries) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Reason != ReasonNothingToAdd {
		t.Errorf("entries %+v, skipped %+v; want %q", p.Entries, p.Skipped, ReasonNothingToAdd)
	}
}

// The chosen candidate's broad genre gives way to a style borrowed from the
// next one, and is used when there is nobody to borrow from.
func TestBuildPrefersABorrowedStyleToABroadGenre(t *testing.T) {
	broad := release(testTitle, 2015, 5000)
	broad.Genres = []string{"Electronic"}
	styled := release(testTitle, 2016, 4000, "Deep House")
	if p := buildGenre(t, testQuery, styled, broad); len(p.Entries) != 1 || p.Entries[0].New.Genre != styled.Styles[0] || p.Entries[0].Band != BandMedium {
		t.Errorf("entries %+v; want the borrowed style, %s", p.Entries, BandMedium)
	}
	if p := buildGenre(t, testQuery, broad); len(p.Entries) != 1 || p.Entries[0].New.Genre != broad.Genres[0] || p.Entries[0].Band != BandStrong || p.Entries[0].Note != "" {
		t.Errorf("entries %+v; want the broad genre, %s, with no note", p.Entries, BandStrong)
	}
}

// A match that is an album the track is on is never strong, and says which
// album; one with no release title is not held to that.
func TestBuildCapsAMatchOnAnotherReleaseAtMedium(t *testing.T) {
	album := strongCandidate()
	album.Release = "Some Album"
	p, seen := buildQuery(t, testQuery, album)
	if len(p.Entries) != 1 {
		t.Fatalf("entries %+v, skipped %v", p.Entries, p.Skipped)
	}
	e := p.Entries[0]
	if want := fmt.Sprintf(noteAlbumFormat, album.Release); e.Band != BandMedium || e.Note != want || e.Score < StrongThreshold {
		t.Errorf("band %s, note %q, score %v; want %s noted %q, the score still above %v", e.Band, e.Note, e.Score, BandMedium, want, StrongThreshold)
	}
	if len(seen) != 1 || !strings.HasPrefix(seen[0].Status, BandMedium.String()) {
		t.Errorf("progress %+v; want the status to start with %s", seen, BandMedium)
	}

	single := strongCandidate()
	single.Release = testTitle
	for name, c := range map[string]Candidate{"the single": single, "no release title": strongCandidate()} {
		p, _ = buildQuery(t, testQuery, c)
		if len(p.Entries) != 1 || p.Entries[0].Band != BandStrong || p.Entries[0].Note != "" {
			t.Errorf("%s: entries %+v; want %s with no note", name, p.Entries, BandStrong)
		}
	}
}

// A skipped or failed track is named as the owner knows it, from the music
// folder down; the whole path stays in the plan for the steps that open files.
func TestBuildNamesSkipsAndFailuresRelativeToTheMusicFolder(t *testing.T) {
	dir := t.TempDir()
	missing := Track{Path: filepath.Join(dir, "Disco", "missing.mp3"), Rel: filepath.Join("Disco", "missing.mp3")}
	failing := Track{Path: filepath.Join(dir, "failing.mp3"), Rel: "failing.mp3"}
	writeMP3(t, failing.Path, testArtist, testTitle, Fields{})
	// A track from outside the music folder has no relative name.
	outside := Track{Path: filepath.Join(dir, "outside.mp3")}

	p, err := Build(context.Background(), []Track{missing, failing, outside}, &fakeSource{err: errors.New("network down")}, AllFields(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Skipped) != 2 || len(p.Failed) != 1 {
		t.Fatalf("skipped %+v, failed %+v; want two skips and one failure", p.Skipped, p.Failed)
	}
	for _, tc := range []struct {
		track Track
		name  string
	}{
		{failing, failing.Rel},
		{missing, missing.Rel},
		{outside, outside.Path},
	} {
		found := false
		for _, got := range append(append([]Skip(nil), p.Skipped...), p.Failed...) {
			if got.Path == tc.track.Path {
				found = true
				if got.Name != tc.name {
					t.Errorf("the skip for %s is named %q, want %q", tc.track.Path, got.Name, tc.name)
				}
				// The reason does not repeat where the file is either.
				if strings.Contains(got.Reason, dir) {
					t.Errorf("the reason carries the folder: %q", got.Reason)
				}
			}
		}
		if !found {
			t.Errorf("no skip carries the path %s: %+v %+v", tc.track.Path, p.Skipped, p.Failed)
		}
	}
	var buf strings.Builder
	if err := Summary(&buf, p); err != nil {
		t.Fatal(err)
	}
	t.Logf("the lists as printed:\n%s", buf.String())
	for _, want := range []string{"  " + missing.Rel + ": " + ReasonUnreadable, "  " + failing.Rel + ": " + ReasonLookupFailed} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, buf.String())
		}
	}
	if strings.Contains(buf.String(), missing.Path) || strings.Contains(buf.String(), failing.Path) {
		t.Errorf("the summary shows a whole path for a track under the music folder:\n%s", buf.String())
	}
	if got := strings.Count(buf.String(), dir); got != 1 {
		t.Errorf("the folder appears %d times, want once, for the track outside the music folder:\n%s", got, buf.String())
	}
}

func TestParseFields(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  FieldSet
	}{
		{fieldGenre, FieldSet{Genre: true}},
		{fieldLabel, FieldSet{Label: true}},
		{fieldYear, FieldSet{Year: true}},
		{fieldYear + "," + fieldGenre, FieldSet{Genre: true, Year: true}},
		{strings.Join(fieldNames, ","), AllFields()},
		// Case, spaces and repeats do not matter.
		{strings.ToUpper(fieldGenre), FieldSet{Genre: true}},
		{"  " + fieldLabel + " ,  " + strings.ToUpper(fieldYear[:1]) + fieldYear[1:] + " ", FieldSet{Label: true, Year: true}},
		{fieldGenre + "," + fieldGenre, FieldSet{Genre: true}},
	} {
		got, err := parseFields(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("parseFields(%q) = %+v, %v; want %+v", tc.value, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", " ", ",", fieldGenre + ",", "," + fieldGenre, "bpm", fieldGenre + ",bpm", fieldGenre + " " + fieldLabel} {
		got, err := parseFields(bad)
		if err == nil {
			t.Errorf("parseFields(%q) = %+v with no error", bad, got)
			continue
		}
		// The error says what may be chosen.
		for _, name := range fieldNames {
			if !strings.Contains(err.Error(), name) {
				t.Errorf("parseFields(%q): the error does not name %q: %v", bad, name, err)
			}
		}
	}
	// The names are the three fields, and a set prints them in that order.
	if want := []string{fieldGenre, fieldLabel, fieldYear}; !reflect.DeepEqual(fieldNames, want) {
		t.Errorf("fieldNames = %v, want %v", fieldNames, want)
	}
	if got, want := AllFields().String(), strings.Join(fieldNames, ", "); got != want {
		t.Errorf("AllFields() prints as %q, want %q", got, want)
	}
	if got := (FieldSet{Year: true, Genre: true}).String(); got != fieldGenre+", "+fieldYear {
		t.Errorf("genre and year print as %q", got)
	}
}

// buildFields is buildOne for a run that works on only some fields.
func buildFields(t *testing.T, file Fields, fields FieldSet, c Candidate) (*Plan, *fakeSource) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, file)
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {c}}}
	p, err := Build(context.Background(), []Track{{Path: path}}, src, fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p, src
}

func TestBuildWorksOnlyOnTheChosenFields(t *testing.T) {
	genre := FieldSet{Genre: true}
	full := strongCandidate()

	// Everything is missing, the candidate has everything: only the genre.
	p, _ := buildFields(t, Fields{Genre: GenericGenres[0]}, genre, full)
	if len(p.Entries) != 1 || p.Entries[0].New != (Fields{Genre: full.Styles[0]}) {
		t.Errorf("genre only: entries %+v, skipped %v; want only the genre proposed", p.Entries, p.Skipped)
	}
	if p.Fields != genre {
		t.Errorf("the plan says it worked on %s, want %s", p.Fields, genre)
	}

	// A label and a year but no style: for a run on genre that is nothing.
	noStyle := full
	noStyle.Styles, noStyle.Genres = nil, nil
	p, _ = buildFields(t, Fields{Genre: GenericGenres[0]}, genre, noStyle)
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonNothingToAdd) {
		t.Errorf("no style: entries %+v, skipped %v; want %q", p.Entries, p.Skipped, ReasonNothingToAdd)
	}

	// A specific genre is complete for a run on genre, whatever else is
	// missing: no lookup.
	p, src := buildFields(t, Fields{Genre: "Techno"}, genre, full)
	if p.Unchanged != 1 || len(p.Entries) != 0 || src.calls != 0 {
		t.Errorf("specific genre: unchanged %d, entries %+v, %d lookups; want it left alone without a lookup", p.Unchanged, p.Entries, src.calls)
	}

	// The other fields, each alone and as a pair.
	year := strconv.Itoa(full.Year)
	for _, tc := range []struct {
		fields FieldSet
		want   Fields
	}{
		{FieldSet{Label: true}, Fields{Label: full.Label}},
		{FieldSet{Year: true}, Fields{Year: year}},
		{FieldSet{Label: true, Year: true}, Fields{Label: full.Label, Year: year}},
		{AllFields(), Fields{Genre: full.Styles[0], Label: full.Label, Year: year}},
	} {
		p, _ := buildFields(t, Fields{}, tc.fields, full)
		if len(p.Entries) != 1 || p.Entries[0].New != tc.want {
			t.Errorf("fields %s: entries %+v, skipped %v; want %+v proposed", tc.fields, p.Entries, p.Skipped, tc.want)
		}
	}
	// A run on label leaves a track with a label alone though its genre is generic.
	p, src = buildFields(t, Fields{Genre: GenericGenres[0], Label: "L"}, FieldSet{Label: true}, full)
	if p.Unchanged != 1 || src.calls != 0 {
		t.Errorf("label only, label present: unchanged %d, %d lookups", p.Unchanged, src.calls)
	}
}

func TestStylesListsTheProposedStyleFirst(t *testing.T) {
	e := Entry{New: Fields{Genre: "House"}, OtherStyles: []string{"Deep House", "Tech House"}}
	if got, want := e.Styles(), []string{"House", "Deep House", "Tech House"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Styles() = %v, want %v", got, want)
	}
	if got := (Entry{New: Fields{Label: "L"}}).Styles(); got != nil {
		t.Errorf("an entry with no genre has styles %v", got)
	}
}

func TestWithStyleTakesOnlyAnOfferedStyle(t *testing.T) {
	e := Entry{New: Fields{Genre: "House", Year: "2015"}, OtherStyles: []string{"Deep House", "Tech House"}}
	got, ok := e.WithStyle("Deep House")
	if !ok || got.New.Genre != "Deep House" || got.New.Year != e.New.Year {
		t.Fatalf("WithStyle = %+v, %v", got.New, ok)
	}
	// The offer stays whole, turned so the one chosen is first.
	if want := []string{"Deep House", "Tech House", "House"}; !reflect.DeepEqual(got.Styles(), want) {
		t.Errorf("after the choice Styles() = %v, want %v", got.Styles(), want)
	}
	if e.New.Genre != "House" || len(e.OtherStyles) != 2 || e.OtherStyles[0] != "Deep House" {
		t.Errorf("WithStyle changed the entry it was called on: %+v %v", e.New, e.OtherStyles)
	}
	if _, ok := e.WithStyle("Polka"); ok {
		t.Error("a style that was not offered was taken")
	}
	if same, ok := e.WithStyle("House"); !ok || !reflect.DeepEqual(same.Styles(), e.Styles()) {
		t.Errorf("choosing the proposed style changed the offer: %v", same.Styles())
	}
}

// Discogs can list a style twice. A repeat would be offered twice, and the
// app's style button, which moves to the next one by name, would stick on it.
func TestSpecificStylesDropsRepeats(t *testing.T) {
	got := specificStyles([]string{"House", " Deep House", "House", GenericGenres[0], "Deep House "})
	if want := []string{"House", "Deep House"}; !reflect.DeepEqual(got, want) {
		t.Errorf("specificStyles = %q, want %q", got, want)
	}
}
