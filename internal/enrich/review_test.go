package enrich

import (
	"bytes"
	"encoding/csv"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// reviewName is the review file's name in a test's own folder.
const reviewName = "review.csv"

// sheet is a review file as a spreadsheet holds it: a header and rows of
// cells, for a test to change the way a person would and save again.
type sheet struct {
	header []string
	rows   [][]string
}

// openSheet reads the review file at path with encoding/csv alone, sharing
// nothing with ReadReview but the byte-order mark's constant.
func openSheet(t *testing.T, path string) *sheet {
	t.Helper()
	data := bytes.TrimPrefix(mustRead(t, path), []byte(utf8BOM))
	recs, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) == 0 {
		t.Fatal("the review file has no header")
	}
	return &sheet{header: recs[0], rows: recs[1:]}
}

func (s *sheet) col(t *testing.T, name string) int {
	t.Helper()
	i := slices.Index(s.header, name)
	if i < 0 {
		t.Fatalf("no column %q in %v", name, s.header)
	}
	return i
}

func (s *sheet) get(t *testing.T, row int, name string) string {
	t.Helper()
	return s.rows[row][s.col(t, name)]
}

func (s *sheet) set(t *testing.T, row int, name, value string) {
	t.Helper()
	s.rows[row][s.col(t, name)] = value
}

// encode is the sheet as a program would save it: with the given separator,
// line ending and, when bom is set, a byte-order mark first.
func (s *sheet) encode(t *testing.T, comma rune, crlf, bom bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	if bom {
		buf.WriteString(utf8BOM)
	}
	w := csv.NewWriter(&buf)
	w.Comma, w.UseCRLF = comma, crlf
	if err := w.WriteAll(append([][]string{s.header}, s.rows...)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// save writes the sheet over the file at path, plainly.
func (s *sheet) save(t *testing.T, path string) {
	t.Helper()
	writeRaw(t, path, s.encode(t, ',', false, false))
}

// mediumFor makes a tagged file holding file in a folder of its own and a
// medium entry, planned just now, that proposes add for it.
func mediumFor(t *testing.T, file, add Fields) Entry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, file)
	e := entryFor(t, path, add)
	e.Artist, e.Title = testArtist, testTitle
	e.Band, e.Score, e.Source, e.Matched = BandMedium, 0.75, "fake", testArtist
	return e
}

// writeReviewOf writes the entries' review file into a new folder and returns
// its path.
func writeReviewOf(t *testing.T, entries ...Entry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), reviewName)
	medium := 0
	for _, e := range entries {
		if e.Band == BandMedium {
			medium++
		}
	}
	n, left, err := WriteReview(path, &Plan{Entries: entries}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("WriteReview left out %+v", left)
	}
	if n != medium {
		t.Fatalf("WriteReview wrote %d rows, want %d", n, medium)
	}
	return path
}

// reviewed writes the entries' review file, lets edit change it, saves it and
// reads it back for all fields.
func reviewed(t *testing.T, edit func(s *sheet), entries ...Entry) *Review {
	t.Helper()
	path := writeReviewOf(t, entries...)
	s := openSheet(t, path)
	edit(s)
	s.save(t, path)
	return mustReadReview(t, path, AllFields())
}

func mustReadReview(t *testing.T, path string, fields FieldSet) *Review {
	t.Helper()
	rev, err := ReadReview(path, fields)
	if err != nil {
		t.Fatal(err)
	}
	if rev.Rows != len(rev.Accepted)+len(rev.Problems)+rev.Skipped {
		t.Errorf("%d rows, but %d accepted, %d problems and %d skipped", rev.Rows, len(rev.Accepted), len(rev.Problems), rev.Skipped)
	}
	return rev
}

// accept marks row as a person would.
func accept(t *testing.T, s *sheet, row int) {
	t.Helper()
	s.set(t, row, colDecision, DecisionAccept)
}

// oneAccepted fails the test unless rev is one accepted entry and nothing else.
func oneAccepted(t *testing.T, rev *Review) ReviewedEntry {
	t.Helper()
	if len(rev.Accepted) != 1 || len(rev.Problems) != 0 {
		t.Fatalf("accepted %+v, problems %+v; want one entry accepted", rev.Accepted, rev.Problems)
	}
	return rev.Accepted[0]
}

// oneProblem fails the test unless rev is one problem, for reason (with or
// without detail), and nothing accepted. It returns the problem.
func oneProblem(t *testing.T, rev *Review, reason string) RowProblem {
	t.Helper()
	if len(rev.Accepted) != 0 || len(rev.Problems) != 1 {
		t.Fatalf("accepted %+v, problems %+v; want one problem: %s", rev.Accepted, rev.Problems, reason)
	}
	p := rev.Problems[0]
	if p.Reason != reason && !strings.HasPrefix(p.Reason, reason+": ") {
		t.Errorf("problem %q, want %q", p.Reason, reason)
	}
	return p
}

func TestReviewRoundTripIsWrittenToTheFile(t *testing.T) {
	e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno", Label: "Test Label", Year: "2001"})
	e.Note, e.OtherStyles = `from "Some Album"`, []string{"Acid", "Hard Techno"}

	got := oneAccepted(t, reviewed(t, func(s *sheet) { accept(t, s, 0) }, e))

	if got.Path != e.Path || got.Old != e.Old || got.File != e.File || got.New != e.New {
		t.Errorf("read back %+v, want %+v", got, e)
	}
	if got.Proposed != e.New || got.Edited() != (FieldSet{}) || got.GenreNotOffered() || got.Row != 2 || got.Name != e.Path {
		t.Errorf("a row left as proposed read back as proposed %+v, edited %+v, row %d, name %q", got.Proposed, got.Edited(), got.Row, got.Name)
	}
	if !got.Planned.same(e.Planned) || !got.Planned.known() {
		t.Errorf("state read back %+v, want %+v", got.Planned, e.Planned)
	}
	if got.Artist != e.Artist || got.Title != e.Title || got.Band != BandMedium || got.Source != e.Source ||
		got.Matched != e.Matched || got.Note != e.Note || !slices.Equal(got.OtherStyles, e.OtherStyles) || got.Score != e.Score {
		t.Errorf("what is shown read back as %+v, want %+v", got, e)
	}
	mustApply(t, got.Entry)
	want := Fields{Genre: "Techno", Label: "Test Label", Year: "2001"}
	if tags := readBack(t, e.Path).Fields; tags != want {
		t.Errorf("tags = %+v, want %+v", tags, want)
	}
}

func TestReviewedEntryIsRefusedWhenTheFileChangedSinceThePlan(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, path string){
		"other tags": func(t *testing.T, path string) {
			writeMP3(t, path, testArtist, "Another Track", Fields{Genre: GenericGenres[0]})
		},
		"touched": func(t *testing.T, path string) {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(path, later, later); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno"})
			got := oneAccepted(t, reviewed(t, func(s *sheet) { accept(t, s, 0) }, e))
			change(t, e.Path)
			wantRefused(t, got.Entry, ReasonChanged, e.Path, mustRead(t, e.Path))
		})
	}
}

func TestReviewTakesAnEditedValue(t *testing.T) {
	e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno"})
	e.OtherStyles = []string{"Acid"}
	got := oneAccepted(t, reviewed(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewGenre, "  "+s.get(t, 0, colOtherStyles)+" ") // typed with stray spaces
		s.set(t, 0, colNewYear, "1999")                                // a field the plan left alone, and it is empty
	}, e))
	want := Fields{Genre: e.OtherStyles[0], Year: "1999"}
	if got.New != want {
		t.Fatalf("New = %+v, want %+v", got.New, want)
	}
	// The row says what the plan had proposed and which fields were changed.
	// One of the other styles on offer needs no further remark.
	if got.Proposed != e.New || got.Edited() != (FieldSet{Genre: true, Year: true}) || got.GenreNotOffered() {
		t.Errorf("proposed %+v, edited %+v, genre not offered %v", got.Proposed, got.Edited(), got.GenreNotOffered())
	}
	mustApply(t, got.Entry)
	if tags := readBack(t, e.Path).Fields; tags != want {
		t.Errorf("tags = %+v, want %+v", tags, want)
	}
}

