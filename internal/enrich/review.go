package enrich

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The review file is a CSV of the medium matches of a plan, one row for each,
// for the owner to go through in a spreadsheet: WriteReview makes it, the
// owner marks the rows to use (and may change or blank a proposed value), and
// ReadReview turns the marked rows back into entries Apply can take.
//
// A row carries the whole entry, not only its path, so that reading it needs
// neither the library nor another lookup, and so that Apply can hold the file
// to the state it was planned in exactly as it does for a fresh plan.

// The decision column's values. Case and the spaces around a value do not
// matter. An empty cell is a row not decided yet, which is left alone like a
// skipped one. Any value that is not one of acceptValues or skipValues is a
// problem of its row (ProblemDecision), never a guess.
const (
	DecisionAccept = "accept"
	DecisionSkip   = "skip"
)

// acceptValues and skipValues are every way to say each decision.
var (
	acceptValues = []string{DecisionAccept, "yes", "y", "x"}
	skipValues   = []string{DecisionSkip, "no", "n"}
)

// The columns of the review file, by the name in its header row. Columns are
// found by name, so their order in a file that comes back does not matter.
//
// Three kinds:
//
//   - for the person to fill in: the decision, and the three new_ values,
//     which may be changed or blanked (a blank one is not written);
//   - for the person to read, and not read back for anything that matters
//     (track to note): they may be removed. They are written through cell;
//   - what the entry is rebuilt from: the three current_ values (Entry.Old)
//     and the plan_ columns, which come last. They are held to plan_check and
//     must come back exactly as written.
const (
	colDecision = "decision"
	// colTrack is the file from the music folder down, as the summary's skip
	// lines name it, or its whole path when it is not under that folder.
	colTrack   = "track"
	colArtist  = "artist"
	colTitle   = "title"
	colMatched = "matched_artist"
	colBand    = "band"
	colScore   = "score"
	colSource  = "source"
	// The current_ columns are Entry.Old: the value each field counts as
	// having, the file's or, when the file has none, the rekordbox library's.
	// What the file itself holds is in the plan_file_ columns, so the two
	// stay apart. The write rules are checked against these.
	colCurrentGenre = "current_genre"
	colNewGenre     = "new_genre"
	// colOtherStyles is Entry.OtherStyles joined by alsoSeparator: what
	// new_genre may be changed to.
	colOtherStyles  = "other_styles"
	colCurrentLabel = "current_label"
	colNewLabel     = "new_label"
	colCurrentYear  = "current_year"
	colNewYear      = "new_year"
	colNote         = "note"
	// The plan_ columns: Entry.Path (the whole path), Entry.File and
	// Entry.Planned, and the check over them.
	colPath       = "plan_path"
	colFileGenre  = "plan_file_genre"
	colFileLabel  = "plan_file_label"
	colFileYear   = "plan_file_year"
	colFileArtist = "plan_file_artist"
	colFileTitle  = "plan_file_title"
	colFileSize   = "plan_file_size"  // bytes
	colFileMtime  = "plan_file_mtime" // see mtimeCell
	colCheck      = "plan_check"      // see reviewCheck
)

// reviewHeader is the header row as WriteReview writes it: the columns for
// the person first, the ones the entry is rebuilt from after them.
var reviewHeader = []string{
	colDecision, colTrack, colArtist, colTitle, colMatched, colBand, colScore, colSource,
	colCurrentGenre, colNewGenre, colOtherStyles, colCurrentLabel, colNewLabel, colCurrentYear, colNewYear, colNote,
	colPath, colFileGenre, colFileLabel, colFileYear, colFileArtist, colFileTitle, colFileSize, colFileMtime, colCheck,
}

// reviewChecked is the columns plan_check is made over, in the order it takes
// them: everything an entry is rebuilt from that the person is not to change.
var reviewChecked = []string{
	colPath, colCurrentGenre, colCurrentLabel, colCurrentYear,
	colFileGenre, colFileLabel, colFileYear, colFileArtist, colFileTitle, colFileSize, colFileMtime,
}

