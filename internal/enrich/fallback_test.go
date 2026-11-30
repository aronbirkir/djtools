package enrich

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// Candidates for testQuery, one for each thing a source can say.
var (
	fbStrong = []Candidate{{Source: "first", Artist: testArtist, Styles: []string{"Techno"}}}
	fbMedium = []Candidate{{Source: "first", Artist: testArtist + " Tribute"}}
	fbWeak   = []Candidate{{Source: "first", Artist: "Somebody Else"}}
	fbSecond = []Candidate{{Source: "second", Artist: testArtist, Title: testTitle, Year: 2015}}
)

func fbSource(name string, cands []Candidate) *fakeSource {
	return &fakeSource{name: name, results: map[Query][]Candidate{testQuery: cands}}
}

func fbLookup(t *testing.T, first, second *fakeSource) ([]Candidate, error) {
	t.Helper()
	return Fallback{Sources: []Source{first, second}}.Lookup(context.Background(), testQuery)
}

// The test candidates must sit in the bands their names claim, or the tests
// below prove nothing.
func TestFallbackFixturesSitInTheirBands(t *testing.T) {
	for name, tc := range map[string]struct {
		cands []Candidate
		want  Band
	}{"strong": {fbStrong, BandStrong}, "medium": {fbMedium, BandMedium}, "weak": {fbWeak, BandWeak}, "second": {fbSecond, BandStrong}} {
		if m, ok := Rank(testQuery, tc.cands); !ok || m.Band != tc.want {
			t.Errorf("%s: band %v (found %v), want %v", name, m.Band, ok, tc.want)
		}
	}
}

func TestFallbackStopsAtAStrongOrMediumAnswer(t *testing.T) {
	for name, cands := range map[string][]Candidate{"strong": fbStrong, "medium": fbMedium} {
		a, b := fbSource("first", cands), fbSource("second", fbSecond)
		got, err := fbLookup(t, a, b)
		if err != nil || !reflect.DeepEqual(got, cands) {
			t.Errorf("%s: got %v, %v; want the first source's answer", name, got, err)
		}
		if b.calls != 0 {
			t.Errorf("%s: the second source was asked %d times; want none", name, b.calls)
		}
	}
}

func TestFallbackAsksTheNextSourceWhenTheFirstIsWeakOrEmpty(t *testing.T) {
	for name, cands := range map[string][]Candidate{"weak": fbWeak, "empty": nil, "empty, not nil": {}} {
		a, b := fbSource("first", cands), fbSource("second", fbSecond)
		got, err := fbLookup(t, a, b)
		if err != nil || !reflect.DeepEqual(got, fbSecond) {
			t.Errorf("%s: got %v, %v; want the second source's answer", name, got, err)
		}
		if a.calls != 1 || b.calls != 1 {
			t.Errorf("%s: asked %d and %d times, want once each", name, a.calls, b.calls)
		}
	}
}

// With nothing usable anywhere, the weak candidates are handed on, so the
// plan can still say how weak the best one was and whose it was.
func TestFallbackHandsOnTheWeakCandidatesWhenNoSourceHasAUsableOne(t *testing.T) {
	otherWeak := []Candidate{{Source: "second", Artist: testArtist, Title: "Another Song"}}
	got, err := fbLookup(t, fbSource("first", fbWeak), fbSource("second", otherWeak))
	want := append(append([]Candidate{}, fbWeak...), otherWeak...)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v; want both sources' candidates %v", got, err, want)
	}
	if m, ok := Rank(testQuery, got); !ok || m.Band != BandWeak {
		t.Errorf("band %v (found %v); pooling weak candidates must not make a usable match", m.Band, ok)
	}

	got, err = fbLookup(t, fbSource("first", nil), fbSource("second", []Candidate{}))
	if err != nil || got != nil {
		t.Errorf("got %#v, %v; when no source has a candidate the answer is a nil no-match", got, err)
	}
}

func TestFallbackDoesNotChangeTheSlicesItIsGiven(t *testing.T) {
	// Spare capacity, as a slice held by the cache may have.
	first := append(make([]Candidate, 0, 8), fbWeak...)
	a, b := fbSource("first", first), fbSource("second", []Candidate{{Source: "second", Artist: "Nobody"}})
	if _, err := fbLookup(t, a, b); err != nil {
		t.Fatal(err)
	}
	if spare := first[:2][1]; !reflect.DeepEqual(spare, Candidate{}) {
		t.Errorf("the first source's slice was appended to in place: %+v", spare)
	}
}