func TestReviewDoesNotWriteABlankedField(t *testing.T) {
	e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno", Year: "2001"})
	got := oneAccepted(t, reviewed(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewYear, " ")
	}, e))
	if want := (Fields{Genre: "Techno"}); got.New != want {
		t.Fatalf("New = %+v, want %+v", got.New, want)
	}
	if got.Edited() != (FieldSet{Year: true}) || got.Proposed != e.New {
		t.Errorf("edited %+v, proposed %+v; a blanked value is an edit", got.Edited(), got.Proposed)
	}
	mustApply(t, got.Entry)
	if tags := readBack(t, e.Path).Fields; tags != (Fields{Genre: "Techno"}) {
		t.Errorf("tags = %+v; the blanked year must not be written", tags)
	}
}

func TestReviewReturnsOnlyAcceptedRows(t *testing.T) {
	var entries []Entry
	decisions := append([]string{""}, skipValues...)
	for _, v := range acceptValues {
		decisions = append(decisions, v, "  "+strings.ToUpper(v)+" ")
	}
	for range decisions {
		entries = append(entries, mediumFor(t, Fields{}, Fields{Genre: "Techno"}))
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })

	rev := reviewed(t, func(s *sheet) {
		for i, d := range decisions {
			s.set(t, i, colDecision, d)
		}
	}, entries...)

	var want []string
	for i, d := range decisions {
		if slices.Contains(acceptValues, strings.ToLower(strings.TrimSpace(d))) {
			want = append(want, entries[i].Path)
		}
	}
	var got []string
	for _, e := range rev.Accepted {
		got = append(got, e.Path)
	}
	if !slices.Equal(got, want) || len(rev.Problems) != 0 {
		t.Errorf("accepted %v, problems %+v; want %v in the file's order", got, rev.Problems, want)
	}
	if rev.Rows != len(decisions) || rev.Skipped != 1+len(skipValues) {
		t.Errorf("%d rows, %d skipped", rev.Rows, rev.Skipped)
	}
	if !slices.Contains(acceptValues, DecisionAccept) || !slices.Contains(skipValues, DecisionSkip) {
		t.Error("the two named decisions must be among the known values")
	}
}

// With the run's fields given, a row is taken once the value of the field
// left out is blanked.
func TestReviewTakesARowOnceTheUnchosenFieldIsBlanked(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno", Label: "Test Label"})
	path := writeReviewOf(t, e)
	s := openSheet(t, path)
	accept(t, s, 0)
	s.set(t, 0, colNewLabel, "")
	s.save(t, path)
	got := oneAccepted(t, mustReadReview(t, path, FieldSet{Genre: true}))
	if got.New != (Fields{Genre: "Techno"}) {
		t.Errorf("New = %+v", got.New)
	}
}

func TestReviewDuplicateRowsForAFileAreProblems(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	other := mediumFor(t, Fields{}, Fields{Genre: "House"})
	path := writeReviewOf(t, e, other)
	s := openSheet(t, path)
	first := s.col(t, colPath)
	slices.SortFunc(s.rows, func(a, b []string) int { return strings.Compare(a[first], b[first]) })
	// The same file three more times: accepted, left open, and accepted with
	// another value.
	for _, decision := range []string{DecisionAccept, "", DecisionAccept} {
		row := slices.Clone(s.rows[0])
		row[s.col(t, colDecision)] = decision
		s.rows = append(s.rows, row)
	}
	s.set(t, 4, colNewGenre, "Trance")
	for i := range 2 {
		accept(t, s, i)
	}
	s.save(t, path)

	rev := mustReadReview(t, path, AllFields())
	if len(rev.Accepted) != 2 || rev.Accepted[0].Path == rev.Accepted[1].Path {
		t.Fatalf("accepted %+v; want each file once", rev.Accepted)
	}
	for _, got := range rev.Accepted {
		if got.New.Genre == "Trance" {
			t.Error("a later row for the same file was taken")
		}
	}
	var rows []int
	for _, p := range rev.Problems {
		if p.Reason != ProblemDuplicate {
			t.Errorf("problem %q, want %q", p.Reason, ProblemDuplicate)
		}
		rows = append(rows, p.Row)
	}
	if !slices.Equal(rows, []int{4, 6}) || rev.Skipped != 1 {
		t.Errorf("problems at rows %v, %d skipped; want the two later accepted rows, 4 and 6", rows, rev.Skipped)
	}
}

// A first row for a file that was not accepted still makes a later one a
// duplicate: which of the two the person meant is not for the program to say.
func TestReviewADuplicateOfASkippedRowIsAProblemToo(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	rev := reviewed(t, func(s *sheet) {
		s.rows = append(s.rows, slices.Clone(s.rows[0]))
		accept(t, s, 1)
	}, e)
	if p := oneProblem(t, rev, ProblemDuplicate); p.Row != 3 {
		t.Errorf("row %d, want 3", p.Row)
	}
}

func TestReadReviewSurvivesASpreadsheet(t *testing.T) {
	e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno", Year: "2001"})
	e.Artist = "Björk, Sigur Rós; “quoted”" // separators and quotes inside a cell
	for name, saved := range map[string]func(s *sheet) []byte{
		"no byte-order mark": func(s *sheet) []byte { return s.encode(t, ',', false, false) },
		"byte-order mark":    func(s *sheet) []byte { return s.encode(t, ',', false, true) },
		"CRLF":               func(s *sheet) []byte { return s.encode(t, ',', true, true) },
		"semicolons":         func(s *sheet) []byte { return s.encode(t, ';', true, true) },
		"tabs":               func(s *sheet) []byte { return s.encode(t, '\t', false, false) },
		"columns reordered":  func(s *sheet) []byte { reverseColumns(s); return s.encode(t, ',', false, false) },
		"extra columns": func(s *sheet) []byte {
			addColumn(s, "my notes", "check this one")
			return s.encode(t, ',', true, false)
		},
		"header in other case": func(s *sheet) []byte { upperHeader(s); return s.encode(t, ',', false, false) },
		"trailing empty rows": func(s *sheet) []byte {
			empty := make([]string, len(s.header))
			s.rows = append(s.rows, empty, empty)
			return append(s.encode(t, ',', true, false), "\r\n\r\n"...)
		},
		"optional columns removed": func(s *sheet) []byte {
			for _, col := range reviewHeader {
				if !slices.Contains(reviewRequired, col) {
					removeColumn(t, s, col)
				}
			}
			return s.encode(t, ',', false, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeReviewOf(t, e)
			s := openSheet(t, path)
			accept(t, s, 0)
			writeRaw(t, path, saved(s))
			got := oneAccepted(t, mustReadReview(t, path, AllFields()))
			if got.Path != e.Path || got.New != e.New || got.File != e.File || !got.Planned.same(e.Planned) {
				t.Errorf("read back %+v, want %+v", got, e)
			}
			if got.Artist != e.Artist && name != "optional columns removed" {
				t.Errorf("artist %q, want %q", got.Artist, e.Artist)
			}
		})
	}
}

func reverseColumns(s *sheet) {
	slices.Reverse(s.header)
	for _, row := range s.rows {
		slices.Reverse(row)
	}
}