// reviewRequired is the columns a file must have to be read at all.
var reviewRequired = append([]string{colDecision, colNewGenre, colNewLabel, colNewYear, colCheck}, reviewChecked...)

// reviewDelimiters is the separators a review file may come back with. Excel
// and Numbers save "CSV" with semicolons where the comma is the decimal mark.
// The one that splits the header row into the most cells is taken.
var reviewDelimiters = []rune{',', ';', '\t'}

const (
	// utf8BOM starts the file as written: without it Excel reads a CSV in the
	// system's old code page and every non-ASCII name comes out wrong. It is
	// dropped on reading when it is there.
	utf8BOM = "\uFEFF"

	// A cell that starts with one of formulaStarts is taken for a formula by
	// spreadsheet programs, and a tag or a release title from a database could
	// be written to run one. Such a value is written with formulaGuard before
	// it, which makes it text, and read back without (guarded, unguarded).
	formulaStarts = "=+-@\t\r"
	formulaGuard  = "'"

	// mtimePrefix starts a modification time (mtimeCell) and checkPrefix a
	// check (reviewCheck). With a word in front, neither can be taken for a
	// number or a date and reformatted by a spreadsheet.
	mtimePrefix = "unix:"
	checkPrefix = "sha256:"
	// checkHexLen is how much of the SHA-256 the check keeps, in hex digits.
	// It tells a changed row from an unchanged one; it is not a signature.
	checkHexLen = 16

	// reviewFileMode is the mode of a review file. reviewTempPattern, after the
	// file's name, names the file it is first written to.
	reviewFileMode    = 0o644
	reviewTempPattern = ".*.tmp"
)

// Errors about the review file as a whole.
var (
	// ErrReviewExists: WriteReview found something at the path already. It
	// never replaces a file: an earlier review may be half filled in.
	ErrReviewExists = errors.New("the review file exists already")
	// ErrReviewEmpty: ReadReview found no header row.
	ErrReviewEmpty = errors.New("the review file is empty")
	// ErrReviewColumns: the header row lacks a column that is needed, or has
	// one twice. The error names them.
	ErrReviewColumns = errors.New("the review file's header is not usable")
)

// Problems of one accepted row, each a reason it is not applied. Those marked
// "detail" are followed by a colon and more. Two reasons of Apply are used
// too: ReasonInvalidValue for a value that is not fit to write (a year of five
// digits, a genre that reads as a number), with its detail, and
// ReasonNoIdentity for a row that never had a file state.
const (
	// ProblemDecision: the decision is not a known value. Detail: the value.
	ProblemDecision = "the decision is not one that is known"
	// ProblemDuplicate: a row further up, accepted or not, is for the same file.
	ProblemDuplicate = "a row above is for the same file"
	// ProblemPlanColumns: a current_ or plan_ cell is not what WriteReview
	// wrote: changed, reformatted by the spreadsheet, or gone. Detail, when it
	// is known: which.
	ProblemPlanColumns = "the current_ and plan_ columns are not as they were written"
	// ProblemNothingProposed: accepted, and every new_ value is blank.
	ProblemNothingProposed = "accepted with no value to write"
	// ProblemWriteRule: a value is proposed for a field that has one to keep: a
	// genre that is not generic, any label, any year. Detail: the field and
	// its current value.
	ProblemWriteRule = "the field has a value that is kept"
	// ProblemFieldNotChosen: a value is proposed for a field the run does not
	// work on (--fields). Detail: the field.
	ProblemFieldNotChosen = "the field is not one this run works on"
	// ProblemGenericGenre: the proposed genre is itself one of GenericGenres.
	ProblemGenericGenre = "the proposed genre is a generic one"
)

// RowProblem is a row of the review file that was marked and cannot be used.
type RowProblem struct {
	// Row is the row's number as a spreadsheet shows it: the header is row 1.
	Row int
	// Name is the row's track column, or its path when that is empty.
	Name   string
	Reason string
}

