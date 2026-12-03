package enrich

import (
	"bytes"
	"encoding/csv"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	n, err := WriteReview(path, &Plan{Entries: entries}, "")
	if err != nil {
		t.Fatal(err)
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
func oneAccepted(t *testing.T, rev *Review) Entry {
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
	if !got.Planned.same(e.Planned) || !got.Planned.known() {
		t.Errorf("state read back %+v, want %+v", got.Planned, e.Planned)
	}
	if got.Artist != e.Artist || got.Title != e.Title || got.Band != BandMedium || got.Source != e.Source ||
		got.Matched != e.Matched || got.Note != e.Note || !slices.Equal(got.OtherStyles, e.OtherStyles) || got.Score != e.Score {
		t.Errorf("what is shown read back as %+v, want %+v", got, e)
	}
	mustApply(t, got)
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
			wantRefused(t, got, ReasonChanged, e.Path, mustRead(t, e.Path))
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
	mustApply(t, got)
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
	mustApply(t, got)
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

func TestReviewRowProblems(t *testing.T) {
	generic := Fields{Genre: GenericGenres[0]}
	techno := Fields{Genre: "Techno"}
	cases := []struct {
		name   string
		file   Fields         // what the file holds
		add    Fields         // what the plan proposes
		entry  func(e *Entry) // changes to the entry before it is written
		edit   func(s *sheet) // what the person does, besides accepting
		fields FieldSet       // zero: all
		want   string
	}{
		{name: "a decision that is not known", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colDecision, "maybe") }, want: ProblemDecision},
		{name: "every proposed value blanked", file: generic, add: Fields{Genre: "Techno", Year: "2001"},
			edit: func(s *sheet) { s.set(t, 0, colNewGenre, ""); s.set(t, 0, colNewYear, "  ") }, want: ProblemNothingProposed},
		{name: "a genre over a specific one", file: techno, add: Fields{Label: "Test Label"},
			edit: func(s *sheet) { s.set(t, 0, colNewGenre, "House") }, want: ProblemWriteRule},
		{name: "a genre over a specific one of the library", file: generic, add: Fields{Label: "Test Label"},
			entry: func(e *Entry) { e.Old.Genre = "Deep Tech" },
			edit:  func(s *sheet) { s.set(t, 0, colNewGenre, "House") }, want: ProblemWriteRule},
		{name: "a label over one", file: Fields{Label: "Kept"}, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewLabel, "Other") }, want: ProblemWriteRule},
		{name: "a label over the library's", file: Fields{}, add: techno,
			entry: func(e *Entry) { e.Old.Label = "Kept In The Library" },
			edit:  func(s *sheet) { s.set(t, 0, colNewLabel, "Other") }, want: ProblemWriteRule},
		{name: "a year over one", file: Fields{Year: "1999"}, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewYear, "2001") }, want: ProblemWriteRule},
		{name: "a field the run does not work on", file: generic, add: Fields{Genre: "Techno", Label: "Test Label"},
			fields: FieldSet{Genre: true}, want: ProblemFieldNotChosen},
		{name: "a generic genre", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewGenre, strings.ToLower(GenericGenres[1])) }, want: ProblemGenericGenre},
		{name: "a year that is not one", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewYear, "20011") }, want: ReasonInvalidValue},
		{name: "a genre read as a number", file: generic, add: techno,
			edit: func(s *sheet) { s.set(t, 0, colNewGenre, "17") }, want: ReasonInvalidValue},
		{name: "an entry with no state", file: generic, add: techno,
			entry: func(e *Entry) { e.Planned = FileState{} }, want: ReasonNoIdentity},
		{name: "a path that is not whole", file: generic, add: techno,
			entry: func(e *Entry) { e.Path = filepath.Base(e.Path) }, want: ProblemPlanColumns},
		{name: "a size that is not a number", file: generic, add: techno,
			edit: func(s *sheet) {
				s.set(t, 0, colFileSize, "1E+05")
				s.set(t, 0, colCheck, reviewCheck(func(col string) string { return s.get(t, 0, col) }))
			}, want: ProblemPlanColumns},
		{name: "a time that is not one", file: generic, add: techno,
			edit: func(s *sheet) {
				s.set(t, 0, colFileMtime, "45000.5")
				s.set(t, 0, colCheck, reviewCheck(func(col string) string { return s.get(t, 0, col) }))
			}, want: ProblemPlanColumns},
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
			p := oneProblem(t, mustReadReview(t, path, tc.fields), tc.want)
			if p.Row != 2 || p.Name != e.Path {
				t.Errorf("problem at row %d named %q; want row 2 (the header is row 1) named by the track column", p.Row, p.Name)
			}
		})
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

