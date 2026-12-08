package enrich

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// The review file is a CSV of the medium matches of a plan, one row for each,
// for the owner to go through in a spreadsheet: WriteReview makes it, the
// owner marks the rows to use (and may change or blank a proposed value), and
// ReadReview turns the marked rows back into entries Apply can take.
//
// A row carries the whole entry, not only its path, so that reading it needs
// neither the library nor another lookup, and so that Apply can hold the file
// to the state it was planned in exactly as it does for a fresh plan.
//
// A spreadsheet does not keep a row together: sorting one column, deleting a
// cell so that the rest moves up, or pasting a row too low puts one row's
// new_ value beside another row's file. So a row also carries what was
// proposed for it, under its check, and every accepted row whose new_ value
// is not that proposal is marked as edited (ReviewedEntry.Edited). An edit is
// the owner's right; it is for the caller to show each one and have it
// confirmed before anything is written.

// The decision column's values. Case and the spaces around a value do not
// matter. An empty cell is a row not decided yet, which is left alone like a
// skipped one. Any value that is not one of acceptValues or skipValues is a
// problem of its row (ProblemDecision), never a guess.
const (
	DecisionAccept = "accept"
	DecisionSkip   = "skip"
	// The other ways to say each. "x" is not one: people cross out with it.
	decisionYes = "yes"
	decisionY   = "y"
	decisionNo  = "no"
	decisionN   = "n"
)

// acceptValues and skipValues are every way to say each decision.
var (
	acceptValues = []string{DecisionAccept, decisionYes, decisionY}
	skipValues   = []string{DecisionSkip, decisionNo, decisionN}
)

// The columns of the review file, by the name in its header row. Columns are
// found by name, so their order in a file that comes back does not matter.
//
// Three kinds:
//
//   - for the person to fill in: the decision, and the three new_ values,
//     which may be changed or blanked (a blank one is not written);
//   - for the person to read, and not read back for anything that matters
//     (track to source, and note): they may be removed. They are written
//     through cell;
//   - what the entry is rebuilt from and checked by (reviewChecked): the three
//     current_ values (Entry.Old), other_styles, and the plan_ columns, which
//     come last. They are held to plan_check and must come back exactly as
//     written.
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
	// stay apart. The write rules are checked against both.
	colCurrentGenre = "current_genre"
	colNewGenre     = "new_genre"
	// colOtherStyles is Entry.OtherStyles joined by alsoSeparator: what
	// new_genre may be changed to without a remark (GenreNotOffered).
	colOtherStyles  = "other_styles"
	colCurrentLabel = "current_label"
	colNewLabel     = "new_label"
	colCurrentYear  = "current_year"
	colNewYear      = "new_year"
	colNote         = "note"
	// The plan_ columns: Entry.Path (the whole path), what the plan proposed
	// (Entry.New as written, to tell an edited new_ value by), Entry.File and
	// Entry.Planned, and the check over them.
	colPath          = "plan_path"
	colProposedGenre = "plan_new_genre"
	colProposedLabel = "plan_new_label"
	colProposedYear  = "plan_new_year"
	colFileGenre     = "plan_file_genre"
	colFileLabel     = "plan_file_label"
	colFileYear      = "plan_file_year"
	colFileArtist    = "plan_file_artist"
	colFileTitle     = "plan_file_title"
	colFileSize      = "plan_file_size"  // bytes
	colFileMtime     = "plan_file_mtime" // see mtimeCell
	colCheck         = "plan_check"      // see reviewCheck
)

// reviewHeader is the header row as WriteReview writes it: the columns for
// the person first, the ones the entry is rebuilt from after them.
var reviewHeader = []string{
	colDecision, colTrack, colArtist, colTitle, colMatched, colBand, colScore, colSource,
	colCurrentGenre, colNewGenre, colOtherStyles, colCurrentLabel, colNewLabel, colCurrentYear, colNewYear, colNote,
	colPath, colProposedGenre, colProposedLabel, colProposedYear,
	colFileGenre, colFileLabel, colFileYear, colFileArtist, colFileTitle, colFileSize, colFileMtime, colCheck,
}