// Review is what a review file says.
type Review struct {
	// Accepted is the rows marked to apply, in the file's order, as entries
	// for Apply: Path, Old, File and Planned as the plan had them, New as the
	// row now proposes, Band always BandMedium.
	Accepted []Entry
	Problems []RowProblem
	// Rows counts the rows read, empty ones aside, and Skipped those among
	// them left undecided or marked to skip. Rows is the sum of Accepted,
	// Problems and Skipped.
	Rows    int
	Skipped int
}

// linkFile and renameFile put the written file in place. They are variables so
// that a test can stand in for a volume without hard links, and for a file
// that appears at the last moment.
var (
	linkFile   = os.Link
	renameFile = os.Rename
)

// WriteReview writes the medium entries of p to a new review file at path and
// returns how many rows it wrote. Strong entries are not written: they need no
// review. With no medium entry it writes no file and returns 0.
//
// musicDir is the music folder; the track column shows each file from there
// down. It may be empty, and then the whole path is shown.
//
// The file is written whole under another name in the same folder and only
// then put at path, so a write that fails leaves nothing there. It never
// replaces what is at path, a link that leads nowhere included: that is
// ErrReviewExists. Every cell is written through guarded.
func WriteReview(path string, p *Plan, musicDir string) (int, error) {
	var buf bytes.Buffer
	buf.WriteString(utf8BOM)
	w := csv.NewWriter(&buf)
	if err := w.Write(reviewHeader); err != nil {
		return 0, err
	}
	rows := 0
	for _, e := range p.Entries {
		if e.Band != BandMedium {
			continue
		}
		if err := w.Write(reviewRow(e, musicDir)); err != nil {
			return 0, err
		}
		rows++
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return 0, err
	}
	if rows == 0 {
		return 0, nil
	}
	if err := writeNewFile(path, buf.Bytes()); err != nil {
		return 0, err
	}
	return rows, nil
}

// reviewRow is e as a row under reviewHeader.
func reviewRow(e Entry, musicDir string) []string {
	cells := map[string]string{
		colTrack:        cell(firstNonEmpty(relativeTo(e.Path, musicDir), e.Path)),
		colArtist:       cell(e.Artist),
		colTitle:        cell(e.Title),
		colMatched:      cell(e.Matched),
		colBand:         e.Band.String(),
		colScore:        fmt.Sprintf("%.2f", e.Score),
		colSource:       cell(e.Source),
		colCurrentGenre: e.Old.Genre,
		colNewGenre:     e.New.Genre,
		colOtherStyles:  cell(strings.Join(e.OtherStyles, alsoSeparator)),
		colCurrentLabel: e.Old.Label,
		colNewLabel:     e.New.Label,
		colCurrentYear:  e.Old.Year,
		colNewYear:      e.New.Year,
		colNote:         cell(e.Note),
		colPath:         e.Path,
		colFileGenre:    e.File.Genre,
		colFileLabel:    e.File.Label,
		colFileYear:     e.File.Year,
		colFileArtist:   e.Planned.Artist,
		colFileTitle:    e.Planned.Title,
		colFileSize:     strconv.FormatInt(e.Planned.Size, 10),
		colFileMtime:    mtimeCell(e.Planned.ModTime),
	}
	cells[colCheck] = reviewCheck(func(col string) string { return cells[col] })
	row := make([]string, len(reviewHeader))
	for i, col := range reviewHeader {
		row[i] = guarded(cells[col])
	}
	return row
}

// reviewCheck is the check over a row's reviewChecked values, which get gives
// by column: part of their SHA-256, each value preceded by its length so that
// no two rows of different cells read the same. ReadReview refuses a row whose
// check is not that of its cells. This is what keeps the file from being a way
// round the write rules: blanking current_genre to have a genre written over a
// specific one, or pointing plan_path at another file, changes the check. It
// also catches a cell the spreadsheet rewrote (007 saved as 7). It guards
// against accident and the careless edit, not against someone who works the
// check out again; that person owns the files.
func reviewCheck(get func(col string) string) string {
	h := sha256.New()
	for _, col := range reviewChecked {
		v := get(col)
		fmt.Fprintf(h, "%d:%s", len(v), v)
	}
	return checkPrefix + hex.EncodeToString(h.Sum(nil))[:checkHexLen]
}

