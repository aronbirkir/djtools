package enrich

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode"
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
	return (&Fallback{Sources: []Source{first, second}}).Lookup(context.Background(), testQuery)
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

// Three errors end the lookup whichever source they come from, however often:
// the run cannot go on past them, so they are never absorbed or counted.
func TestFallbackReturnsTheErrorsThatStopARunFromTheSecondSource(t *testing.T) {
	for name, err := range map[string]error{
		"unauthorized": ErrUnauthorized,
		"cache write":  fmt.Errorf("%w: disk full", ErrCacheWrite),
		"cancelled":    fmt.Errorf("second: %w", context.Canceled),
	} {
		second := &fakeSource{name: "second", err: err}
		f := &Fallback{Sources: []Source{fbSource("first", fbWeak), second}}
		for i := 1; i <= maxFallbackFailures+1; i++ {
			got, gotErr := f.Lookup(context.Background(), testQuery)
			if got != nil || gotErr != err {
				t.Errorf("%s: got %v, %v; want the second source's error itself, not the first's weak answer", name, got, gotErr)
			}
			if second.calls != i || len(f.SwitchedOff()) != 0 {
				t.Errorf("%s: asked %d times after %d lookups, switched off %v; want it asked every time", name, second.calls, i, f.SwitchedOff())
			}
		}
	}
}

// A run that is being cancelled ends the lookup even when the later source
// reports the cancellation as some error of its own.
func TestFallbackReturnsALaterSourcesErrorWhenTheRunIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	boom := errors.New("request aborted")
	second := &fakeSource{name: "second", err: boom, before: func(Query) { cancel() }}
	f := &Fallback{Sources: []Source{fbSource("first", fbWeak), second}}
	if got, err := f.Lookup(ctx, testQuery); got != nil || err != boom {
		t.Errorf("got %v, %v; want the error of the lookup the cancellation interrupted", got, err)
	}
	if off := f.SwitchedOff(); len(off) != 0 {
		t.Errorf("SwitchedOff() = %v; a cancelled run switches nothing off", off)
	}
}

// offNames is the names of the sources f switched off.
func offNames(f *Fallback) []string {
	var names []string
	for _, off := range f.SwitchedOff() {
		names = append(names, off.Source)
	}
	return names
}

// queriesFor returns n distinct queries the first source knows nothing for,
// so each goes on to the second.
func queriesFor(n int) []Query {
	var qs []Query
	for i := 0; i < n; i++ {
		qs = append(qs, Query{Artist: testArtist, Title: fmt.Sprintf("%s %02d", testTitle, i)})
	}
	return qs
}

// A later source that fails (a timeout, the network, a response it cannot
// read) is optional help that did not arrive: the lookup is answered with what
// the earlier sources gave, and after maxFallbackFailures such failures in a
// row the source is left alone for the rest of the run.
func TestFallbackAnswersWithoutALaterSourceThatFailsAndThenSwitchesItOff(t *testing.T) {
	boom := errors.New("second: network down")
	first, second := fbSource("first", fbWeak), &fakeSource{name: "second", err: boom}
	f := &Fallback{Sources: []Source{first, second}}
	var notified []SwitchOff
	f.OnSwitchOff(func(off SwitchOff) { notified = append(notified, off) })

	for i := 1; i <= maxFallbackFailures+2; i++ {
		got, err := f.Lookup(context.Background(), testQuery)
		if err != nil || !reflect.DeepEqual(got, fbWeak) {
			t.Fatalf("lookup %d: got %v, %v; want the first source's weak candidates and no error", i, got, err)
		}
		asked, off := min(i, maxFallbackFailures), i >= maxFallbackFailures
		if second.calls != asked || (len(f.SwitchedOff()) == 1) != off {
			t.Errorf("after %d lookups: asked %d times, switched off %v; want %d times, switched off: %v",
				i, second.calls, f.SwitchedOff(), asked, off)
		}
		// Whoever listens is told as it happens, and once.
		if (len(notified) == 1) != off {
			t.Errorf("after %d lookups: notified %v; want one notice from the moment of the switch-off", i, notified)
		}
	}
	if first.calls != maxFallbackFailures+2 {
		t.Errorf("the first source was asked %d times, want every time", first.calls)
	}
	off := f.SwitchedOff()
	if len(off) != 1 || off[0].Source != second.Name() || !strings.Contains(off[0].Reason, boom.Error()) {
		t.Fatalf("SwitchedOff() = %+v; want %s, with the last error (%v) as the reason", off, second.Name(), boom)
	}
	if !reflect.DeepEqual(notified, off) {
		t.Errorf("notified %+v, want what SwitchedOff reports, %+v", notified, off)
	}
}