func addColumn(s *sheet, name, value string) {
	s.header = append([]string{name}, s.header...)
	for i := range s.rows {
		s.rows[i] = append([]string{value}, s.rows[i]...)
	}
	s.header = append(s.header, "")
	for i := range s.rows {
		s.rows[i] = append(s.rows[i], "", "more")
	}
}

func upperHeader(s *sheet) {
	for i, h := range s.header {
		s.header[i] = " " + strings.ToUpper(h) + " "
	}
}

func removeColumn(t *testing.T, s *sheet, name string) {
	i := s.col(t, name)
	s.header = slices.Delete(s.header, i, i+1)
	for r := range s.rows {
		s.rows[r] = slices.Delete(s.rows[r], i, i+1)
	}
}

func TestReadReviewRefusesAColumnThatIsThereTwice(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	path := writeReviewOf(t, e)
	s := openSheet(t, path)
	s.header = append(s.header, colNewGenre)
	s.rows[0] = append(s.rows[0], "House")
	accept(t, s, 0)
	s.save(t, path)
	if _, err := ReadReview(path, AllFields()); !errors.Is(err, ErrReviewColumns) || !strings.Contains(err.Error(), colNewGenre) {
		t.Errorf("err %v; want %v naming %s", err, ErrReviewColumns, colNewGenre)
	}
}

func TestReadReviewWholeFileErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadReview(filepath.Join(dir, "none.csv"), AllFields()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file that is not there: %v", err)
	}
	for name, content := range map[string]string{"empty": "", "a byte-order mark alone": utf8BOM, "blank lines": "\r\n\n"} {
		path := filepath.Join(dir, "empty.csv")
		writeRaw(t, path, []byte(content))
		if _, err := ReadReview(path, AllFields()); !errors.Is(err, ErrReviewEmpty) {
			t.Errorf("%s: err %v, want %v", name, err, ErrReviewEmpty)
		}
	}
	path := filepath.Join(dir, "broken.csv")
	writeRaw(t, path, []byte(strings.Join(reviewHeader, ",")+"\n\"an open quote,\n"))
	if rev, err := ReadReview(path, AllFields()); err == nil || rev != nil {
		t.Errorf("a file that is not CSV: review %+v, err %v", rev, err)
	}
}

func TestReadReviewOfAHeaderAloneIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), reviewName)
	writeRaw(t, path, []byte(strings.Join(reviewHeader, ",")+"\n"))
	if rev := mustReadReview(t, path, AllFields()); rev.Rows != 0 || len(rev.Accepted)+len(rev.Problems) != 0 {
		t.Errorf("review %+v", rev)
	}
}

// formulaLike is values a spreadsheet would run or reinterpret when a cell
// starts with them, and values that look like the guard itself.
func formulaLike() []string {
	values := []string{formulaGuard + "90s House", formulaGuard, formulaGuard + formulaGuard, "plain", ""}
	for _, c := range formulaStarts {
		values = append(values, string(c)+"SUM(A1)", formulaGuard+string(c)+"x", formulaGuard+formulaGuard+string(c))
	}
	return values
}

func TestGuardedValuesReadBackAsTheyWere(t *testing.T) {
	for _, v := range formulaLike() {
		g := guarded(v)
		if g != "" && strings.ContainsRune(formulaStarts, rune(g[0])) {
			t.Errorf("guarded(%q) = %q still starts as a formula does", v, g)
		}
		if got := unguarded(g); got != v {
			t.Errorf("%q was written as %q and read back as %q", v, g, got)
		}
	}
	// What a person types is not touched unless it is a guarded formula.
	for _, typed := range []string{formulaGuard + "90s House", "Drum & Bass", "R+B"} {
		if got := unguarded(typed); got != typed {
			t.Errorf("unguarded(%q) = %q", typed, got)
		}
	}
}

func TestReviewModificationTimeRoundTripsExactly(t *testing.T) {
	// Kept to the nanosecond, whatever zone the time is expressed in and
	// whatever zone it is read in.
	instants := []time.Time{
		time.Unix(1700000000, 123456789),
		time.Unix(1700000000, 0),
		time.Unix(1700000000, 1),
		time.Unix(1700000000, 999999999),
		time.Unix(-1, 500), // before 1970
		time.Date(2026, 12, 3, 23, 59, 59, 100, time.FixedZone("east", 14*3600)),
	}
	for _, at := range instants {
		cell := mtimeCell(at)
		for _, zone := range []*time.Location{time.UTC, time.FixedZone("west", -11*3600)} {
			if other := mtimeCell(at.In(zone)); other != cell {
				t.Errorf("%v is written %q, and %q in another zone", at, cell, other)
			}
		}
		got, ok := parseMtime(cell)
		if !ok || !got.Equal(at) || got.UnixNano() != at.UnixNano() {
			t.Errorf("%v was written %q and read back as %v (%v)", at, cell, got, ok)
		}
		if _, err := time.Parse(time.RFC3339Nano, cell); err == nil || isNumber(cell) {
			t.Errorf("%q could be reformatted by a spreadsheet as a date or a number", cell)
		}
	}
	for _, bad := range []string{"", "1700000000", "1700000000.5", mtimeCell(instants[0]) + "0", strings.ToUpper(mtimeCell(instants[0])) + " "} {
		if got, ok := parseMtime(bad); ok {
			t.Errorf("parseMtime(%q) = %v; only the form written may be read", bad, got)
		}
	}

	// And through a file: the entry's time, set on the file itself.
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	if err := os.Chtimes(e.Path, instants[0], instants[0]); err != nil {
		t.Fatal(err)
	}
	e = entryFor(t, e.Path, e.New)
	e.Band = BandMedium
	got := oneAccepted(t, reviewed(t, func(s *sheet) { accept(t, s, 0) }, e))
	if !got.Planned.ModTime.Equal(e.Planned.ModTime) || got.Planned.ModTime.UnixNano() != e.Planned.ModTime.UnixNano() {
		t.Errorf("modification time %v read back as %v", e.Planned.ModTime, got.Planned.ModTime)
	}
	mustApply(t, got.Entry)
}

func isNumber(s string) bool {
	return strings.Trim(s, "0123456789.-+eE") == ""
}

// recheck gives row the check of its cells as they now are, as someone would
// who worked the check out again after changing a checked cell.
func recheck(t *testing.T, s *sheet, row int) {
	t.Helper()
	s.set(t, row, colCheck, reviewCheck(func(col string) string { return unguarded(s.get(t, row, col)) }))
}

