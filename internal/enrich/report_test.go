package enrich

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

func TestSummaryShowsOldAndNewAndCounts(t *testing.T) {
	p := &Plan{
		Entries: []Entry{
			{Path: "/m/a.mp3", Artist: "Test Artist", Title: "Strong Track", Band: BandStrong, Score: 0.957, Matched: "Candidate One", Source: SourceDiscogs,
				Old: Fields{Genre: GenericGenres[0]}, File: Fields{Genre: GenericGenres[0]}, New: Fields{Genre: "Deep House", Year: "2015"}},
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

func TestSummaryMarksOldValuesThatComeFromTheLibrary(t *testing.T) {
	fromFile := Entry{Artist: "A", Title: "From File", Band: BandStrong,
		Old: Fields{Genre: GenericGenres[0]}, File: Fields{Genre: GenericGenres[0]}, New: Fields{Genre: "Deep House", Label: "L"}}
	fromLibrary := Entry{Artist: "A", Title: "From Library", Band: BandStrong,
		Old: Fields{Genre: GenericGenres[1], Year: "1999"}, New: Fields{Genre: "Techno", Label: "L"}}

	var buf bytes.Buffer
	if err := Summary(&buf, &Plan{Entries: []Entry{fromFile, fromLibrary}}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if want := GenericGenres[1] + libraryMark + " " + arrow + " Techno"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	// Only the library's genre is marked: not the file's own value, not a
	// missing one, and not the library's year, which is not shown at all.
	if got := strings.Count(out, libraryMark); got != 1 {
		t.Errorf("%q appears %d times, want once:\n%s", libraryMark, got, out)
	}
	// The legend is one line straight under the table: header, two rows, legend.
	lines := strings.Split(out, "\n")
	if len(lines) < 4 || lines[3] != libraryLegend {
		t.Errorf("want the legend %q on the line under the table:\n%s", libraryLegend, out)
	}

	buf.Reset()
	if err := Summary(&buf, &Plan{Entries: []Entry{fromFile}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), libraryTag) {
		t.Errorf("no value came from the library, yet the output mentions %q:\n%s", libraryTag, buf.String())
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
			Matched: "Tab\tbed", Old: Fields{Genre: "Old\nGenre"}, File: Fields{Genre: "Old\nGenre"}, New: Fields{Genre: "New\rGenre", Label: "La\tbel", Year: "20\x0015"}}},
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

// tableHeader is the first line of a summary.
func tableHeader(t *testing.T, p *Plan) (header, out string) {
	t.Helper()
	var buf bytes.Buffer
	if err := Summary(&buf, p); err != nil {
		t.Fatal(err)
	}
	header, _, _ = strings.Cut(buf.String(), "\n")
	return header, buf.String()
}

func TestSummaryShowsANoteColumnOnlyWhenAnEntryHasANote(t *testing.T) {
	plain := Entry{Artist: "A", Title: "Plain", Band: BandStrong, Score: 1, Matched: "A", Source: SourceDiscogs, New: Fields{Label: "L"}}
	note := fmt.Sprintf(noteAlbumFormat, "Some Album")
	noted := Entry{Artist: "A", Title: "Noted", Band: BandMedium, Score: 1, Matched: "A", Source: SourceDiscogs, New: Fields{Label: "L"}, Note: note}

	header, out := tableHeader(t, &Plan{Entries: []Entry{plain}})
	if strings.Contains(header, columnNote) {
		t.Errorf("no entry has a note, yet the header has %s:\n%s", columnNote, out)
	}
	header, out = tableHeader(t, &Plan{Entries: []Entry{plain, noted}})
	t.Logf("the table with a note:\n%s", out)
	if !strings.HasSuffix(strings.TrimSpace(header), columnNote) {
		t.Errorf("want %s as the last column:\n%s", columnNote, out)
	}
	if strings.Count(out, note) != 1 {
		t.Errorf("want the note %q once, on its entry's row:\n%s", note, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, note) && !strings.HasPrefix(line, "A - Noted") {
			t.Errorf("the note is on the wrong row: %q", line)
		}
	}

	// A note comes from a tag: it is made safe and cut like any other cell.
	long := Entry{Artist: "A", Title: "Long", Band: BandMedium, New: Fields{Label: "L"},
		Note: "without (\x1b[31mBad\tRemix\n) " + strings.Repeat("ü", 3*maxNoteWidth)}
	_, out = tableHeader(t, &Plan{Entries: []Entry{long}})
	if i := strings.IndexFunc(out, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }); i >= 0 {
		t.Errorf("the note put a control character in the table:\n%q", out)
	}
	cut := []rune("without ( [31mBad Remix ) " + strings.Repeat("ü", 3*maxNoteWidth))
	if want := string(cut[:maxNoteWidth-1]) + ellipsis; !strings.Contains(out, want+"\n") {
		t.Errorf("want the note cut to %d characters ending in %q:\n%s", maxNoteWidth, ellipsis, out)
	}
	if got, want := strings.Count(out, "\n"), 2+2; got != want {
		t.Errorf("output has %d lines, want %d: the note broke a line\n%s", got, want, out)
	}
}

// The shape of a single in the second real dry run, Lady Gaga's: three styles,
// of which only the first was shown.
func TestSummaryShowsTheOtherStylesOfTheChosenRelease(t *testing.T) {
	single := release(testTitle, 2008, 0, "Electro", "Synth-pop", "Hip Hop")
	p := buildGenre(t, testQuery, single)
	header, out := tableHeader(t, p)
	if want := noValue + " " + arrow + " Electro  Synth-pop, Hip Hop"; !strings.Contains(out, want) {
		t.Fatalf("output lacks %q:\n%s", want, out)
	}
	if want := single.Styles[1:]; len(p.Entries) != 1 || !reflect.DeepEqual(p.Entries[0].OtherStyles, want) {
		t.Fatalf("entries %+v; want the other styles %q", p.Entries, want)
	}
	// endsWith reports whether the header's last columns are these.
	endsWith := func(header string, columns ...string) bool {
		got := strings.Fields(header)
		return len(got) >= len(columns) && reflect.DeepEqual(got[len(got)-len(columns):], columns)
	}
	if !endsWith(header, columnGenre, columnAlso) {
		t.Errorf("want %s straight after %s:\n%s", columnAlso, columnGenre, out)
	}

	// Beside it: a track found only on an album with more styles than are
	// shown (the "Version" row of the same run), and one with a single style.
	album := release("Version", 2007, 7754, "Instrumental", "House", "Jazz-Rock", "Electro", "Trip Hop")
	onAlbum := buildGenre(t, Query{Artist: testArtist, Title: "Valerie"}, album)
	oneStyle := buildGenre(t, Query{Artist: testArtist, Title: "Levels"}, release("Levels", 2011, 0, "Progressive House"))
	all := &Plan{Fields: FieldSet{Genre: true}, Entries: append(append(p.Entries, onAlbum.Entries...), oneStyle.Entries...)}
	header, out = tableHeader(t, all)
	t.Logf("the table with other styles and a note:\n%s", out)
	if len(album.Styles)-1 <= maxAlsoStyles {
		t.Fatalf("test is broken: the album has no more than %d other styles", maxAlsoStyles)
	}
	shown := strings.Join(album.Styles[1:1+maxAlsoStyles], alsoSeparator)
	note := fmt.Sprintf(noteAlbumFormat, album.Release)
	for _, want := range []string{
		arrow + " " + album.Styles[0] + "       " + shown + "  " + note + "\n",
		arrow + " Progressive House  " + noAlso,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if hidden := album.Styles[1+maxAlsoStyles]; strings.Contains(out, hidden) {
		t.Errorf("more than %d other styles are shown (%q):\n%s", maxAlsoStyles, hidden, out)
	}
	if !endsWith(header, columnGenre, columnAlso, columnNote) {
		t.Errorf("want %s, %s and %s to end the header, in that order:\n%s", columnGenre, columnAlso, columnNote, out)
	}

	// No column when no entry has other styles, or when the genre is not shown.
	if header, out = tableHeader(t, oneStyle); strings.Contains(header, columnAlso) {
		t.Errorf("no entry has other styles, yet the header has %s:\n%s", columnAlso, out)
	}
	if header, out = tableHeader(t, &Plan{Fields: FieldSet{Label: true}, Entries: p.Entries}); strings.Contains(header, columnAlso) {
		t.Errorf("the genre is not shown, yet the header has %s:\n%s", columnAlso, out)
	}

	// The styles come from a service: made safe and cut like any other cell.
	long := Entry{Artist: "A", Title: "Long", Band: BandStrong, New: Fields{Genre: "House"},
		OtherStyles: []string{"Bad\tStyle\x1b[31m", strings.Repeat("ü", 3*maxAlsoWidth)}}
	_, out = tableHeader(t, &Plan{Fields: FieldSet{Genre: true}, Entries: []Entry{long}})
	if i := strings.IndexFunc(out, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }); i >= 0 {
		t.Errorf("a style put a control character in the table:\n%q", out)
	}
	cut := []rune("Bad Style [31m" + alsoSeparator + strings.Repeat("ü", 3*maxAlsoWidth))
	if want := string(cut[:maxAlsoWidth-1]) + ellipsis + "\n"; !strings.Contains(out, want) {
		t.Errorf("want the styles cut to %d characters ending in %q:\n%s", maxAlsoWidth, ellipsis, out)
	}
}

func TestSummaryShowsOnlyTheColumnsOfTheChosenFields(t *testing.T) {
	entry := Entry{Artist: "A", Title: "T", Band: BandStrong, Score: 1, Matched: "A", Source: SourceDiscogs, New: Fields{Genre: "Deep House"}}
	columns := map[string]func(FieldSet) bool{
		columnGenre: func(s FieldSet) bool { return s.Genre },
		columnLabel: func(s FieldSet) bool { return s.Label },
		columnYear:  func(s FieldSet) bool { return s.Year },
	}
	for _, fields := range []FieldSet{{Genre: true}, {Label: true}, {Year: true}, {Genre: true, Year: true}, AllFields()} {
		header, out := tableHeader(t, &Plan{Entries: []Entry{entry}, Fields: fields})
		for column, chosen := range columns {
			if has := strings.Contains(header, column); has != chosen(fields) {
				t.Errorf("fields %s: the header has %s: %v\n%s", fields, column, has, out)
			}
		}
		for _, always := range []string{columnMatched, columnSource} {
			if !strings.Contains(header, always) {
				t.Errorf("fields %s: the header lacks %s:\n%s", fields, always, out)
			}
		}
	}
	// The genre column still holds the change when it is the only one.
	_, out := tableHeader(t, &Plan{Entries: []Entry{entry}, Fields: FieldSet{Genre: true}})
	if !strings.Contains(out, noValue+" "+arrow+" Deep House\n") {
		t.Errorf("want the genre change to end the row:\n%s", out)
	}
	// A plan made by hand, with no fields named, shows them all.
	header, out := tableHeader(t, &Plan{Entries: []Entry{entry}})
	for column := range columns {
		if !strings.Contains(header, column) {
			t.Errorf("a plan with no fields set lacks %s:\n%s", column, out)
		}
	}
}