// Only failures in a row count: an answer from the source starts the count
// again, so a source that fails now and then is kept.
func TestFallbackAnAnswerStartsALaterSourcesFailureCountAgain(t *testing.T) {
	// Failures on both sides of each success, each row one short of the limit.
	row := maxFallbackFailures - 1
	qs := queriesFor(3*row + 2)
	boom := errors.New("second: network down")
	second := &fakeSource{name: "second", failing: map[Query]error{}}
	for i, q := range qs {
		if i%(row+1) != row { // every (row+1)th lookup succeeds
			second.failing[q] = boom
		}
	}
	f := &Fallback{Sources: []Source{&fakeSource{name: "first"}, second}}
	for i, q := range qs {
		if got, err := f.Lookup(context.Background(), q); got != nil || err != nil {
			t.Errorf("lookup %d: got %v, %v; want a no-match", i, got, err)
		}
	}
	if second.calls != len(qs) || len(f.SwitchedOff()) != 0 {
		t.Errorf("asked %d times of %d, switched off %v; want it asked every time", second.calls, len(qs), f.SwitchedOff())
	}

	// And with nothing in between, the same number of failures is too many.
	second = &fakeSource{name: "second", err: boom}
	f = &Fallback{Sources: []Source{&fakeSource{name: "first"}, second}}
	for _, q := range qs {
		f.Lookup(context.Background(), q)
	}
	if second.calls != maxFallbackFailures || len(f.SwitchedOff()) != 1 {
		t.Errorf("asked %d times, switched off %v; want it switched off after %d", second.calls, f.SwitchedOff(), maxFallbackFailures)
	}
}

// The reason ends up on the user's terminal, on one line.
func TestFallbackSwitchOffReasonIsSafeToPrint(t *testing.T) {
	const word = "unreachable"
	boom := errors.New("second:\x1b[31m " + word + "\r\n\tat all " + strings.Repeat("x", 10*maxReasonRunes))
	f := &Fallback{Sources: []Source{&fakeSource{name: "first"}, &fakeSource{name: "second", err: boom}}}
	for i := 0; i < maxFallbackFailures; i++ {
		f.Lookup(context.Background(), testQuery)
	}
	off := f.SwitchedOff()
	if len(off) != 1 {
		t.Fatalf("SwitchedOff() = %+v, want the second source", off)
	}
	reason := off[0].Reason
	if !strings.Contains(reason, word) || strings.ContainsFunc(reason, unicode.IsControl) {
		t.Errorf("reason = %q; want the error's words and no control characters", reason)
	}
	if n := len([]rune(reason)); n > 2*maxReasonRunes {
		t.Errorf("the reason is %d characters; the error's text should be cut near %d", n, maxReasonRunes)
	}
}

func TestFallbackNameNamesEverySource(t *testing.T) {
	f := &Fallback{Sources: []Source{&fakeSource{name: SourceDiscogs}, &fakeSource{name: SourceMusicBrainz}}}
	if got, want := f.Name(), SourceDiscogs+fallbackNameSeparator+SourceMusicBrainz; got != want {
		t.Errorf("Name() = %q, want %q", got, want)
	}
	// A cache wrapped around the whole chain must not file its answers under
	// the first source's name.
	if f.Name() == SourceDiscogs {
		t.Error("the chain has the first source's name")
	}
	if got, err := (&Fallback{}).Lookup(context.Background(), testQuery); got != nil || err != nil {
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
	p, err := Build(context.Background(), tracks, &Fallback{Sources: []Source{down, up}}, AllFields(), nil)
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
	p := buildOne(t, Fields{}, &Fallback{Sources: []Source{first, second}})
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %d, skipped %v", len(p.Entries), p.Skipped)
	}
	e := p.Entries[0]
	if e.Source != SourceMusicBrainz || e.New != (Fields{Genre: "Deep House", Year: "2015"}) {
		t.Errorf("source %q, new %+v; want the second source's genre and year, and no label", e.Source, e.New)
	}

	// And when nothing is usable, the skip still says how weak the best was.
	second = fbSource(SourceMusicBrainz, nil)
	p = buildOne(t, Fields{}, &Fallback{Sources: []Source{first, second}})
	if len(p.Entries) != 0 || !hasReason(p.Skipped, ReasonWeakMatch) {
		t.Fatalf("entries %+v, skipped %v; want a %q skip", p.Entries, p.Skipped, ReasonWeakMatch)
	}
	// Candidates are pooled, so the artist alone does not say whose it was.
	if reason := p.Skipped[0].Reason; !strings.Contains(reason, SourceDiscogs) {
		t.Errorf("reason = %q; want it to name the candidate's source, %s", reason, SourceDiscogs)
	}
}