// Every column the entry is rebuilt from is held to what was written: a cell
// a spreadsheet reformatted, or one a person changed (the current genre
// blanked, say, to get a genre written over a specific one), is a problem.
func TestReviewRefusesARowWhosePlanColumnsChanged(t *testing.T) {
	file := Fields{Genre: "Techno", Label: "Kept", Year: "1999"}
	for _, col := range append([]string{colCheck}, reviewChecked...) {
		for name, change := range map[string]func(string) string{
			"changed": func(v string) string { return v + "1" },
			"blanked": func(string) string { return "" },
		} {
			t.Run(col+" "+name, func(t *testing.T) {
				e := mediumFor(t, file, Fields{Genre: "House"})
				e.Old.Genre = GenericGenres[0] // so that every checked cell has something in it to lose
				rev := reviewed(t, func(s *sheet) {
					accept(t, s, 0)
					if s.get(t, 0, col) == "" {
						t.Fatalf("%s is empty as written; the case shows nothing", col)
					}
					s.set(t, 0, col, change(s.get(t, 0, col)))
				}, e)
				oneProblem(t, rev, ProblemPlanColumns)
			})
		}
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

func TestReadReviewNamesTheColumnsThatAreMissing(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	for _, missing := range [][]string{{colDecision}, {colPath, colFileMtime}, {colCheck}, {colNewGenre}, {colCurrentYear}, reviewRequired} {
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
		for _, col := range reviewRequired {
			if named := strings.Contains(err.Error(), col); named != slices.Contains(missing, col) {
				t.Errorf("without %v the error is %q; it must name the missing columns and no other", missing, err)
			}
		}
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

func TestReviewWritesNoCellASpreadsheetWouldRun(t *testing.T) {
	for _, c := range formulaStarts {
		if c == '\t' || c == '\r' {
			continue // not in a tag once it is read, nor at the start of a path
		}
		danger := string(c) + "cmd|' /C calc'!A0"
		e := mediumFor(t, Fields{Genre: GenericGenres[0]}, Fields{Genre: danger, Label: danger})
		e.Artist, e.Title, e.Matched, e.Source, e.Note = danger, danger, danger, danger, danger
		e.OtherStyles = []string{danger}
		e.Old.Year, e.File.Label, e.Planned.Artist, e.Planned.Title = danger, danger, danger, danger
		e.Old.Label = "" // the library's; so that the label may be proposed

		path := writeReviewOf(t, e)
		s := openSheet(t, path)
		for _, cell := range s.rows[0] {
			if cell != "" && strings.ContainsRune(formulaStarts, rune(cell[0])) {
				t.Errorf("the cell %q starts as a formula does", cell)
			}
		}
		// The band and the score are the only cells that are not the value.
		if n := strings.Count(strings.Join(s.rows[0], "\n"), danger); n < 11 {
			t.Errorf("the value is in %d cells; the test expects it in at least 11", n)
		}
		accept(t, s, 0)
		s.save(t, path)
		got := oneAccepted(t, mustReadReview(t, path, AllFields()))
		if got.New != e.New || got.Old != e.Old || got.File != e.File || !got.Planned.same(e.Planned) ||
			got.Artist != danger || got.Title != danger || got.Matched != danger || got.Source != danger || got.Note != danger ||
			!slices.Equal(got.OtherStyles, e.OtherStyles) {
			t.Errorf("read back %+v, want %+v", got, e)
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
	mustApply(t, got)
}

func isNumber(s string) bool {
	return strings.Trim(s, "0123456789.-+eE") == ""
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
	n, err := WriteReview(path, &Plan{Entries: []Entry{strong, medium, weak}}, music)
	if err != nil || n != 1 {
		t.Fatalf("wrote %d, err %v", n, err)
	}
	if !bytes.HasPrefix(mustRead(t, path), []byte(utf8BOM)) {
		t.Error("the file has no byte-order mark, and Excel would not read it as UTF-8")
	}
	s := openSheet(t, path)
	if !slices.Equal(s.header, reviewHeader) || len(s.rows) != 1 {
		t.Fatalf("header %v, %d rows; want the header and the one medium entry", s.header, len(s.rows))
	}
	for col, want := range map[string]string{
		colDecision:     "",
		colTrack:        filepath.Base(medium.Path), // from the music folder down
		colArtist:       medium.Artist,
		colTitle:        medium.Title,
		colMatched:      medium.Matched,
		colBand:         BandMedium.String(),
		colSource:       medium.Source,
		colCurrentGenre: medium.Old.Genre,
		colNewGenre:     medium.New.Genre,
		colOtherStyles:  strings.Join(medium.OtherStyles, alsoSeparator),
		colCurrentLabel: medium.Old.Label, // the library's, apart from the file's
		colFileLabel:    medium.File.Label,
		colNewLabel:     "",
		colCurrentYear:  "",
		colNewYear:      medium.New.Year,
		colNote:         medium.Note,
		colPath:         medium.Path,
		colFileGenre:    medium.File.Genre,
		colFileYear:     "",
		colFileArtist:   medium.Planned.Artist,
		colFileTitle:    medium.Planned.Title,
		colFileMtime:    mtimeCell(medium.Planned.ModTime),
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
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != reviewFileMode {
		t.Errorf("mode %v, err %v", info.Mode(), err)
	}
}

func TestWriteReviewShowsTheWholePathOutsideTheMusicFolder(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	path := filepath.Join(t.TempDir(), reviewName)
	if _, err := WriteReview(path, &Plan{Entries: []Entry{e}}, t.TempDir()); err != nil {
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
		if n, err := WriteReview(filepath.Join(dir, reviewName), p, ""); n != 0 || err != nil {
			t.Errorf("wrote %d, err %v", n, err)
		}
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
		if n, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) || n != 0 {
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
		if _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) {
			t.Fatalf("err %v; want %v", err, ErrReviewExists)
		}
	})
	t.Run("a file that appears while writing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), reviewName)
		defer func(old func(string, string) error) { linkFile = old }(linkFile)
		link := linkFile
		linkFile = func(from, to string) error {
			writeRaw(t, to, earlier)
			return link(from, to)
		}
		if _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) {
			t.Fatalf("err %v; want %v", err, ErrReviewExists)
		}
		if !bytes.Equal(mustRead(t, path), earlier) {
			t.Error("the file that appeared was replaced")
		}
		wantOnlyFile(t, filepath.Dir(path), reviewName)
	})
}

// A volume without hard links (exFAT) cannot link the new file into place; it
// is renamed there, after one more look that nothing is in the way.
func TestWriteReviewWithoutHardLinks(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}
	earlier := []byte("an earlier review")
	defer func(old func(string, string) error) { linkFile = old }(linkFile)

	path := filepath.Join(t.TempDir(), reviewName)
	linkFile = func(string, string) error { return syscall.ENOTSUP }
	if n, err := WriteReview(path, plan, ""); n != 1 || err != nil {
		t.Fatalf("wrote %d, err %v", n, err)
	}
	wantOnlyFile(t, filepath.Dir(path), reviewName)
	if len(openSheet(t, path).rows) != 1 {
		t.Error("the file is not the review")
	}

	path = filepath.Join(t.TempDir(), reviewName)
	linkFile = func(_, to string) error {
		writeRaw(t, to, earlier)
		return syscall.ENOTSUP
	}
	if _, err := WriteReview(path, plan, ""); !errors.Is(err, ErrReviewExists) {
		t.Fatalf("err %v; want %v", err, ErrReviewExists)
	}
	if !bytes.Equal(mustRead(t, path), earlier) {
		t.Error("the file that appeared was replaced")
	}
	wantOnlyFile(t, filepath.Dir(path), reviewName)
}

func TestWriteReviewThatFailsLeavesNothingBehind(t *testing.T) {
	e := mediumFor(t, Fields{}, Fields{Genre: "Techno"})
	plan := &Plan{Entries: []Entry{e}}

	if n, err := WriteReview(filepath.Join(t.TempDir(), "no-such-folder", reviewName), plan, ""); err == nil || n != 0 {
		t.Errorf("into a folder that is not there: wrote %d, err %v", n, err)
	}

	dir := t.TempDir()
	defer func(old func(string, string) error) { linkFile = old }(linkFile)
	linkFile = func(string, string) error { return syscall.ENOTSUP }
	// No hard links, and then the rename fails too.
	path := filepath.Join(dir, reviewName)
	defer func(old func(string, string) error) { renameFile = old }(renameFile)
	renameFile = func(string, string) error { return syscall.EIO }
	if n, err := WriteReview(path, plan, ""); err == nil || n != 0 {
		t.Errorf("wrote %d, err %v; want the rename's error", n, err)
	}
	wantOnlyFile(t, dir, "")
}