// guarded is v as it is written to a cell. A value that starts with one of
// formulaStarts gets formulaGuard before it, and so does one that starts with
// formulaGuards followed by one of them, so that unguarded can tell the two
// apart and gives back exactly v for any v.
func guarded(v string) string {
	if startsAsFormula(v) {
		return formulaGuard + v
	}
	return v
}

// unguarded is the value of a cell: the cell without the formulaGuard that
// guarded put there. A cell that starts with formulaGuard and is not a guarded
// formula ('90s House) is left as it is.
func unguarded(c string) string {
	if strings.HasPrefix(c, formulaGuard) && startsAsFormula(c) {
		return c[len(formulaGuard):]
	}
	return c
}

// startsAsFormula reports whether s, any formulaGuards at its start aside,
// starts with one of formulaStarts.
func startsAsFormula(s string) bool {
	s = strings.TrimLeft(s, formulaGuard)
	return s != "" && strings.IndexByte(formulaStarts, s[0]) >= 0
}

// mtimeCell is a modification time as the file holds it: mtimePrefix, the
// seconds since 1970 and, after a point, the nanoseconds in nine digits
// (unix:1700000000.123456789). It names an instant, so the zone it is written
// or read in does not matter, and nothing of the time is rounded.
func mtimeCell(t time.Time) string {
	return fmt.Sprintf("%s%d.%09d", mtimePrefix, t.Unix(), t.Nanosecond())
}

// parseMtime reads what mtimeCell wrote, and nothing else: a cell that is not
// exactly the form written is not a time.
func parseMtime(s string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(s, mtimePrefix)
	if !ok {
		return time.Time{}, false
	}
	sec, nsec, ok := strings.Cut(rest, ".")
	if !ok {
		return time.Time{}, false
	}
	secs, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	nanos, err := strconv.ParseInt(nsec, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	t := time.Unix(secs, nanos)
	return t, mtimeCell(t) == s
}

// parseSize reads a file size as it is written: digits, with no sign and no
// leading zero.
func parseSize(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 0 && strconv.FormatInt(n, 10) == s
}

// writeNewFile writes data to a new file at path, which must not exist. The
// data goes to a file of another name in the same folder first, synced and
// closed with every error checked. That file is then put at path by a hard
// link, which fails when something is there, so nothing is ever replaced, not
// even a file made between the first look and the last step. On a volume that
// has no hard links (exFAT) it is renamed there after one more look, as dj
// rename does. The other name is removed on every way out.
func writeNewFile(path string, data []byte) (err error) {
	if err := mustNotExist(path); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+reviewTempPattern)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			tmp.Close()
		}
		if rmErr := os.Remove(tmp.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) && err == nil {
			err = rmErr
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(reviewFileMode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return err
	}

	switch err := linkFile(tmp.Name(), path); {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%w: %s", ErrReviewExists, path)
	}
	if err := mustNotExist(path); err != nil {
		return err
	}
	return renameFile(tmp.Name(), path)
}

