package enrich

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode"
)

func TestSummaryShowsOldAndNewAndCounts(t *testing.T) {
	p := &Plan{
		Entries: []Entry{
			{Path: "/m/a.mp3", Artist: "Test Artist", Title: "Strong Track", Band: BandStrong, Score: 0.957, Matched: "Candidate One", Source: SourceDiscogs,
				Old: Fields{Genre: GenericGenres[0]}, New: Fields{Genre: "Deep House", Year: "2015"}},
			{Path: "/m/b.mp3", Artist: "Test Artist", Title: "Medium Track", Band: BandMedium, Score: 0.6, Matched: "Candidate Two", Source: SourceMusicBrainz,
				New: Fields{Label: "Test Label"}},
		},
		Skipped:   []Skip{{Name: "/m/c.mp3", Reason: ReasonNoResults}},
		Failed:    []Skip{{Name: "/m/d.mp3", Reason: ReasonLookupFailed}},
		Unchanged: 4,
	}
	var buf bytes.Buffer
	if err := Summary(&buf, p); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Test Artist - Strong Track",
		GenericGenres[0] + " " + arrow + " Deep House",
		noValue + " " + arrow + " 2015",
		noValue + " " + arrow + " Test Label",
		columnMatched,
		columnSource,
		BandStrong.String() + " 0.96  Candidate One  " + SourceDiscogs,
		BandMedium.String() + " 0.60  Candidate Two  " + SourceMusicBrainz,
		"/m/c.mp3: " + ReasonNoResults,
		"/m/d.mp3: " + ReasonLookupFailed,
		fmt.Sprintf("1 %s, 1 %s, 1 skipped, 1 lookups failed, 4 already complete", BandStrong, BandMedium),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestSummaryOfEmptyPlan(t *testing.T) {
	var buf bytes.Buffer
	if err := Summary(&buf, &Plan{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "TRACK") {
		t.Errorf("an empty plan must not print a table header:\n%s", buf.String())
	}
}

func TestSummaryKeepsControlCharactersOutOfTheTable(t *testing.T) {
	p := &Plan{
		Entries: []Entry{{Path: "/m/a.mp3", Artist: "Bad\tArtist", Title: "Line\nBreak\x1b[31m", Band: BandStrong,
			Matched: "Tab\tbed", Old: Fields{Genre: "Old\nGenre"}, New: Fields{Genre: "New\rGenre", Label: "La\tbel", Year: "20\x0015"}}},
		Skipped: []Skip{{Name: "/m/b\n.mp3", Reason: "why\x1b[2J"}},
		Failed:  []Skip{{Name: "/m/c\t.mp3", Reason: "HTTP 500\nfake line"}},
	}
	var buf bytes.Buffer
	if err := Summary(&buf, p); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if i := strings.IndexFunc(out, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }); i >= 0 {
		t.Errorf("output carries the control character %q:\n%q", out[i], out)
	}
	for _, want := range []string{
		"Bad Artist - Line Break [31m",
		"Tab bed",
		"Old Genre " + arrow + " New Genre",
		noValue + " " + arrow + " La bel",
		noValue + " " + arrow + " 20 15",
		"/m/b .mp3: why [2J",
		"/m/c .mp3: HTTP 500 fake line",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// Header and one row; then, each after a blank line, the skip list, the
	// failure list and the totals.
	if got, want := strings.Count(out, "\n"), 2+3+3+2; got != want {
		t.Errorf("output has %d lines, want %d: a value broke a line\n%s", got, want, out)
	}
}

func TestSummaryCutsLongTrackNames(t *testing.T) {
	long := []rune(strings.Repeat("Ünïcödé ", 4*maxTrackWidth))
	p := &Plan{Entries: []Entry{{Artist: "A", Title: string(long), Band: BandStrong, New: Fields{Label: "L"}}}}
	var buf bytes.Buffer
	if err := Summary(&buf, p); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	name := []rune("A - " + string(long))
	if want := string(name[:maxTrackWidth-1]) + ellipsis + "  "; !strings.Contains(out, want) {
		t.Errorf("want the track cut to %d characters ending in %q:\n%s", maxTrackWidth, ellipsis, out)
	}
	if strings.Contains(out, string(name[:maxTrackWidth])) {
		t.Errorf("the track name runs past %d characters:\n%s", maxTrackWidth, out)
	}

	exact := strings.Repeat("x", maxTrackWidth-len("A - "))
	buf.Reset()
	Summary(&buf, &Plan{Entries: []Entry{{Artist: "A", Title: exact, Band: BandStrong, New: Fields{Label: "L"}}}})
	if !strings.Contains(buf.String(), "A - "+exact+"  ") {
		t.Errorf("a name of exactly %d characters must not be cut:\n%s", maxTrackWidth, buf.String())
	}
}
