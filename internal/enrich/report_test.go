package enrich

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestSummaryShowsOldAndNewAndCounts(t *testing.T) {
	p := &Plan{
		Entries: []Entry{
			{Path: "/m/a.mp3", Artist: "Test Artist", Title: "Strong Track", Band: BandStrong,
				Old: Fields{Genre: GenericGenres[0]}, New: Fields{Genre: "Deep House", Year: "2015"}},
			{Path: "/m/b.mp3", Artist: "Test Artist", Title: "Medium Track", Band: BandMedium,
				New: Fields{Label: "Test Label"}},
		},
		Skipped:   []Skip{{Name: "/m/c.mp3", Reason: ReasonNoMatch}},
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
		"/m/c.mp3: " + ReasonNoMatch,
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