func TestReviewRowProblems(t *testing.T) {
	generic := Fields{Genre: GenericGenres[0]}
	techno := Fields{Genre: "Techno"}
	// rechecked changes a checked cell and the check with it: what is left to
	// stop the row is the rule the case is about.
	rechecked := func(col, value string) func(s *sheet) {
		return func(s *sheet) {
			s.set(t, 0, col, value)
			recheck(t, s, 0)
		}
	}
	newGenre := func(value string) func(s *sheet) {
		return func(s *sheet) { s.set(t, 0, colNewGenre, value) }
	}
	cases := []struct {
		name   string
		file   Fields         // what the file holds
		add    Fields         // what the plan proposes
		entry  func(e *Entry) // changes to the entry before it is written
		edit   func(s *sheet) // what the person does, besides accepting
		fields FieldSet       // AllFields when not set
		want   string
	}{
		{name: "a decision that is not known", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colDecision, "maybe") }, want: ProblemDecision},
		{name: "every proposed value blanked", file: generic, add: Fields{Genre: "Techno", Year: "2001"},
			edit: func(s *sheet) { s.set(t, 0, colNewGenre, ""); s.set(t, 0, colNewYear, "  ") }, want: ProblemNothingProposed},
		{name: "a genre over a specific one", file: techno, add: Fields{Label: "Test Label"},
			edit: newGenre("House"), want: ProblemWriteRule},
		{name: "a genre over a specific one of the library", file: generic, add: Fields{Label: "Test Label"},
			entry: func(e *Entry) { e.Old.Genre = "Deep Tech" },
			edit:  newGenre("House"), want: ProblemWriteRule},
		{name: "a genre over a specific one in the file alone", file: techno, add: Fields{Label: "Test Label"},
			entry: func(e *Entry) { e.Old.Genre = GenericGenres[0] },
			edit:  newGenre("House"), want: ProblemWriteRule},
		{name: "a label over one", file: Fields{Label: "Kept"}, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewLabel, "Other") }, want: ProblemWriteRule},
		{name: "a label over the library's", file: Fields{}, add: techno,
			entry: func(e *Entry) { e.Old.Label = "Kept In The Library" },
			edit:  func(s *sheet) { s.set(t, 0, colNewLabel, "Other") }, want: ProblemWriteRule},
		{name: "a label over one in the file alone", file: Fields{Label: "Kept"}, add: techno,
			entry: func(e *Entry) { e.Old.Label = "" },
			edit:  func(s *sheet) { s.set(t, 0, colNewLabel, "Other") }, want: ProblemWriteRule},
		{name: "a year over one", file: Fields{Year: "1999"}, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewYear, "2001") }, want: ProblemWriteRule},
		{name: "a year over one in the file alone", file: Fields{Year: "1999"}, add: techno,
			entry: func(e *Entry) { e.Old.Year = "" },
			edit:  func(s *sheet) { s.set(t, 0, colNewYear, "2001") }, want: ProblemWriteRule},
		{name: "a field the run does not work on", file: generic, add: Fields{Genre: "Techno", Label: "Test Label"},
			fields: FieldSet{Genre: true}, want: ProblemFieldNotChosen},
		{name: "a generic genre", file: generic, add: techno,
			edit: newGenre(strings.ToLower(GenericGenres[1])), want: ProblemGenericGenre},
		{name: "a generic genre with an accent and a mark", file: generic, add: techno,
			edit: newGenre(strings.Replace(GenericGenres[0], "a", "á", 1) + "!"), want: ProblemGenericGenre},
		{name: "a generic genre with a space that cannot be seen", file: generic, add: techno,
			edit: newGenre(GenericGenres[0][:2] + "\u200b" + GenericGenres[0][2:]), want: ReasonInvalidValue},
		{name: "a generic genre with a letter of another alphabet", file: generic, add: techno,
			edit: newGenre(strings.Replace(GenericGenres[0], "a", "\u0430", 1)), want: ReasonInvalidValue},
		{name: "a value with no letter or digit", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewLabel, "?!") }, want: ReasonInvalidValue},
		{name: "a year that is not one", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewYear, "20011") }, want: ReasonInvalidValue},
		{name: "a year before any release", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewYear, strconv.Itoa(mbMinYear-1)) }, want: ReasonInvalidValue},
		{name: "a year that has not come", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewYear, strconv.Itoa(time.Now().Year()+mbYearsAhead+1)) }, want: ReasonInvalidValue},
		{name: "a genre read as a number", file: generic, add: techno,
			edit: newGenre("17"), want: ReasonInvalidValue},
		{name: "a row with no file state", file: generic, add: techno,
			edit: rechecked(colFileMtime, mtimeCell(time.Time{})), want: ReasonNoIdentity},
		{name: "a path that is not whole", file: generic, add: techno,
			edit: rechecked(colPath, "t.mp3"), want: ProblemPath},
		{name: "a path that is not plain", file: generic, add: techno,
			edit: func(s *sheet) {
				p := s.get(t, 0, colPath)
				rechecked(colPath, filepath.Dir(p)+string(filepath.Separator)+"."+string(filepath.Separator)+filepath.Base(p))(s)
			}, want: ProblemPath},
		{name: "a size that is not a number", file: generic, add: techno,
			edit: rechecked(colFileSize, "1E+05"), want: ProblemPlanColumns},
		{name: "a size with a zero before it", file: generic, add: techno,
			edit: func(s *sheet) { rechecked(colFileSize, "0"+s.get(t, 0, colFileSize))(s) }, want: ProblemPlanColumns},
		{name: "a time that is not one", file: generic, add: techno,
			edit: rechecked(colFileMtime, "45000.5"), want: ProblemPlanColumns},
		{name: "a row cut short", file: generic, add: techno,
			edit: func(s *sheet) { s.rows[0] = s.rows[0][:s.col(t, colPath)+1] }, want: ProblemPlanColumns},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := mediumFor(t, tc.file, tc.add)
			if tc.entry != nil {
				tc.entry(&e)
			}
			path := writeReviewOf(t, e)
			s := openSheet(t, path)
			accept(t, s, 0)
			if tc.edit != nil {
				tc.edit(s)
			}
			s.save(t, path)
			fields := tc.fields
			if fields == (FieldSet{}) {
				fields = AllFields()
			}
			p := oneProblem(t, mustReadReview(t, path, fields), tc.want)
			if p.Row != 2 || p.Name != e.Path {
				t.Errorf("problem at row %d named %q; want row 2 (the header is row 1) named by the track column", p.Row, p.Name)
			}
		})
	}
}

// The rechecked cases above would prove nothing if a recheck alone made a
// row a problem.
func TestReviewTakesARowWhoseCheckWasWorkedOutAgain(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	got := oneAccepted(t, reviewed(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colFileTitle, "Another Title")
		recheck(t, s, 0)
	}, e))
	if got.Planned.Title == e.Planned.Title {
		t.Error("the changed cell was not read")
	}
}

// The columns the check must cover, named here one by one: the list the code
// goes by (reviewChecked) is held to this one, not the other way round.
var mustBeChecked = []string{
	colPath,
	colCurrentGenre, colCurrentLabel, colCurrentYear,
	colOtherStyles,
	colProposedGenre, colProposedLabel, colProposedYear,
	colFileGenre, colFileLabel, colFileYear,
	colFileArtist, colFileTitle, colFileSize, colFileMtime,
}

// Every column the entry is rebuilt from is held to what was written: a cell
// a spreadsheet reformatted, or one a person changed (the current genre
// blanked, say, to get a genre written over a specific one), is a problem.
func TestReviewRefusesARowWhosePlanColumnsChanged(t *testing.T) {
	for _, col := range mustBeChecked {
		if !slices.Contains(reviewChecked, col) {
			t.Errorf("%s is not under the check", col)
		}
	}
	if len(reviewChecked) != len(mustBeChecked) {
		t.Errorf("the check covers %v; the test knows %v", reviewChecked, mustBeChecked)
	}
	// Two rows that are fine as they stand, which between them have a value
	// in every checked cell.
	shapes := map[string]func(t *testing.T) Entry{
		"all proposed": func(t *testing.T) Entry {
			e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "House", Label: "Test Label", Year: "2001"})
			e.OtherStyles = []string{"Acid"}
			return e
		},
		"label and year kept": func(t *testing.T) Entry {
			return mediumFor(t, Fields{Genre: GenericGenres[0], Label: "Kept", Year: "1999"}, Fields{Genre: "House"})
		},
	}
	for _, col := range append([]string{colCheck}, mustBeChecked...) {
		blanked := false
		for shape, entry := range shapes {
			for name, change := range map[string]func(string) string{
				"changed": func(v string) string { return v + "1" },
				"blanked": func(string) string { return "" },
			} {
				t.Run(col+" "+name+", "+shape, func(t *testing.T) {
					e := entry(t)
					path := writeReviewOf(t, e)
					s := openSheet(t, path)
					accept(t, s, 0)
					before := s.get(t, 0, col)
					if change(before) == before {
						t.Skip("the cell is empty in this row")
					}
					blanked = blanked || name == "blanked"
					s.save(t, path)
					oneAccepted(t, mustReadReview(t, path, AllFields())) // fine until the cell changes
					s.set(t, 0, col, change(before))
					s.save(t, path)
					oneProblem(t, mustReadReview(t, path, AllFields()), ProblemPlanColumns)
				})
			}
		}
		if !blanked {
			t.Errorf("%s was never blanked: no row of the test has a value there", col)
		}
	}
}