// reviewChecked is the columns plan_check is made over, in the order it takes
// them: everything an entry is rebuilt from that the person is not to change.
var reviewChecked = []string{
	colPath, colCurrentGenre, colCurrentLabel, colCurrentYear, colOtherStyles,
	colProposedGenre, colProposedLabel, colProposedYear,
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

	// lineBreaks is what a checked value must not hold: encoding/csv does not
	// give a line break in a cell back as it was written.
	lineBreaks = "\r\n"

	// mtimePrefix starts a modification time (mtimeCell) and checkPrefix a
	// check (reviewCheck). With a word in front, neither can be taken for a
	// number or a date and reformatted by a spreadsheet.
	mtimePrefix = "unix:"
	checkPrefix = "sha256:"
	// checkHexLen is how much of the SHA-256 the check keeps, in hex digits.
	// It tells a changed row from an unchanged one; it is not a signature.
	checkHexLen = 16

	// reviewFileMode is the mode of a review file: the owner's alone, since it
	// holds the whole paths of the music. reviewTempPattern, after the file's
	// name, names the file it is first written to.
	reviewFileMode    = 0o600
	reviewTempPattern = ".*.tmp"

	// maxReviewBytes is the largest review file ReadReview takes. A row is a
	// few hundred bytes, so this is far above any library's review.
	maxReviewBytes = 64 << 20
)

// Errors about the review file as a whole.
var (
	// ErrReviewExists: WriteReview found something at the path already. It
	// never replaces a file: an earlier review may be half filled in.
	ErrReviewExists = errors.New("the review file exists already")
	// ErrReviewIsFolder: the path WriteReview was given is a folder.
	ErrReviewIsFolder = errors.New("the review file's path is a folder")
	// ErrReviewTempLeft: WriteReview wrote the review file, whole and in
	// place, and could not remove the name it was first written under. The
	// count returned with it stands; the error ends with that file's name,
	// without its folder. It is a warning to print, not a failed write.
	ErrReviewTempLeft = errors.New("the review file is written, and a file was left beside it")
	// ErrReviewEmpty: ReadReview found no header row.
	ErrReviewEmpty = errors.New("the review file is empty")
	// ErrReviewTooLarge: the file is over maxReviewBytes and was not read.
	ErrReviewTooLarge = errors.New("the review file is too large to be one")
	// ErrReviewColumns: the header row lacks a column that is needed, or has
	// one twice. The error names them.
	ErrReviewColumns = errors.New("the review file's header is not usable")
	// ErrReviewNoFields: ReadReview was given no field to work on. It does not
	// take that for "all of them": the caller says which.
	ErrReviewNoFields = errors.New("no fields were given to read the review file for")
)

// Problems of one row, each a reason it is not applied (ReadReview) or not
// written to the file at all (WriteReview). Those marked "detail" are followed
// by a colon and more. Two reasons of Apply are used too: ReasonInvalidValue
// for a value that is not fit to write, with its detail, and ReasonNoIdentity
// for a row with no file state.
const (
	// ProblemDecision: the decision is not a known value. Detail: the value.
	ProblemDecision = "the decision is not one that is known"
	// ProblemDuplicate: a row further up, accepted or not, is for the same file.
	ProblemDuplicate = "a row above is for the same file"
	// ProblemPlanColumns: a current_, other_styles or plan_ cell is not what
	// WriteReview wrote: changed, reformatted by the spreadsheet, or gone.
	// Detail, when it is known: which.
	ProblemPlanColumns = "the columns the plan wrote are not as they were written"
	// ProblemPath: the path is not a whole one in its plain form (absolute,
	// and what filepath.Clean makes of it).
	ProblemPath = "the path is not a whole, plain one"
	// ProblemLineBreak: a value the row is checked by holds a line break,
	// which a CSV file does not give back as it was. Detail: the column.
	ProblemLineBreak = "a value holds a line break"
	// ProblemNothingProposed: every new value is blank.
	ProblemNothingProposed = "accepted with no value to write"
	// ProblemWriteRule: a value is proposed for a field that has one to keep: a
	// genre that is not generic, any label, any year, in the file or in the
	// library. Detail: the field and the value kept.
	ProblemWriteRule = "the field has a value that is kept"
	// ProblemFieldNotChosen: a value is proposed for a field the run does not
	// work on (--fields). Detail: the field.
	ProblemFieldNotChosen = "the field is not one this run works on"
	// ProblemGenericGenre: the proposed genre is one of GenericGenres, however
	// it is spelled (see genericLookalike). Detail: the value.
	ProblemGenericGenre = "the proposed genre is a generic one"
)