// mustNotExist is ErrReviewExists when anything is at path, a link that leads
// nowhere included.
func mustNotExist(path string) error {
	switch _, err := os.Lstat(path); {
	case err == nil:
		return fmt.Errorf("%w: %s", ErrReviewExists, path)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// ReadReview reads the review file at path and returns its accepted rows as
// entries for Apply, and the rows that were marked and cannot be used.
//
// fields is the fields the run works on: a value proposed for another field
// is a problem of its row. The zero FieldSet stands for all three, as in
// Summary.
//
// The file may have been through a spreadsheet: a byte-order mark, either
// line ending, commas, semicolons or tabs, columns in any order, columns
// added, optional columns removed, header names in any case and empty rows
// are all taken. A file with no header row is ErrReviewEmpty, and one whose
// header lacks a needed column or has one twice is ErrReviewColumns; neither
// returns a Review.
//
// A row with an empty decision, or one of skipValues, is counted in Skipped
// and not looked at further. A row with one of acceptValues is accepted only
// when all of this holds, and is otherwise a RowProblem:
//
//   - no row above it, whatever its decision, is for the same path
//     (ProblemDuplicate);
//   - its current_ and plan_ cells are exactly what WriteReview wrote
//     (reviewCheck), its path is a whole one, and its size and time read as
//     written (ProblemPlanColumns); and it has a file state (ReasonNoIdentity);
//   - at least one new_ value is not blank (ProblemNothingProposed). The new_
//     values are taken as the row has them, trimmed, so a changed value is
//     what is written and a blanked one is not written;
//   - the write rules hold for each new_ value, by the row's current_ value,
//     which is Entry.Old as planned and so the library's where the file has
//     none: a genre only over an empty or generic one, a label or a year only
//     over none (ProblemWriteRule); only fields the run works on
//     (ProblemFieldNotChosen); no generic genre (ProblemGenericGenre);
//   - each value is one Apply would write (checkValues, ReasonInvalidValue).
//
// Nothing here opens a music file or the library. That the file is still the
// one planned is for Apply to find, from the File and Planned read back.
func ReadReview(path string, fields FieldSet) (*Review, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte(utf8BOM))
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, ErrReviewEmpty
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delimiterOf(data)
	r.FieldsPerRecord = -1 // a row may be short or long; cells are found by column
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("the review file cannot be read: %w", err)
	}
	if len(records) == 0 {
		return nil, ErrReviewEmpty
	}
	cols, err := reviewColumns(records[0])
	if err != nil {
		return nil, err
	}
	if fields == (FieldSet{}) {
		fields = AllFields()
	}

	rev := &Review{}
	seen := map[string]bool{}
	for i, rec := range records[1:] {
		if isBlank(rec) {
			continue
		}
		rev.Rows++
		get := func(col string) string {
			if at, ok := cols[col]; ok && at < len(rec) {
				return unguarded(rec[at])
			}
			return ""
		}
		path := get(colPath)
		problem := func(reason string) {
			rev.Problems = append(rev.Problems, RowProblem{
				Row: i + 2, Name: firstNonEmpty(get(colTrack), path), Reason: reason, // the header is row 1
			})
		}
		duplicate := seen[path]
		if path != "" {
			seen[path] = true
		}
		switch decision := strings.ToLower(strings.TrimSpace(get(colDecision))); {
		case decision == "" || slices.Contains(skipValues, decision):
			rev.Skipped++
			continue
		case !slices.Contains(acceptValues, decision):
			problem(fmt.Sprintf("%s: %q", ProblemDecision, get(colDecision)))
			continue
		}
		if duplicate {
			problem(ProblemDuplicate)
			continue
		}
		e, err := reviewEntry(get, fields)
		if err != nil {
			problem(err.Error())
			continue
		}
		rev.Accepted = append(rev.Accepted, e)
	}
	return rev, nil
}

// delimiterOf is the one of reviewDelimiters that splits the first row of data
// into the most cells; the first of them when none does better.
func delimiterOf(data []byte) rune {
	best, most := reviewDelimiters[0], 0
	for _, d := range reviewDelimiters {
		r := csv.NewReader(bytes.NewReader(data))
		r.Comma = d
		r.FieldsPerRecord = -1
		if header, err := r.Read(); err == nil && len(header) > most {
			best, most = d, len(header)
		}
	}
	return best
}