// The check tells values apart by where each ends: the same characters
// divided otherwise between two cells are another row.
func TestReviewCheckKeepsCellsApart(t *testing.T) {
	a, b := reviewChecked[0], reviewChecked[1]
	check := func(first, second string) string {
		return reviewCheck(func(col string) string {
			switch col {
			case a:
				return first
			case b:
				return second
			}
			return ""
		})
	}
	if check("ab", "c") == check("a", "bc") || check("", "abc") == check("abc", "") {
		t.Error("two rows of different cells have one check")
	}
	if got := check("ab", "c"); !strings.HasPrefix(got, checkPrefix) || len(got) != len(checkPrefix)+checkHexLen || isNumber(got) {
		t.Errorf("check %q", got)
	}
}

func TestParseSizeReadsOnlyWhatIsWritten(t *testing.T) {
	for _, n := range []int64{0, 7, 92, 1 << 40} {
		if got, ok := parseSize(strconv.FormatInt(n, 10)); !ok || got != n {
			t.Errorf("parseSize of %d = %d, %v", n, got, ok)
		}
	}
	for _, bad := range []string{"", "007", "+7", "-7", "-0", " 7", "7 ", "7.0", "1E+05", "0x10"} {
		if got, ok := parseSize(bad); ok {
			t.Errorf("parseSize(%q) = %d; only the form written may be read", bad, got)
		}
	}
}

// The known decisions, named here one by one.
func TestReviewDecisionsAreExactlyTheKnownOnes(t *testing.T) {
	if want := []string{DecisionAccept, decisionYes, decisionY}; !slices.Equal(acceptValues, want) {
		t.Errorf("accept values %v, want %v", acceptValues, want)
	}
	if want := []string{DecisionSkip, decisionNo, decisionN}; !slices.Equal(skipValues, want) {
		t.Errorf("skip values %v, want %v", skipValues, want)
	}
	// What a spreadsheet makes of a tick box, what crosses a row out, and
	// what only sounds like yes.
	for _, decision := range []string{"1", "TRUE", "ok", "x", "X", "0", "accepted", DecisionAccept + " " + DecisionAccept} {
		e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
		rev := reviewed(t, func(s *sheet) { s.set(t, 0, colDecision, decision) }, e)
		if p := oneProblem(t, rev, ProblemDecision); !strings.Contains(p.Reason, decision) {
			t.Errorf("the problem %q does not show the decision %q", p.Reason, decision)
		}
	}
}

// What sorting one column, or deleting a cell so that the rest moves up, does
// to a review file: each row's new value is now another row's. Both rows are
// still accepted (the values are ones that may be written), and each says
// that it is not what the plan proposed for it.
func TestReviewMarksValuesThatMovedToAnotherRow(t *testing.T) {
	a := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno", Label: "Label A", Year: "2001"})
	b := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Bossa Nova", Label: "Label B", Year: "1964"})
	a.OtherStyles, b.OtherStyles = []string{"Acid"}, []string{"Samba"}
	proposed := map[string]Fields{a.Path: a.New, b.Path: b.New}

	for name, moved := range map[string]struct {
		cols []string
		want FieldSet
	}{
		"the genres":   {[]string{colNewGenre}, FieldSet{Genre: true}},
		"the labels":   {[]string{colNewLabel}, FieldSet{Label: true}},
		"every value":  {[]string{colNewGenre, colNewLabel, colNewYear}, AllFields()},
		"the decision": {[]string{colDecision}, FieldSet{}}, // both rows are accepted: nothing to see
	} {
		t.Run(name, func(t *testing.T) {
			rev := reviewed(t, func(s *sheet) {
				accept(t, s, 0)
				accept(t, s, 1)
				for _, col := range moved.cols {
					first := s.get(t, 0, col)
					s.set(t, 0, col, s.get(t, 1, col))
					s.set(t, 1, col, first)
				}
			}, a, b)
			if len(rev.Accepted) != 2 || len(rev.Problems) != 0 {
				t.Fatalf("accepted %+v, problems %+v", rev.Accepted, rev.Problems)
			}
			for _, got := range rev.Accepted {
				if got.Proposed != proposed[got.Path] {
					t.Errorf("proposed %+v, want what the plan proposed for this file, %+v", got.Proposed, proposed[got.Path])
				}
				if got.Edited() != moved.want {
					t.Errorf("edited %+v, want %+v (New %+v, proposed %+v)", got.Edited(), moved.want, got.New, got.Proposed)
				}
				// Another row's genre is not one this row's release offered.
				if got.GenreNotOffered() != moved.want.Genre {
					t.Errorf("genre not offered = %v for %q", got.GenreNotOffered(), got.New.Genre)
				}
			}
			entries := rev.Entries()
			if len(entries) != 2 || entries[0].Path != rev.Accepted[0].Path || entries[1].New != rev.Accepted[1].New {
				t.Errorf("Entries() = %+v", entries)
			}
		})
	}
}

// A genre that is neither the proposal nor one of the other styles is
// allowed, and remarked on.
func TestReviewRemarksOnAGenreThatWasNotOffered(t *testing.T) {
	e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno"})
	e.OtherStyles = []string{"Acid", "Hard Techno"}
	for genre, notOffered := range map[string]bool{"Techno": false, "Acid": false, "Hard Techno": false, "Minimal": true, "acid": true} {
		got := oneAccepted(t, reviewed(t, func(s *sheet) {
			accept(t, s, 0)
			s.set(t, 0, colNewGenre, genre)
		}, e))
		if got.GenreNotOffered() != notOffered || got.Edited().Genre != (genre != e.New.Genre) {
			t.Errorf("%q: not offered %v, edited %+v", genre, got.GenreNotOffered(), got.Edited())
		}
	}
	// Blanking the genre is an edit and nothing more.
	e.New.Year = "2001"
	got := oneAccepted(t, reviewed(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewGenre, "")
	}, e))
	if got.GenreNotOffered() || !got.Edited().Genre {
		t.Errorf("a blanked genre: not offered %v, edited %+v", got.GenreNotOffered(), got.Edited())
	}
}

// A proposed value that a spreadsheet took for a number or a date and saved
// in its own form is not what the plan proposed any more, and says so.
func TestReviewMarksAValueTheSpreadsheetReformatted(t *testing.T) {
	for proposed, saved := range map[string]string{"007": "7", "1E3": "1.00E+03", "3/4": "03-Apr"} {
		e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno", Label: proposed})
		got := oneAccepted(t, reviewed(t, func(s *sheet) {
			accept(t, s, 0)
			if s.get(t, 0, colNewLabel) != proposed {
				t.Fatalf("the label cell is %q", s.get(t, 0, colNewLabel))
			}
			s.set(t, 0, colNewLabel, saved)
		}, e))
		if got.New.Label != saved || got.Proposed.Label != proposed || got.Edited() != (FieldSet{Label: true}) {
			t.Errorf("label %q saved as %q: New %q, proposed %q, edited %+v", proposed, saved, got.New.Label, got.Proposed.Label, got.Edited())
		}
	}
}