// RowProblem is a row of the review file that was marked and cannot be used.
type RowProblem struct {
	// Row is the row's number as a spreadsheet shows it: the header is row 1.
	Row int
	// Name is the row's track column, or its path when that is empty. It is
	// text from a file: print it through cell.
	Name   string
	Reason string
}

// ReviewedEntry is a row of the review file that was accepted: an entry for
// Apply, and what the plan had proposed for it.
type ReviewedEntry struct {
	// Entry has Path, Old, File and Planned as the plan had them, New as the
	// row now proposes, and Band always BandMedium.
	Entry
	// Proposed is what the plan proposed, from the row's checked columns.
	// Where Entry.New differs, the row was edited: by the owner, by the
	// spreadsheet reformatting a value (007 saved as 7), or by cells that
	// moved to another row. See Edited.
	Proposed Fields
	// Row and Name are as in RowProblem.
	Row  int
	Name string
}

// Edited is the fields whose new value is not the one the plan proposed, a
// blanked one included; the zero FieldSet when the row is as proposed. A
// caller must show every edited row, with Proposed beside Entry.New, and have
// it confirmed before it is applied: an edit may be the owner's choice, and it
// may be a value that belongs to another row.
func (r ReviewedEntry) Edited() FieldSet {
	return FieldSet{
		Genre: r.New.Genre != r.Proposed.Genre,
		Label: r.New.Label != r.Proposed.Label,
		Year:  r.New.Year != r.Proposed.Year,
	}
}

// GenreNotOffered reports whether the genre was edited to one that is neither
// the proposal nor one of the row's other styles (Entry.OtherStyles). It is
// allowed, and worth pointing out: the owner typed it, or it came from
// another row.
func (r ReviewedEntry) GenreNotOffered() bool {
	g := r.New.Genre
	return g != "" && g != r.Proposed.Genre && !slices.Contains(r.OtherStyles, g)
}

// Review is what a review file says.
type Review struct {
	// Accepted is the rows marked to apply, in the file's order.
	Accepted []ReviewedEntry
	Problems []RowProblem
	// Rows counts the rows read, empty ones aside, and Skipped those among
	// them left undecided or marked to skip. Rows is the sum of Accepted,
	// Problems and Skipped.
	Rows    int
	Skipped int
}

// Entries is the accepted rows as Apply takes them.
func (r *Review) Entries() []Entry {
	var entries []Entry
	for _, a := range r.Accepted {
		entries = append(entries, a.Entry)
	}
	return entries
}

// linkFile puts the written file in place. It is a variable so that a test can
// stand in for a volume without hard links, and for a file that appears at
// the last moment.
var linkFile = os.Link

// WriteReview writes the medium entries of p to a new review file at path and
// returns how many rows it wrote. Strong entries are not written: they need no
// review. With no row to write it writes no file and returns 0.
//
// left is the medium entries it did not write, each with the reason, because
// their row could never be accepted: the path is not a whole, plain one
// (ProblemPath), the entry has no file state (ReasonNoIdentity), or a value
// the row is checked by holds a line break (ProblemLineBreak). Name is the
// entry as the track column would show it.
//
// musicDir is the music folder; the track column shows each file from there
// down. It may be empty, and then the whole path is shown.
//
// The file is written whole under another name in the same folder and only
// then put at path, so a write that fails leaves nothing there. It never
// replaces what is at path, a link that leads nowhere included: that is
// ErrReviewExists, or ErrReviewIsFolder for a folder. Every cell is written
// through guarded. The one error that comes with a count above 0 is
// ErrReviewTempLeft: the file is written.
func WriteReview(path string, p *Plan, musicDir string) (written int, left []Skip, err error) {
	rows, left := reviewRows(p, musicDir)
	if len(rows) == 0 {
		return 0, left, nil
	}
	var buf bytes.Buffer
	buf.WriteString(utf8BOM)
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(append([][]string{reviewHeader}, rows...)); err != nil {
		return 0, left, err
	}
	if err := writeNewFile(path, buf.Bytes()); err != nil {
		if errors.Is(err, ErrReviewTempLeft) {
			return len(rows), left, err
		}
		return 0, left, err
	}
	return len(rows), left, nil
}