// An error is the lookup's error, whichever source it comes from: a failing
// first source is never papered over with the second one's answer.
func TestFallbackReturnsAnErrorFromTheFirstSourceWithoutAskingTheNext(t *testing.T) {
	boom := errors.New("down")
	for name, err := range map[string]error{
		"transient":    boom,
		"unauthorized": ErrUnauthorized,
		"cache write":  fmt.Errorf("%w: disk full", ErrCacheWrite),
		"cancelled":    context.Canceled,
	} {
		a, b := &fakeSource{name: "first", err: err}, fbSource("second", fbSecond)
		got, gotErr := fbLookup(t, a, b)
		if got != nil || gotErr != err {
			t.Errorf("%s: got %v, %v; want the first source's error itself", name, got, gotErr)
		}
		if b.calls != 0 {
			t.Errorf("%s: the second source was asked %d times; want none", name, b.calls)
		}
	}
}

func TestFallbackReturnsAnErrorFromTheSecondSource(t *testing.T) {
	for name, err := range map[string]error{
		"transient":    errors.New("down"),
		"unauthorized": ErrUnauthorized,
		"cache write":  fmt.Errorf("%w: disk full", ErrCacheWrite),
	} {
		got, gotErr := fbLookup(t, fbSource("first", fbWeak), &fakeSource{name: "second", err: err})
		if got != nil || gotErr != err {
			t.Errorf("%s: got %v, %v; want the second source's error itself, not the first's weak answer", name, got, gotErr)
		}
	}
}

func TestFallbackNameNamesEverySource(t *testing.T) {
	f := Fallback{Sources: []Source{&fakeSource{name: SourceDiscogs}, &fakeSource{name: SourceMusicBrainz}}}
	if got, want := f.Name(), SourceDiscogs+fallbackNameSeparator+SourceMusicBrainz; got != want {
		t.Errorf("Name() = %q, want %q", got, want)
	}
	// A cache wrapped around the whole chain must not file its answers under
	// the first source's name.
	if f.Name() == SourceDiscogs {
		t.Error("the chain has the first source's name")
	}
	if got, err := (Fallback{}).Lookup(context.Background(), testQuery); got != nil || err != nil {
		t.Errorf("no sources: got %v, %v; want a no-match", got, err)
	}
}

// Build's breaker counts lookups that failed in a row. With the first source
// down every lookup fails, so the run stops; the second source is not used to
// keep a broken run going.
func TestBuildStopsWhenTheFirstSourceOfAFallbackIsDown(t *testing.T) {
	tracks, queries := numbered(t, maxConsecutiveFailures+3)
	results := map[Query][]Candidate{}
	for _, q := range queries {
		results[q] = []Candidate{{Source: "second", Artist: q.Artist, Title: q.Title, Year: 2015}}
	}
	down := &fakeSource{name: "first", err: errors.New("network down")}
	up := &fakeSource{name: "second", results: results}
	p, err := Build(context.Background(), tracks, Fallback{Sources: []Source{down, up}}, nil)
	if !errors.Is(err, ErrTooManyFailures) {
		t.Fatalf("err = %v, want ErrTooManyFailures", err)
	}
	if down.calls != maxConsecutiveFailures || up.calls != 0 {
		t.Errorf("asked the first source %d times and the second %d; want %d and none", down.calls, up.calls, maxConsecutiveFailures)
	}
	if p == nil || len(p.Failed) != maxConsecutiveFailures || len(p.Entries) != 0 {
		t.Errorf("want %d failures and no entries, got %+v", maxConsecutiveFailures, p)
	}
}

// The plan names the source whose candidate was used.
func TestBuildRecordsWhichSourceOfAFallbackMatched(t *testing.T) {
	first := fbSource(SourceDiscogs, []Candidate{{Source: SourceDiscogs, Artist: "Somebody Else", Label: "Wrong Label", Year: 1990}})
	second := fbSource(SourceMusicBrainz, []Candidate{{Source: SourceMusicBrainz, Artist: testArtist, Title: testTitle, Styles: []string{"Deep House"}, Year: 2015}})
	p := buildOne(t, Fields{}, Fallback{Sources: []Source{first, second}})
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d, skipped %v", len(p.Entries), p.Skipped)
	}
	e := p.Entries[0]
	if e.Source != SourceMusicBrainz || e.New != (Fields{Genre: "Deep House", Year: "2015"}) {
		t.Errorf("source %q, new %+v; want the second source's genre and year, and no label", e.Source, e.New)
	}

	// And when nothing is usable, the skip still says how weak the best was.
	second = fbSource(SourceMusicBrainz, nil)
	p = buildOne(t, Fields{}, Fallback{Sources: []Source{first, second}})
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonWeakMatch) {
		t.Errorf("entries %+v, skipped %v; want a %q skip", p.Entries, p.Skipped, ReasonWeakMatch)
	}
}