// A new_ cell that is not the proposal is taken as it stands: what looks like
// a guarded formula, typed by a person, is not quietly made into the formula.
func TestReviewTakesATypedCellExactly(t *testing.T) {
	typed := formulaGuard + "=1+1"
	e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno"})
	got := oneAccepted(t, reviewed(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewGenre, " "+typed+" ")
	}, e))
	if got.New.Genre != typed || !got.Edited().Genre || !got.GenreNotOffered() {
		t.Errorf("genre %q, want %q exactly, marked as edited and not offered", got.New.Genre, typed)
	}
}

func TestReviewDuplicatesAreToldByTheFoldedPath(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	for name, respell := range map[string]func(string) string{
		"other case": func(p string) string {
			return filepath.Join(filepath.Dir(p), strings.ToUpper(filepath.Base(p)))
		},
		"not plain": func(p string) string {
			return filepath.Dir(p) + string(filepath.Separator) + "." + string(filepath.Separator) + filepath.Base(p)
		},
	} {
		t.Run(name, func(t *testing.T) {
			rev := reviewed(t, func(s *sheet) {
				s.rows = append(s.rows, slices.Clone(s.rows[0]))
				respelled := respell(s.get(t, 1, colPath))
				if respelled == s.get(t, 1, colPath) {
					t.Fatal("the path is spelled as before")
				}
				s.set(t, 1, colPath, respelled)
				recheck(t, s, 1)
				accept(t, s, 0)
				accept(t, s, 1)
			}, e)
			if len(rev.Accepted) != 1 || len(rev.Problems) != 1 || rev.Problems[0].Reason != ProblemDuplicate || rev.Problems[0].Row != 3 {
				t.Errorf("accepted %+v, problems %+v; want the second spelling of the file a duplicate", rev.Accepted, rev.Problems)
			}
		})
	}
}

func TestReadReviewNamesTheColumnsThatAreMissing(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	for _, missing := range [][]string{{colDecision}, {colPath, colFileMtime}, {colCheck}, {colNewGenre}, {colProposedGenre}, {colOtherStyles}, {colCurrentYear}, reviewRequired} {
		path := writeReviewOf(t, e)
		s := openSheet(t, path)
		for _, col := range missing {
			removeColumn(t, s, col)
		}
		s.save(t, path)
		rev, err := ReadReview(path, AllFields())
		if !errors.Is(err, ErrReviewColumns) || rev != nil {
			t.Fatalf("without %v: review %+v, err %v; want %v", missing, rev, err, ErrReviewColumns)
		}
		// The names come last in the error, after a colon.
		text := err.Error()
		named := strings.Split(text[strings.LastIndex(text, ": ")+2:], ", ")
		slices.Sort(named)
		want := slices.Sorted(slices.Values(missing))
		if !slices.Equal(named, want) {
			t.Errorf("without %v the error names %v", missing, named)
		}
	}
}

func TestReadReviewMustBeToldTheFields(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	path := writeReviewOf(t, e)
	s := openSheet(t, path)
	accept(t, s, 0)
	s.save(t, path)
	if rev, err := ReadReview(path, FieldSet{}); !errors.Is(err, ErrReviewNoFields) || rev != nil {
		t.Errorf("with no fields: review %+v, err %v; want %v", rev, err, ErrReviewNoFields)
	}
}

func TestReadReviewRefusesAFileTooLargeToBeOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), reviewName)
	writeRaw(t, path, []byte(strings.Join(reviewHeader, ",")+"\n"))
	if err := os.Truncate(path, maxReviewBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReview(path, AllFields()); errors.Is(err, ErrReviewTooLarge) {
		t.Errorf("a file of exactly the largest size: %v", err)
	}
	if err := os.Truncate(path, maxReviewBytes+1); err != nil {
		t.Fatal(err)
	}
	if rev, err := ReadReview(path, AllFields()); !errors.Is(err, ErrReviewTooLarge) || rev != nil {
		t.Errorf("review %+v, err %v; want %v", rev, err, ErrReviewTooLarge)
	}
}