// reviewRows is the rows WriteReview writes for p, the header aside, and the
// medium entries it leaves out, with the reason. A dry run counts with it.
func reviewRows(p *Plan, musicDir string) (rows [][]string, left []Skip) {
	for _, e := range p.Entries {
		if e.Band != BandMedium {
			continue
		}
		cells := reviewCells(e, musicDir)
		if reason := unwritable(e, cells); reason != "" {
			left = append(left, Skip{Name: cells[colTrack], Reason: reason, Path: e.Path})
			continue
		}
		row := make([]string, len(reviewHeader))
		for i, col := range reviewHeader {
			row[i] = guarded(cells[col])
		}
		rows = append(rows, row)
	}
	return rows, left
}

// reviewCells is e as the cells of a row, by column, before they are guarded.
func reviewCells(e Entry, musicDir string) map[string]string {
	cells := map[string]string{
		colDecision:      "",
		colTrack:         cell(firstNonEmpty(relativeTo(e.Path, musicDir), e.Path)),
		colArtist:        cell(e.Artist),
		colTitle:         cell(e.Title),
		colMatched:       cell(e.Matched),
		colBand:          e.Band.String(),
		colScore:         fmt.Sprintf("%.2f", e.Score),
		colSource:        cell(e.Source),
		colCurrentGenre:  e.Old.Genre,
		colNewGenre:      e.New.Genre,
		colOtherStyles:   strings.Join(e.OtherStyles, alsoSeparator),
		colCurrentLabel:  e.Old.Label,
		colNewLabel:      e.New.Label,
		colCurrentYear:   e.Old.Year,
		colNewYear:       e.New.Year,
		colNote:          cell(e.Note),
		colPath:          e.Path,
		colProposedGenre: e.New.Genre,
		colProposedLabel: e.New.Label,
		colProposedYear:  e.New.Year,
		colFileGenre:     e.File.Genre,
		colFileLabel:     e.File.Label,
		colFileYear:      e.File.Year,
		colFileArtist:    e.Planned.Artist,
		colFileTitle:     e.Planned.Title,
		colFileSize:      strconv.FormatInt(e.Planned.Size, 10),
		colFileMtime:     mtimeCell(e.Planned.ModTime),
	}
	cells[colCheck] = reviewCheck(func(col string) string { return cells[col] })
	return cells
}

// unwritable is why a row of these cells, made from e, could never be
// accepted whatever the person did with it, or "".
func unwritable(e Entry, cells map[string]string) string {
	if !plainPath(e.Path) {
		return ProblemPath
	}
	if !e.Planned.known() {
		return ReasonNoIdentity
	}
	for _, col := range reviewChecked {
		if strings.ContainsAny(cells[col], lineBreaks) {
			return ProblemLineBreak + ": " + col
		}
	}
	return ""
}

// plainPath reports whether p is a whole path in the one form filepath.Clean
// gives it, so that one file has one spelling.
func plainPath(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p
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

// unguarded is the value of a cell that guarded wrote: the cell without the
// formulaGuard put there. A cell that starts with formulaGuard and is not a
// guarded formula ('90s House) is left as it is. It is for cells the program
// wrote. A new_ cell, which a person may have typed, is not read through it
// (see newValue).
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

// newValue is the value of a new_ cell, given what the plan proposed for it.
// A cell that is the proposal as guarded wrote it is the proposal. Any other
// cell was typed or changed, and is taken exactly as it stands, trimmed and
// nothing else: '=1+1 typed into the file stays '=1+1 and is never turned
// into =1+1 behind the owner's back. Either way it then differs from the
// proposal and the row counts as edited.
func newValue(cell, proposed string) string {
	if cell = strings.TrimSpace(cell); cell == guarded(proposed) {
		return proposed
	}
	return cell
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
// even a file made between the first look and the last step.
//
// Only when the link fails because the volume has no hard links (noHardLinks;
// exFAT, for one) is the file made at path itself, created exclusively so
// that here too nothing is replaced (writeExclusive). Any other failure of
// the link is returned as it is.
//
// The other name is removed on every way out. When that removal fails, the
// error is ErrReviewTempLeft if the file is in place, and otherwise the
// failure followed by msgLeftBehind; both end with the name left, without its
// folder.
func writeNewFile(path string, data []byte) error {
	if err := mustBeFree(path); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+reviewTempPattern)
	if err != nil {
		return err
	}
	err = writeAndClose(tmp, data)
	if err == nil {
		switch err = linkFile(tmp.Name(), path); {
		case err == nil:
		case errors.Is(err, fs.ErrExist):
			if err = mustBeFree(path); err == nil {
				err = fmt.Errorf("%w: %s", ErrReviewExists, path)
			}
		case noHardLinks(err):
			err = writeExclusive(path, data)
		}
	}
	if rmErr := removeTemp(tmp.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("%w: %s", ErrReviewTempLeft, filepath.Base(tmp.Name()))
		}
		return fmt.Errorf("%w; %s: %s", err, msgLeftBehind, filepath.Base(tmp.Name()))
	}
	return err
}