// reviewColumns is where each known column is in the header row. Names are
// compared trimmed and in lower case; columns it does not know are ignored.
func reviewColumns(header []string) (map[string]int, error) {
	cols := map[string]int{}
	var twice []string
	for i, name := range header {
		name = strings.ToLower(strings.TrimSpace(name))
		if !slices.Contains(reviewHeader, name) {
			continue
		}
		if _, ok := cols[name]; ok {
			twice = append(twice, name)
		}
		cols[name] = i
	}
	if len(twice) > 0 {
		return nil, fmt.Errorf("%w: it has these columns more than once: %s", ErrReviewColumns, strings.Join(twice, ", "))
	}
	var missing []string
	for _, name := range reviewRequired {
		if _, ok := cols[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: it lacks these columns: %s", ErrReviewColumns, strings.Join(missing, ", "))
	}
	return cols, nil
}

func isBlank(rec []string) bool {
	for _, c := range rec {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

// reviewEntry is the entry of an accepted row, whose cells get gives by
// column, or the row's problem as an error (see ReadReview).
func reviewEntry(get func(col string) string, fields FieldSet) (Entry, error) {
	planColumns := func(detail string) (Entry, error) { return Entry{}, refusal(ProblemPlanColumns, detail) }

	if get(colCheck) != reviewCheck(get) {
		return Entry{}, refusal(ProblemPlanColumns)
	}
	// The cells are what was written. What was written must still be usable.
	path := get(colPath)
	if !filepath.IsAbs(path) {
		return planColumns(colPath + " is not a whole path")
	}
	size, ok := parseSize(get(colFileSize))
	if !ok {
		return planColumns(colFileSize + " is not a size")
	}
	mtime, ok := parseMtime(get(colFileMtime))
	if !ok {
		return planColumns(colFileMtime + " is not a time")
	}
	e := Entry{
		Path:    path,
		Artist:  get(colArtist),
		Title:   get(colTitle),
		Old:     Fields{Genre: get(colCurrentGenre), Label: get(colCurrentLabel), Year: get(colCurrentYear)},
		File:    Fields{Genre: get(colFileGenre), Label: get(colFileLabel), Year: get(colFileYear)},
		Planned: FileState{Artist: get(colFileArtist), Title: get(colFileTitle), Size: size, ModTime: mtime},
		New: Fields{
			Genre: strings.TrimSpace(get(colNewGenre)),
			Label: strings.TrimSpace(get(colNewLabel)),
			Year:  strings.TrimSpace(get(colNewYear)),
		},
		Band:    BandMedium,
		Source:  get(colSource),
		Matched: get(colMatched),
		Note:    get(colNote),
	}
	// The score and the other styles are only shown; what does not read is left out.
	e.Score, _ = strconv.ParseFloat(strings.TrimSpace(get(colScore)), 64)
	if styles := get(colOtherStyles); styles != "" {
		e.OtherStyles = strings.Split(styles, alsoSeparator)
	}
	if !e.Planned.known() {
		return Entry{}, refusal(ReasonNoIdentity)
	}

	if e.New == (Fields{}) {
		return Entry{}, refusal(ProblemNothingProposed)
	}
	for _, f := range []struct {
		name, proposed, current string
		chosen, kept            bool
	}{
		{fieldGenre, e.New.Genre, e.Old.Genre, fields.Genre, !IsGeneric(e.Old.Genre)},
		{fieldLabel, e.New.Label, e.Old.Label, fields.Label, strings.TrimSpace(e.Old.Label) != ""},
		{fieldYear, e.New.Year, e.Old.Year, fields.Year, strings.TrimSpace(e.Old.Year) != ""},
	} {
		switch {
		case f.proposed == "":
		case !f.chosen:
			return Entry{}, refusal(ProblemFieldNotChosen, f.name)
		case f.kept:
			return Entry{}, refusal(ProblemWriteRule, fmt.Sprintf("%s is %q", f.name, f.current))
		}
	}
	if e.New.Genre != "" && IsGeneric(e.New.Genre) {
		return Entry{}, refusal(ProblemGenericGenre, fmt.Sprintf("%q", e.New.Genre))
	}
	if err := checkValues(e.New); err != nil {
		return Entry{}, err
	}
	return e, nil
}