// ProposalProblem is the rules of a row's new values, for the caller to ask
// again with the library as it is now.
func TestProposalProblemAgainstTheValuesAsTheyAreNow(t *testing.T) {
	generic := Fields{Genre: GenericGenres[0]}
	proposed := Fields{Genre: "Techno", Year: "2001"}
	for name, tc := range map[string]struct {
		proposed, current, file Fields
		fields                  FieldSet
		want                    string
	}{
		"nothing in the way":              {proposed, generic, generic, AllFields(), ""},
		"nothing at all there":            {proposed, Fields{}, Fields{}, AllFields(), ""},
		"a genre given in rekordbox":      {proposed, Fields{Genre: "Deep Tech"}, generic, AllFields(), ProblemWriteRule},
		"a year given in rekordbox":       {proposed, Fields{Year: "1999"}, generic, AllFields(), ProblemWriteRule},
		"a label given, none proposed":    {proposed, Fields{Label: "Kept"}, generic, AllFields(), ""},
		"a genre in the file alone":       {proposed, generic, Fields{Genre: "Deep Tech"}, AllFields(), ProblemWriteRule},
		"a field not worked on":           {proposed, generic, generic, FieldSet{Genre: true}, ProblemFieldNotChosen},
		"no fields":                       {proposed, generic, generic, FieldSet{}, ProblemFieldNotChosen},
		"nothing proposed":                {Fields{}, generic, generic, AllFields(), ProblemNothingProposed},
		"a generic genre":                 {generic, Fields{}, Fields{}, AllFields(), ProblemGenericGenre},
		"a value that cannot be written":  {Fields{Year: "20011"}, generic, generic, AllFields(), ReasonInvalidValue},
		"a kept value, also not writable": {Fields{Year: "20011"}, Fields{Year: "1999"}, generic, AllFields(), ProblemWriteRule},
	} {
		got := ProposalProblem(tc.proposed, tc.current, tc.file, tc.fields)
		if got != tc.want && !strings.HasPrefix(got, tc.want+": ") || tc.want == "" && got != "" {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestMixedAlphabets(t *testing.T) {
	for s, want := range map[string]bool{
		"Dance": false, "D\u0430nce": true, "\u0394ance": true,
		"Гост Zvuk":   false, // a Cyrillic word and a Latin one
		"Drum & Bass": false, "": false, "2001": false,
	} {
		if got := mixedAlphabets(s); got != want {
			t.Errorf("mixedAlphabets(%q) = %v", s, got)
		}
	}
}

func TestReviewWritesNoCellASpreadsheetWouldRun(t *testing.T) {
	for _, c := range formulaStarts {
		if c == '\t' || c == '\r' {
			continue // not in a tag once it is read, nor at the start of a path
		}
		danger := string(c) + "cmd|' /C calc'!A0"
		e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: danger})
		e.Artist, e.Title, e.Matched, e.Source, e.Note = danger, danger, danger, danger, danger
		e.OtherStyles = []string{danger}
		e.Old.Label, e.Old.Year, e.File.Label, e.Planned.Artist, e.Planned.Title = danger, danger, danger, danger, danger

		path := writeReviewOf(t, e)
		s := openSheet(t, path)
		for _, cell := range s.rows[0] {
			if cell != "" && strings.ContainsRune(formulaStarts, rune(cell[0])) {
				t.Errorf("the cell %q starts as a formula does", cell)
			}
		}
		if n := strings.Count(strings.Join(s.rows[0], "\n"), danger); n < 13 {
			t.Errorf("the value is in %d cells; the test expects it in at least 13", n)
		}
		accept(t, s, 0)
		s.save(t, path)
		got := oneAccepted(t, mustReadReview(t, path, AllFields()))
		if got.New != e.New || got.Old != e.Old || got.File != e.File || !got.Planned.same(e.Planned) ||
			got.Artist != danger || got.Title != danger || got.Matched != danger || got.Source != danger || got.Note != danger ||
			!slices.Equal(got.OtherStyles, e.OtherStyles) {
			t.Errorf("read back %+v, want %+v", got, e)
		}
		if got.Proposed != e.New || got.Edited() != (FieldSet{}) {
			t.Errorf("a guarded proposal left alone reads as edited: New %+v, proposed %+v", got.New, got.Proposed)
		}
	}
}

func TestWriteReviewWritesOnlyMediumEntries(t *testing.T) {
	medium := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: "Techno", Year: "2001"})
	medium.Old.Label = "From The Library"
	medium.Note, medium.OtherStyles = "a note", []string{"Acid", "Hard Techno"}
	strong := mediumFor(t, Fields{}, Fields{Genre: "House"})
	strong.Band = BandStrong
	weak := mediumFor(t, Fields{}, Fields{Genre: "House"})
	weak.Band = BandWeak

	music := filepath.Dir(medium.Path)
	path := filepath.Join(t.TempDir(), reviewName)
	n, left, err := WriteReview(path, &Plan{Entries: []Entry{strong, medium, weak}}, music)
	if err != nil || n != 1 || len(left) != 0 {
		t.Fatalf("wrote %d, left %+v, err %v", n, left, err)
	}
	if !bytes.HasPrefix(mustRead(t, path), []byte(utf8BOM)) {
		t.Error("the file has no byte-order mark, and Excel would not read it as UTF-8")
	}
	s := openSheet(t, path)
	if !slices.Equal(s.header, reviewHeader) || len(s.rows) != 1 {
		t.Fatalf("header %v, %d rows; want the header and the one medium entry", s.header, len(s.rows))
	}
	for col, want := range map[string]string{
		colDecision:      "",
		colTrack:         filepath.Base(medium.Path), // from the music folder down
		colArtist:        medium.Artist,
		colTitle:         medium.Title,
		colMatched:       medium.Matched,
		colBand:          BandMedium.String(),
		colSource:        medium.Source,
		colCurrentGenre:  medium.Old.Genre,
		colNewGenre:      medium.New.Genre,
		colOtherStyles:   strings.Join(medium.OtherStyles, alsoSeparator),
		colCurrentLabel:  medium.Old.Label, // the library's, apart from the file's
		colFileLabel:     medium.File.Label,
		colNewLabel:      "",
		colCurrentYear:   "",
		colNewYear:       medium.New.Year,
		colNote:          medium.Note,
		colPath:          medium.Path,
		colProposedGenre: medium.New.Genre,
		colProposedLabel: "",
		colProposedYear:  medium.New.Year,
		colFileGenre:     medium.File.Genre,
		colFileYear:      "",
		colFileArtist:    medium.Planned.Artist,
		colFileTitle:     medium.Planned.Title,
		colFileSize:      strconv.FormatInt(medium.Planned.Size, 10),
		colFileMtime:     mtimeCell(medium.Planned.ModTime),
	} {
		if got := s.get(t, 0, col); got != want {
			t.Errorf("%s = %q, want %q", col, got, want)
		}
	}
	if !strings.Contains(s.get(t, 0, colScore), "0.75") {
		t.Errorf("score %q", s.get(t, 0, colScore))
	}
	// The columns for the person come first, the ones the entry is rebuilt
	// from after them.
	if slices.Index(reviewHeader, colNote) > slices.Index(reviewHeader, colPath) || reviewHeader[0] != colDecision {
		t.Errorf("column order %v", reviewHeader)
	}
	wantOnlyFile(t, filepath.Dir(path), reviewName)
	wantOwnersAlone(t, path)
}

// wantOwnersAlone fails the test unless the file at path has the review
// file's mode, which gives nobody but the owner anything.
func wantOwnersAlone(t *testing.T, path string) {
	t.Helper()
	const others = 0o077
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != reviewFileMode || reviewFileMode&others != 0 {
		t.Errorf("mode %v; the file holds whole paths and is the owner's alone", info.Mode())
	}
}

func TestWriteReviewShowsTheWholePathOutsideTheMusicFolder(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	path := filepath.Join(t.TempDir(), reviewName)
	if _, _, err := WriteReview(path, &Plan{Entries: []Entry{e}}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := openSheet(t, path).get(t, 0, colTrack); got != e.Path {
		t.Errorf("track %q, want the whole path", got)
	}
}

func TestWriteReviewWithNoMediumEntriesWritesNoFile(t *testing.T) {
	strong := mediumFor(t, Fields{}, Fields{Genre: "House"})
	strong.Band = BandStrong
	dir := t.TempDir()
	for _, p := range []*Plan{{}, {Entries: []Entry{strong}}} {
		if n, left, err := WriteReview(filepath.Join(dir, reviewName), p, ""); n != 0 || err != nil || len(left) != 0 {
			t.Errorf("wrote %d, left %+v, err %v", n, left, err)
		}
	}
	wantOnlyFile(t, dir, "")
}

// A row that could never be accepted is not written, and is handed back with
// the reason.
func TestWriteReviewLeavesOutRowsThatCouldNeverBeAccepted(t *testing.T) {
	good := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	bad := map[string]struct {
		change func(e *Entry)
		reason string
	}{
		"a path that is not whole": {func(e *Entry) { e.Path = filepath.Base(e.Path) }, ProblemPath},
		"a path that is not plain": {func(e *Entry) {
			e.Path = filepath.Dir(e.Path) + string(filepath.Separator) + string(filepath.Separator) + filepath.Base(e.Path)
		}, ProblemPath},
		"no file state":                    {func(e *Entry) { e.Planned = FileState{} }, ReasonNoIdentity},
		"a line break in the path":         {func(e *Entry) { e.Path += "\n" }, ProblemLineBreak},
		"a carriage return in a tag":       {func(e *Entry) { e.Planned.Title = "Two\rLines" }, ProblemLineBreak},
		"a line break in the other styles": {func(e *Entry) { e.OtherStyles = []string{"Acid\r\nHouse"} }, ProblemLineBreak},
		"a line break in what is proposed": {func(e *Entry) { e.New.Label = "Two\nLines" }, ProblemLineBreak},
		"a line break in a current value":  {func(e *Entry) { e.Old.Label = "Two\nLines" }, ProblemLineBreak},
	}
	entries := []Entry{good}
	want := map[string]string{}
	for _, tc := range bad {
		e := mediumFor(t, Fields{}, Fields{Genre: "House"})
		tc.change(&e)
		entries = append(entries, e)
		want[e.Path] = tc.reason
	}
	if len(want) != len(bad) {
		t.Fatal("two cases have one path")
	}

	path := filepath.Join(t.TempDir(), reviewName)
	n, left, err := WriteReview(path, &Plan{Entries: entries}, "")
	if err != nil || n != 1 || len(left) != len(bad) {
		t.Fatalf("wrote %d, left %+v, err %v; want the one good row written and %d left", n, left, err, len(bad))
	}
	for _, l := range left {
		if reason := want[l.Path]; l.Reason != reason && !strings.HasPrefix(l.Reason, reason+": ") {
			t.Errorf("%q left for %q, want %q", l.Path, l.Reason, reason)
		}
		if l.Name != cell(l.Path) {
			t.Errorf("name %q, want the track as it is shown", l.Name)
		}
	}
	s := openSheet(t, path)
	if len(s.rows) != 1 || s.get(t, 0, colPath) != good.Path {
		t.Errorf("rows %v; want only the good one", s.rows)
	}

	// With nothing left to write there is no file.
	dir := t.TempDir()
	n, left, err = WriteReview(filepath.Join(dir, reviewName), &Plan{Entries: entries[1:]}, "")
	if err != nil || n != 0 || len(left) != len(bad) {
		t.Errorf("wrote %d, left %d, err %v", n, len(left), err)
	}
	wantOnlyFile(t, dir, "")
}

func TestWriteReviewNeverReplacesAFile(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}
	earlier := []byte("an earlier review, half filled in")

	t.Run("a file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), reviewName)
		writeRaw(t, path, earlier)
		if n, _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) || n != 0 {
			t.Fatalf("wrote %d, err %v; want %v", n, err, ErrReviewExists)
		}
		if !bytes.Equal(mustRead(t, path), earlier) {
			t.Error("the earlier file was changed")
		}
		wantOnlyFile(t, filepath.Dir(path), reviewName)
	})
	t.Run("a link that leads nowhere", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), reviewName)
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), path); err != nil {
			t.Skip(err)
		}
		if _, _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) {
			t.Fatalf("err %v; want %v", err, ErrReviewExists)
		}
	})
	t.Run("a folder", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), reviewName)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if n, _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewIsFolder) || errors.Is(err, ErrReviewExists) || n != 0 {
			t.Fatalf("wrote %d, err %v; want %v", n, err, ErrReviewIsFolder)
		}
		wantOnlyFile(t, path, "")
	})
	t.Run("a file that appears while writing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), reviewName)
		defer func(old func(string, string) error) { linkFile = old }(linkFile)
		link := linkFile
		linkFile = func(from, to string) error {
			writeRaw(t, to, earlier)
			return link(from, to)
		}
		if _, _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) {
			t.Fatalf("err %v; want %v", err, ErrReviewExists)
		}
		if !bytes.Equal(mustRead(t, path), earlier) {
			t.Error("the file that appeared was replaced")
		}
		wantOnlyFile(t, filepath.Dir(path), reviewName)
	})
	t.Run("a folder that appears while writing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), reviewName)
		defer func(old func(string, string) error) { linkFile = old }(linkFile)
		link := linkFile
		linkFile = func(from, to string) error {
			if err := os.Mkdir(to, 0o755); err != nil {
				t.Fatal(err)
			}
			return link(from, to)
		}
		if _, _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewIsFolder) {
			t.Fatalf("err %v; want %v", err, ErrReviewIsFolder)
		}
	})
}