// A later source that stays throttled is optional help that is not available:
// the lookup is answered with what the earlier sources gave, and that source
// is left alone for the rest of the run.
func TestFallbackSwitchesOffALaterSourceThatStaysThrottled(t *testing.T) {
	other := Query{Artist: testArtist, Title: "Another Track"}
	first := &fakeSource{name: "first", results: map[Query][]Candidate{testQuery: fbWeak}}
	second := &fakeSource{name: "second", err: fmt.Errorf("second: %w", ErrThrottled)}
	f := &Fallback{Sources: []Source{first, second}}

	got, err := f.Lookup(context.Background(), testQuery)
	if err != nil || !reflect.DeepEqual(got, fbWeak) {
		t.Errorf("got %v, %v; want the first source's weak candidates and no error", got, err)
	}
	got, err = f.Lookup(context.Background(), other)
	if err != nil || got != nil {
		t.Errorf("next lookup: got %v, %v; want a no-match", got, err)
	}
	if first.calls != 2 || second.calls != 1 {
		t.Errorf("asked %d and %d times; want 2 and 1: a switched-off source gets no more requests", first.calls, second.calls)
	}
	if got, want := f.SwitchedOff(), []SwitchOff{{Source: second.Name(), Reason: ErrThrottled.Error()}}; !reflect.DeepEqual(got, want) {
		t.Errorf("SwitchedOff() = %+v, want %+v", got, want)
	}
}

// With three sources the one after the switched-off one is still asked, and
// the weak candidates around it are pooled as on the no-usable-match path.
func TestFallbackGoesOnPastASwitchedOffSource(t *testing.T) {
	thirdWeak := []Candidate{{Source: "third", Artist: testArtist, Title: "Another Song"}}
	first, third := fbSource("first", fbWeak), fbSource("third", thirdWeak)
	second := &fakeSource{name: "second", err: fmt.Errorf("second: %w", ErrThrottled)}
	f := &Fallback{Sources: []Source{first, second, third}}
	want := append(append([]Candidate{}, fbWeak...), thirdWeak...)
	for i := 0; i < 2; i++ {
		got, err := f.Lookup(context.Background(), testQuery)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("lookup %d: got %v, %v; want %v", i, got, err, want)
		}
	}
	if first.calls != 2 || second.calls != 1 || third.calls != 2 {
		t.Errorf("asked %d, %d and %d times; want 2, 1 and 2", first.calls, second.calls, third.calls)
	}
}

// The first source is the one the run depends on: its ErrThrottled is the
// lookup's error, every time, and switches nothing off.
func TestFallbackPassesOnTheFirstSourcesErrThrottled(t *testing.T) {
	throttled := fmt.Errorf("first: %w", ErrThrottled)
	first, second := &fakeSource{name: "first", err: throttled}, fbSource("second", fbSecond)
	f := &Fallback{Sources: []Source{first, second}}
	for i := 0; i < 2; i++ {
		if got, err := f.Lookup(context.Background(), testQuery); got != nil || err != throttled {
			t.Errorf("lookup %d: got %v, %v; want the first source's error itself", i, got, err)
		}
	}
	if first.calls != 2 || second.calls != 0 {
		t.Errorf("asked %d and %d times; want 2 and none", first.calls, second.calls)
	}
	if off := f.SwitchedOff(); len(off) != 0 {
		t.Errorf("SwitchedOff() = %v, want none", off)
	}
}