// writeAndClose writes data to f with the review file's mode, syncs and
// closes it, and returns the first error. f is closed on every way out.
func writeAndClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Chmod(reviewFileMode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// writeExclusive makes the file at path with data, and only if nothing is at
// path: it is created exclusively, with the review file's mode. A file that
// could not be written whole is removed again; it is this call's own.
func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, reviewFileMode)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s", ErrReviewExists, path)
	}
	if err != nil {
		return err
	}
	if err := writeAndClose(f, data); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// noHardLinks reports whether err, from making a hard link, says that the
// volume has none: "not supported" in the forms each system has it
// (errors.ErrUnsupported: ENOTSUP and EOPNOTSUPP, which is what macOS gives;
// ERROR_NOT_SUPPORTED on Windows), and EPERM, which is what Linux gives. Any
// other error (no space, input/output, no permission in the folder) is a
// failure, not a reason to write another way.
func noHardLinks(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EPERM)
}

// mustBeFree is nil when nothing is at path; ErrReviewIsFolder for a folder
// and ErrReviewExists for anything else, a link that leads nowhere included.
func mustBeFree(path string) error {
	switch info, err := os.Lstat(path); {
	case err == nil && info.IsDir():
		return fmt.Errorf("%w: %s", ErrReviewIsFolder, path)
	case err == nil:
		return fmt.Errorf("%w: %s", ErrReviewExists, path)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// ReadReview reads the review file at path and returns its accepted rows, each
// an entry for Apply with what the plan had proposed beside it, and the rows
// that were marked and cannot be used.
//
// fields is the fields the run works on: a value proposed for another field
// is a problem of its row. It must name at least one (ErrReviewNoFields);
// pass AllFields() for all three.
//
// The file may have been through a spreadsheet: a byte-order mark, either
// line ending, commas, semicolons or tabs, columns in any order, columns
// added, the columns that are only shown removed, header names in any case
// and empty rows are all taken. A file with no header row is ErrReviewEmpty,
// one whose header lacks a needed column or has one twice is
// ErrReviewColumns, and one over maxReviewBytes is ErrReviewTooLarge; none
// returns a Review.
//
// A row with an empty decision, or one of skipValues, is counted in Skipped
// and not looked at further. A row with one of acceptValues is accepted only
// when all of this holds, and is otherwise a RowProblem:
//
//   - no row above it, whatever its decision, is for the same file
//     (ProblemDuplicate), by the path folded as fold does, so that two
//     spellings of one name on a volume that ignores case are one file;
//   - its checked cells are exactly what WriteReview wrote (reviewCheck), and
//     its size and time read as written (ProblemPlanColumns); its path is a
//     whole, plain one (ProblemPath); and it has a file state
//     (ReasonNoIdentity);
//   - its new values may be written (ProposalProblem): at least one is not
//     blank, each is for a field the run works on and for a field with no
//     value to keep, by the row's current_ and plan_file_ values, and each is
//     fit to write.
//
// The new values are read by newValue: as the row has them, trimmed, so a
// changed value is what would be written and a blanked one is not written.
// An accepted row whose new values are not the plan's proposal says so
// (ReviewedEntry.Edited); that is not a problem here, and it is the caller's
// to show and have confirmed.
//
// Nothing here opens a music file or the library. That the file is still the
// one planned is for Apply to find, from the File and Planned read back. That
// the library still has nothing to keep is for the caller, with
// ProposalProblem and the library's values as they are now.
func ReadReview(path string, fields FieldSet) (*Review, error) {
	if fields == (FieldSet{}) {
		return nil, ErrReviewNoFields
	}
	data, err := readCapped(path)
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

	rev := &Review{}
	seen := map[string]bool{}
	for i, rec := range records[1:] {
		if isBlank(rec) {
			continue
		}
		rev.Rows++
		// raw is a cell as it stands in the file, get the value guarded wrote there.
		raw := func(col string) string {
			if at, ok := cols[col]; ok && at < len(rec) {
				return rec[at]
			}
			return ""
		}
		get := func(col string) string { return unguarded(raw(col)) }
		row, path := i+2, get(colPath) // the header is row 1
		name := firstNonEmpty(get(colTrack), path)
		problem := func(reason string) {
			rev.Problems = append(rev.Problems, RowProblem{Row: row, Name: name, Reason: reason})
		}
		file := fold(filepath.Clean(path))
		duplicate := path != "" && seen[file]
		if path != "" {
			seen[file] = true
		}
		switch decision := strings.ToLower(strings.TrimSpace(raw(colDecision))); {
		case decision == "" || slices.Contains(skipValues, decision):
			rev.Skipped++
			continue
		case !slices.Contains(acceptValues, decision):
			problem(fmt.Sprintf("%s: %q", ProblemDecision, raw(colDecision)))
			continue
		}
		if duplicate {
			problem(ProblemDuplicate)
			continue
		}
		e, err := reviewEntry(raw, get, fields)
		if err != nil {
			problem(err.Error())
			continue
		}
		e.Row, e.Name = row, name
		rev.Accepted = append(rev.Accepted, e)
	}
	return rev, nil
}

// readCapped is the file at path, or ErrReviewTooLarge when it is over
// maxReviewBytes.
func readCapped(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tooLarge := fmt.Errorf("%w: over %d MB", ErrReviewTooLarge, maxReviewBytes>>20)
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if info.Size() > maxReviewBytes {
		return nil, tooLarge
	}
	// The size is asked of the reader too: the file may have grown since.
	data, err := io.ReadAll(io.LimitReader(f, maxReviewBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxReviewBytes {
		return nil, tooLarge
	}
	return data, nil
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

// reviewEntry is the entry of an accepted row, or the row's problem as an
// error (see ReadReview). raw gives a cell as it stands in the file, get the
// value that guarded wrote there.
func reviewEntry(raw, get func(col string) string, fields FieldSet) (ReviewedEntry, error) {
	none := ReviewedEntry{}
	if get(colCheck) != reviewCheck(get) {
		return none, refusal(ProblemPlanColumns)
	}
	// The cells are what was written. What was written must still be usable.
	path := get(colPath)
	if !plainPath(path) {
		return none, refusal(ProblemPath)
	}
	size, ok := parseSize(get(colFileSize))
	if !ok {
		return none, refusal(ProblemPlanColumns, colFileSize+" is not a size")
	}
	mtime, ok := parseMtime(get(colFileMtime))
	if !ok {
		return none, refusal(ProblemPlanColumns, colFileMtime+" is not a time")
	}
	proposed := Fields{Genre: get(colProposedGenre), Label: get(colProposedLabel), Year: get(colProposedYear)}
	e := Entry{
		Path:    path,
		Artist:  get(colArtist),
		Title:   get(colTitle),
		Old:     Fields{Genre: get(colCurrentGenre), Label: get(colCurrentLabel), Year: get(colCurrentYear)},
		File:    Fields{Genre: get(colFileGenre), Label: get(colFileLabel), Year: get(colFileYear)},
		Planned: FileState{Artist: get(colFileArtist), Title: get(colFileTitle), Size: size, ModTime: mtime},
		New: Fields{
			Genre: newValue(raw(colNewGenre), proposed.Genre),
			Label: newValue(raw(colNewLabel), proposed.Label),
			Year:  newValue(raw(colNewYear), proposed.Year),
		},
		Band:    BandMedium,
		Source:  get(colSource),
		Matched: get(colMatched),
		Note:    get(colNote),
	}
	// The score is only shown; one that does not read is left out.
	e.Score, _ = strconv.ParseFloat(strings.TrimSpace(get(colScore)), 64)
	if styles := get(colOtherStyles); styles != "" {
		e.OtherStyles = strings.Split(styles, alsoSeparator)
	}
	if !e.Planned.known() {
		return none, refusal(ReasonNoIdentity)
	}
	if reason := ProposalProblem(e.New, e.Old, e.File, fields); reason != "" {
		return none, errors.New(reason)
	}
	return ReviewedEntry{Entry: e, Proposed: proposed}, nil
}

// ProposalProblem is why proposed may not be written to a track, or "" when
// it may. current is the track's effective values (Entry.Old, see current),
// file what its file holds (Entry.File), and fields the fields the run works
// on. It is every rule ReadReview holds a row's new values to, for a caller
// to ask again with the values as they are now: an accepted row was checked
// against the library as it was when the plan was made, and the owner may
// have given the track a genre in rekordbox since.
//
// In this order, the first that fails being the answer:
//
//   - something is proposed (ProblemNothingProposed);
//   - each value is for a field in fields (ProblemFieldNotChosen), and for a
//     field with nothing to keep in current or in file: a genre only where
//     both are empty or generic, a label or a year only where both are empty
//     (ProblemWriteRule);
//   - each value is one Apply would write (checkValues), has a letter or a
//     digit in it, a year is one a source could have given (mbYear, up to
//     next year), and no word of the genre mixes alphabets (mixedAlphabets),
//     all ReasonInvalidValue;
//   - the genre is not a generic one, however spelled (ProblemGenericGenre,
//     see genericLookalike). This comes after checkValues, which has by then
//     refused every character that cannot be seen.
func ProposalProblem(proposed, current, file Fields, fields FieldSet) string {
	if proposed == (Fields{}) {
		return ProblemNothingProposed
	}
	keptGenre := firstNonEmpty(specific(current.Genre), specific(file.Genre))
	for _, f := range []struct {
		name, proposed, kept string
		chosen               bool
	}{
		{fieldGenre, proposed.Genre, keptGenre, fields.Genre},
		{fieldLabel, proposed.Label, firstNonEmpty(strings.TrimSpace(current.Label), strings.TrimSpace(file.Label)), fields.Label},
		{fieldYear, proposed.Year, firstNonEmpty(strings.TrimSpace(current.Year), strings.TrimSpace(file.Year)), fields.Year},
	} {
		switch {
		case f.proposed == "":
		case !f.chosen:
			return ProblemFieldNotChosen + ": " + f.name
		case f.kept != "":
			return fmt.Sprintf("%s: %s is %q", ProblemWriteRule, f.name, f.kept)
		}
	}
	if err := checkValues(proposed); err != nil {
		return err.Error()
	}
	for _, f := range []struct{ name, value string }{
		{fieldGenre, proposed.Genre}, {fieldLabel, proposed.Label}, {fieldYear, proposed.Year},
	} {
		if f.value != "" && !strings.ContainsFunc(f.value, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			return fmt.Sprintf("%s: %s %q has no letter or digit in it", ReasonInvalidValue, f.name, f.value)
		}
	}
	if y, latest := proposed.Year, time.Now().Year()+mbYearsAhead; y != "" && mbYear(y, latest) == 0 {
		return fmt.Sprintf("%s: %s %q is not from %d to %d", ReasonInvalidValue, fieldYear, y, mbMinYear, latest)
	}
	if g := proposed.Genre; g != "" && mixedAlphabets(g) {
		return fmt.Sprintf("%s: %s %q has letters of more than one alphabet in one word", ReasonInvalidValue, fieldGenre, g)
	}
	if g := proposed.Genre; g != "" && genericLookalike(g) {
		return fmt.Sprintf("%s: %q", ProblemGenericGenre, g)
	}
	return ""
}

// specific is genre, trimmed, when it is not generic, and "" when it is.
func specific(genre string) string {
	if IsGeneric(genre) {
		return ""
	}
	return strings.TrimSpace(genre)
}

// genericLookalike reports whether genre is one of GenericGenres once both
// are folded as keyText folds a name: case, accents, punctuation and spacing
// aside. Characters that cannot be seen are not its concern: checkValues
// refuses them first.
func genericLookalike(genre string) bool {
	if IsGeneric(genre) {
		return true
	}
	folded := keyText(genre)
	for _, g := range GenericGenres {
		if folded == keyText(g) {
			return true
		}
	}
	return false
}

// mixedAlphabets reports whether a word of s has letters of more than one of
// the Latin, Cyrillic and Greek alphabets, which no real word has and which is
// how one word is made to look like another (a generic genre spelled with a Cyrillic letter
// in place of a Latin one is not generic to IsGeneric). It is the cheap part of that problem: a look-alike
// spelled wholly in one other alphabet is not caught.
func mixedAlphabets(s string) bool {
	for _, word := range strings.Fields(s) {
		alphabets := 0
		for _, alphabet := range []*unicode.RangeTable{unicode.Latin, unicode.Cyrillic, unicode.Greek} {
			if strings.ContainsFunc(word, func(r rune) bool { return unicode.Is(alphabet, r) }) {
				alphabets++
			}
		}
		if alphabets > 1 {
			return true
		}
	}
	return false
}