// noLinks is the errors a volume without hard links answers a link with: what
// macOS gives, and what Linux gives.
var noLinks = []error{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.EPERM}

// A volume without hard links (exFAT) cannot link the new file into place. It
// is made there instead, and only if nothing is there: not by a rename, which
// would replace a file that appeared meanwhile.
func TestWriteReviewWithoutHardLinks(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}
	earlier := []byte("an earlier review")
	defer func(old func(string, string) error) { linkFile = old }(linkFile)

	for _, noLink := range noLinks {
		path := filepath.Join(t.TempDir(), reviewName)
		linkFile = func(from, to string) error { return &os.LinkError{Op: "link", Old: from, New: to, Err: noLink} }
		if n, _, err := WriteReview(path, plan, ""); n != 1 || err != nil {
			t.Fatalf("%v: wrote %d, err %v", noLink, n, err)
		}
		wantOnlyFile(t, filepath.Dir(path), reviewName)
		wantOwnersAlone(t, path)
		if s := openSheet(t, path); len(s.rows) != 1 || s.get(t, 0, colPath) != e.Path {
			t.Error("the file is not the review")
		}

		path = filepath.Join(t.TempDir(), reviewName)
		linkFile = func(_, to string) error {
			writeRaw(t, to, earlier)
			return noLink
		}
		if n, _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) || n != 0 {
			t.Fatalf("%v: wrote %d, err %v; want %v", noLink, n, err, ErrReviewExists)
		}
		if !bytes.Equal(mustRead(t, path), earlier) {
			t.Error("the file that appeared was replaced")
		}
		wantOnlyFile(t, filepath.Dir(path), reviewName)
	}
}

// Any other failure of the link is a failure: the file is not then written
// another way, which could replace one that appeared meanwhile.
func TestWriteReviewDoesNotWorkRoundAFailedLink(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}
	appeared := []byte("made by another program just now")
	defer func(old func(string, string) error) { linkFile = old }(linkFile)

	for _, failure := range []error{syscall.EIO, syscall.ENOSPC, syscall.EACCES} {
		dir := t.TempDir()
		linkFile = func(string, string) error { return failure }
		if n, _, err := WriteReview(filepath.Join(dir, reviewName), plan, ""); !errors.Is(err, failure) || n != 0 {
			t.Errorf("%v: wrote %d, err %v; want that error", failure, n, err)
		}
		wantOnlyFile(t, dir, "")

		path := filepath.Join(t.TempDir(), reviewName)
		linkFile = func(_, to string) error {
			writeRaw(t, to, appeared)
			return failure
		}
		if _, _, err := WriteReview(path, plan, ""); !errors.Is(err, failure) {
			t.Errorf("%v: err %v; want that error", failure, err)
		}
		if !bytes.Equal(mustRead(t, path), appeared) {
			t.Errorf("%v: the file that appeared was replaced", failure)
		}
	}
}

func TestWriteReviewThatFailsLeavesNothingBehind(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}
	if n, _, err := WriteReview(filepath.Join(t.TempDir(), "no-such-folder", reviewName), plan, ""); err == nil || n != 0 {
		t.Errorf("into a folder that is not there: wrote %d, err %v", n, err)
	}
}

// The file is in place and only the first name could not be removed: the row
// count stands, and the error is one a caller can tell from a failed write.
func TestWriteReviewSaysWhenOnlyTheFirstNameWasLeft(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}
	defer func(old func(string) error) { removeTemp = old }(removeTemp)
	removeTemp = func(string) error { return syscall.EIO }

	dir := t.TempDir()
	path := filepath.Join(dir, reviewName)
	n, _, err := WriteReview(path, plan, "")
	if n != 1 || !errors.Is(err, ErrReviewTempLeft) {
		t.Fatalf("wrote %d, err %v; want the row counted and %v", n, err, ErrReviewTempLeft)
	}
	if s := openSheet(t, path); len(s.rows) != 1 || s.get(t, 0, colPath) != e.Path {
		t.Error("the file is not the review")
	}
	files, _ := os.ReadDir(dir)
	var leftover string
	for _, f := range files {
		if f.Name() != reviewName {
			leftover = f.Name()
		}
	}
	if leftover == "" || !strings.HasSuffix(err.Error(), leftover) || strings.Contains(err.Error(), dir) {
		t.Errorf("err %q; want it to end with the name left, %q, without the folder", err, leftover)
	}

	// A write that failed says so first, and then names what was left.
	defer func(old func(string, string) error) { linkFile = old }(linkFile)
	linkFile = func(string, string) error { return syscall.EIO }
	dir = t.TempDir()
	n, _, err = WriteReview(filepath.Join(dir, reviewName), plan, "")
	if n != 0 || !errors.Is(err, syscall.EIO) || errors.Is(err, ErrReviewTempLeft) || !strings.Contains(err.Error(), msgLeftBehind) || strings.Contains(err.Error(), dir) {
		t.Errorf("wrote %d, err %v; want the failure, then %q and the name", n, err, msgLeftBehind)
	}
}
