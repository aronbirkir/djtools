package enrich

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/aronbirkir/djtools/internal/rekordbox"
)

// What the runs that write say. Those with a verb in them are formats.
const (
	// promptEnd ends every question asked before files are written. Only an
	// explicit yes after it lets a write go on.
	promptEnd = "? [y/N] "
	// msgConfirm takes the files to write, as fileCount gives them.
	msgConfirm = "Write tags to %s"
	// msgConfirmEdited is the question for a review file with edited rows. It
	// takes the files to write (fileCount), then the number of edited rows
	// twice. It is not a yes-or-no question: only that number answers it.
	msgConfirmEdited = "%s will be written, %d of them with values that were changed in the review file.\nType %d, the number of changed rows, and Enter to write them all; anything else stops: "

	msgDryRun         = "This was a dry run. No tags were changed."
	msgNothingWritten = "No tags were changed."
	// msgWritten takes the files written and the files that were to be.
	msgWritten  = "Wrote tags to %d of %d files."
	msgReload   = "Reload the tags of the changed tracks in rekordbox to see the new values there: dj enrich writes to the files and never to rekordbox.xml."
	msgNoStrong = "Nothing to write: there is no strong match whose file can be written."

	// msgMediumNotApplied takes the number of medium matches and the flag.
	msgMediumNotApplied = "Medium matches, which are never applied without review: %d. Run with --%s <file> to write them out."
	msgNoMedium         = "No medium matches, so there is nothing for a review file."
	// msgReviewWritten and msgReviewWouldWrite take the rows and the file.
	msgReviewWritten    = "Medium matches written out for review: %d, to %s"
	msgReviewWouldWrite = "Medium matches that a run without --" + flagDryRun + " would write out for review: %d, to %s"
	headingLeftOut      = "LEFT OUT OF THE REVIEW FILE (their rows could not be read back)"
	msgNoReviewRows     = "None of the medium matches can go in a review file, so none was made."
	// msgReviewRefusedRows takes the rows of the review file that are for
	// files under headingRefused.
	msgReviewRefusedRows = "Rows in it for files listed above as not writable: %d. Such a row can be applied once the cause is fixed, as long as the file's content and modification time stay what they were (making a read-only file writable changes neither); a file that has changed needs a new review file."
	// msgNoneUnderMusic takes the library's tracks and the music folder;
	// msgMusicResolves, after it, where that folder really is.
	msgNoneUnderMusic = "none of the %d tracks in the rekordbox XML is under the music folder %s, so there is nothing to work on; --music must name the folder the way rekordbox does"
	msgMusicResolves  = " (that folder is reached through a link and is really %s; if rekordbox lists the tracks under that path, give it to --music)"
	msgReviewFailed   = "the review file could not be written, so the run stops here and no tags were changed"
	// msgReviewHowTo takes the file, DecisionAccept, colDecision and the flag.
	msgReviewHowTo = "To apply medium matches: open %[1]s, put %[2]q in the %[3]s column of each row to use (a new_ value may be changed, or blanked to leave that field alone), save it as CSV, and run again with --%[4]s %[1]s"

	// msgReviewRows takes the file, its rows, those accepted, those with a
	// problem and those skipped, then msgFields and the fields.
	msgReviewRows = "%s: %d rows, %d marked to apply, %d that cannot be used, %d undecided or skipped (%s: %s)"
	// msgReviewCounts takes the rows that will be written, how many of them
	// were edited, and how many have a genre that was not on offer.
	msgReviewCounts = "%d rows to write, of which %d edited and %d with a genre that was not on offer"
	msgNoRows       = "No rows to write."
	// msgHowToMark takes DecisionAccept and colDecision.
	msgHowToMark       = "Put %q in the %s column of the rows to apply."
	msgEditedNeedCount = "Rows with changed values are written only when their number is typed at this question; --" + flagYes + " does not answer it, and neither does y."
	msgReviewUsed      = "This review file is now used up: its rows are for the files as they were before, and applying it again would refuse them as changed. It was left as it is; start the next round under another name."
	msgFlagsUnused     = "--" + flagFolder + " and --" + flagLimit + " choose the tracks to look up; a review file is applied whole"

	// markEdited marks a row whose values are not the ones the plan proposed,
	// and markNotOffered, after it, one whose genre is none of the styles the
	// release offered: typed by the owner, or come from another row.
	markEdited     = "EDITED"
	markNotOffered = "!! GENRE NOT ON OFFER"
	columnRow      = "ROW"
	columnCheck    = "CHECK"
	// What follows a value that was edited: the proposal, or that there was none.
	editedFrom    = " [proposed: %s]"
	editedFromNil = " [nothing was proposed]"

	headingRowProblems = "ROWS NOT APPLIED (marked in the review file, and not usable)"
	// rowLabel names a row of the review file by its number there; rowName
	// adds the track.
	rowLabel = "row %d"
	rowName  = rowLabel + ", %s"

	// statusWritten is the status of a file in the progress of the writing.
	statusWritten = "written"
	// msgApplyInterrupted is said when the writing was stopped; msgNotReached
	// follows it and takes the files that were not tried.
	// msgApplyNotStarted is said instead when no file had been tried yet.
	msgApplyInterrupted = "interrupted between files; the file in hand was finished"
	msgApplyNotStarted  = "interrupted before the first file; nothing was written to"
	msgNotReached       = "%d files were not reached and are as they were"
	// applyProgressEvery is how many files pass between two progress lines
	// when not every file gets one.
	applyProgressEvery = 100
	msgApplyProgress   = "files done"
)

// Problems of a review row that only the run applying it can see. They are
// listed with ReadReview's (RowProblem) and ProposalProblem's.
const (
	// ProblemOutsideMusic: the row's file is not under the --music folder.
	ProblemOutsideMusic = "the file is not in the music folder"
	// ProblemNotInLibrary: the row's file is not a track of the rekordbox
	// export, so there is no library value to hold the row to.
	ProblemNotInLibrary = "the file is not a track of the rekordbox library"
)

// reviewExists reports whether there is something at the review file's path:
// then the run applies it, and otherwise it may write it. "" is no review
// file. A path that could not be written to later, because its folder is not
// there, is an error now rather than after an hour of lookups.
func reviewExists(path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil {
		return false, fmt.Errorf("the review file's folder: %w", err)
	} else if !info.IsDir() {
		return false, fmt.Errorf("the review file's folder %s is not a folder", dir)
	}
	return false, nil
}

// refusals is the entries the write step would refuse as things are now, each
// with the reason and named from the music folder down (EntryRefusal: the
// file, its tag, the values and the state it was planned from). It reads the
// files and writes nothing.
func refusals(entries []Entry, musicDir string) []Skip {
	var out []Skip
	for _, e := range entries {
		if reason := EntryRefusal(e); reason != "" {
			out = append(out, Skip{Name: shownPath(e.Path, musicDir), Reason: reason, Path: e.Path})
		}
	}
	return out
}

// shownPath is path from the music folder down, or whole when it is not there.
func shownPath(path, musicDir string) string {
	return firstNonEmpty(relativeTo(path, musicDir), path)
}

// worse is the exit code that says more of two: stopped before partial
// failure, partial failure before success.
func worse(a, b int) int {
	for _, code := range []int{exitStopped, exitPartial} {
		if a == code || b == code {
			return code
		}
	}
	return exitOK
}

// fileCount is n files in words: "1 file", "3 files".
func fileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// ask puts question and reads one line of the answer, without its end and
// the space around it. ok is false when no whole line came: a closed stdin,
// or text that no Enter followed, is not an answer, since the input may have
// ended in the middle of one. (dj rename and dj prune take an unfinished y
// for a yes; here a file is rewritten, and the stricter reading costs only a
// run that has to be started again.)
//
// When in is a terminal, what was typed before the question is thrown away
// first (discardPending): a y and Enter typed during an hour of lookups must
// not answer a question that had not been asked yet. Input from a pipe or a
// file is left alone; it is all there before any question.
func ask(in io.Reader, out io.Writer, question string) (answer string, ok bool) {
	if f, isFile := in.(*os.File); isFile {
		discardPending(f)
	}
	fmt.Fprint(out, "\n"+question)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		fmt.Fprintln(out)
		return "", false
	}
	return strings.TrimSpace(line), true
}

// confirm asks a yes-or-no question once. Anything other than an explicit
// yes means no, so a stray newline or a closed stdin never lets a write go on.
func confirm(in io.Reader, out io.Writer, question string) bool {
	answer, ok := ask(in, out, question+promptEnd)
	if !ok {
		return false
	}
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true
	}
	return false
}

// confirmCount asks a question that only the number n answers, written as
// plain digits. A y does not: whoever answers must have read the number, and
// a y waiting on stdin, piped in or typed ahead, answers nothing.
func confirmCount(in io.Reader, out io.Writer, question string, n int) bool {
	answer, ok := ask(in, out, question)
	return ok && answer == strconv.Itoa(n)
}

// holdInterrupts keeps Ctrl-C from killing the process until release is
// called. interruptContext lets the second Ctrl-C kill, which is right while
// lookups wind down and wrong while a file is being replaced: the new file is
// written beside the old one, and a kill then would leave it there with
// nothing said. While this holds, the first Ctrl-C still cancels the context,
// which stops the writing before the next file, and any further one waits for
// the file in hand, which is all there is left to wait for.
func holdInterrupts() (release func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	return func() { signal.Stop(ch) }
}

// writeTags applies entries, with progress on stderr, and reports: how many
// files were written, each failure with its file and reason, and that
// rekordbox must reload the tags. It returns the number written and the exit
// code of the writing alone: exitStopped when ctx ended before the last file,
// exitPartial when a file failed, exitOK otherwise.
func writeTags(ctx context.Context, cfg config, entries []Entry, musicDir string, stdout, stderr io.Writer) (written, code int) {
	release := holdInterrupts()
	defer release()

	total := len(entries)
	res, err := ApplyContext(ctx, entries, func(done int, e Entry, reason string) {
		switch {
		case cfg.verbose:
			status := statusWritten
			if reason != "" {
				status = reason
			}
			fmt.Fprintln(stderr, progressLine(Progress{Done: done, Total: total, Track: shownPath(e.Path, musicDir), Status: status}))
		case done%applyProgressEvery == 0 && done < total:
			fmt.Fprintf(stderr, "%s%d/%d%s%s\n", progressIndent, done, total, progressIndent, msgApplyProgress)
		}
	})
	fmt.Fprintf(stdout, "\n"+msgWritten+"\n", res.Written, total)
	for _, f := range res.Failures {
		fmt.Fprintf(stderr, errPrefix+"%s: %s\n", cell(shownPath(f.Path, musicDir)), cell(f.Reason))
	}
	if res.Written > 0 {
		fmt.Fprintln(stdout, msgReload)
	}
	switch {
	case err != nil:
		tried := res.Written + len(res.Failures)
		said := msgApplyInterrupted
		if tried == 0 {
			said = msgApplyNotStarted
		}
		fmt.Fprintf(stderr, errPrefix+"%s; "+msgNotReached+"\n", said, total-tried)
		return res.Written, exitStopped
	case len(res.Failures) > 0:
		return res.Written, exitPartial
	}
	return res.Written, exitOK
}

// reviewRow is an accepted row of the review file that will be written.
type reviewRow struct {
	ReviewedEntry
	shown   string // the file from the music folder down, from the row's checked path
	current Fields // each field's value as it counts now: the file's, or the library's of today
}

// reviewRun applies a review file that has been filled in. It looks nothing
// up: no token, no cache, no source. It reads the rekordbox export, because
// each accepted row is held to the library as it is now, and then:
//
//   - a row ReadReview could not use is listed, and so is an accepted row
//     whose file is not under the music folder (ProblemOutsideMusic) or not a
//     track of the library (ProblemNotInLibrary), or whose values the write
//     rules no longer allow, the library having changed (ProposalProblem);
//   - an accepted row whose file the write step would refuse, or that is no
//     longer the file the row was planned from, is listed with the reason
//     (EntryRefusal);
//   - every other accepted row is shown, with what it will write, and a row
//     whose values are not the ones proposed is marked (markEdited,
//     markNotOffered) with the proposal beside the value;
//   - then one question. With no edited row it is a yes-or-no one, which
//     --yes answers. With edited rows it is answered only by their number,
//     typed (confirmCount), whatever --yes says: edited rows are how a column
//     that moved in the spreadsheet shows, and the table and this question
//     are all that stands in its way.
//
// The review file is read and never written, moved or removed.
func reviewRun(ctx context.Context, cfg config, stdout, stderr io.Writer, stdin io.Reader) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, errPrefix+"%v\n", err)
		return exitStopped
	}
	coll, musicDir, err := library(cfg)
	if err != nil {
		return fail(err)
	}
	rev, err := ReadReview(cfg.reviewPath, cfg.fields)
	if err != nil {
		fmt.Fprintf(stderr, errPrefix+"--%s %s: %s\n", flagReview, cell(cfg.reviewPath), cell(err.Error()))
		return exitStopped
	}
	if cfg.folder != "" || cfg.limit > 0 {
		fmt.Fprintln(stderr, progressIndent+msgFlagsUnused)
	}
	noteNoneUnderMusic(stderr, coll, musicDir)
	fmt.Fprintf(stdout, msgReviewRows+"\n", cell(cfg.reviewPath), rev.Rows,
		len(rev.Accepted), len(rev.Problems), rev.Skipped, msgFields, cfg.fields)

	tracks := map[string]Track{}
	for _, t := range libraryTracks(coll, musicDir, rekordbox.CurrentHost()) {
		tracks[fold(filepath.Clean(t.Path))] = t
	}

	// numbered keeps a listed row with its number, to list them in the file's order.
	type numbered struct {
		row int
		Skip
	}
	var problems, refused []numbered
	for _, p := range rev.Problems {
		problems = append(problems, numbered{p.Row, Skip{Name: fmt.Sprintf(rowName, p.Row, p.Name), Reason: p.Reason}})
	}
	var rows []reviewRow
	for _, a := range rev.Accepted {
		// The name shown is made from the row's path, which is under the
		// row's check; the track column beside it is not, and may have moved.
		shown := shownPath(a.Path, musicDir)
		listed := func(reason string) numbered {
			return numbered{a.Row, Skip{Name: fmt.Sprintf(rowName, a.Row, shown), Reason: reason, Path: a.Path}}
		}
		if !within(a.Path, musicDir) {
			problems = append(problems, listed(ProblemOutsideMusic))
			continue
		}
		track, ok := tracks[fold(filepath.Clean(a.Path))]
		if !ok {
			problems = append(problems, listed(ProblemNotInLibrary))
			continue
		}
		// The row's values were checked against the library as it was when
		// the plan was made. A genre, label or year the owner has given the
		// track in rekordbox since is one to keep.
		now := current(a.File, track)
		if reason := ProposalProblem(a.New, now, a.File, cfg.fields); reason != "" {
			problems = append(problems, listed(reason))
			continue
		}
		if reason := EntryRefusal(a.Entry); reason != "" {
			refused = append(refused, listed(reason))
			continue
		}
		rows = append(rows, reviewRow{ReviewedEntry: a, shown: shown, current: now})
	}
	inOrder := func(list []numbered) []Skip {
		sort.SliceStable(list, func(i, j int) bool { return list[i].row < list[j].row })
		var out []Skip
		for _, n := range list {
			out = append(out, n.Skip)
		}
		return out
	}

	if err := reviewTable(stdout, rows); err != nil {
		return fail(err)
	}
	list(stdout, headingRowProblems, inOrder(problems))
	list(stdout, headingRefused, inOrder(refused))

	code := exitOK
	if len(problems)+len(refused) > 0 {
		code = exitPartial
	}
	if len(rows) == 0 {
		fmt.Fprintf(stdout, "\n%s", msgNoRows)
		if len(rev.Accepted)+len(rev.Problems) == 0 {
			fmt.Fprintf(stdout, " "+msgHowToMark, DecisionAccept, colDecision)
		}
		fmt.Fprintln(stdout)
		if cfg.dryRun {
			fmt.Fprintf(stdout, "\n%s\n", msgDryRun)
		}
		return code
	}
	edited, notOffered := 0, 0
	var entries []Entry
	for _, r := range rows {
		if r.Edited() != (FieldSet{}) {
			edited++
		}
		if r.GenreNotOffered() {
			notOffered++
		}
		entries = append(entries, r.Entry)
	}
	fmt.Fprintf(stdout, "\n"+msgReviewCounts+"\n", len(rows), edited, notOffered)
	if cfg.dryRun {
		fmt.Fprintf(stdout, "\n%s\n", msgDryRun)
		return code
	}

	switch {
	case edited > 0:
		// Asked whatever --yes says, and answered by the number alone.
		if !confirmCount(stdin, stdout, fmt.Sprintf(msgConfirmEdited, fileCount(len(rows)), edited, edited), edited) {
			fmt.Fprintln(stdout, msgNothingWritten)
			fmt.Fprintln(stdout, msgEditedNeedCount)
			return exitStopped
		}
	case !cfg.yes:
		if !confirm(stdin, stdout, fmt.Sprintf(msgConfirm, fileCount(len(rows)))) {
			fmt.Fprintln(stdout, msgNothingWritten)
			return exitStopped
		}
	}
	written, wrote := writeTags(ctx, cfg, entries, musicDir, stdout, stderr)
	if written > 0 {
		fmt.Fprintln(stdout, msgReviewUsed)
	}
	return worse(code, wrote)
}

// reviewTable writes the rows that will be written: the row's number in the
// review file, the file, and for each field any row writes, or was to write,
// the value now and the new one. A value that is not the plan's proposal has
// the proposal after it, and its row is marked in the last column. Everything
// in it comes from the review file and goes through cell.
func reviewTable(w io.Writer, rows []reviewRow) error {
	if len(rows) == 0 {
		return nil
	}
	var shown FieldSet
	anyEdited := false
	for _, r := range rows {
		shown.Genre = shown.Genre || r.New.Genre != "" || r.Proposed.Genre != ""
		shown.Label = shown.Label || r.New.Label != "" || r.Proposed.Label != ""
		shown.Year = shown.Year || r.New.Year != "" || r.Proposed.Year != ""
		anyEdited = anyEdited || r.Edited() != (FieldSet{})
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	header := []string{columnRow, "TRACK"}
	if shown.Genre {
		header = append(header, columnGenre)
	}
	if shown.Label {
		header = append(header, columnLabel)
	}
	if shown.Year {
		header = append(header, columnYear)
	}
	if anyEdited {
		header = append(header, columnCheck)
	}
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	marked := false
	field := func(now, file, new, proposed string) string {
		s, fromLibrary := change(now, file, new)
		marked = marked || fromLibrary
		switch {
		case new == proposed:
		case proposed == "":
			s += editedFromNil
		default:
			s += fmt.Sprintf(editedFrom, cell(proposed))
		}
		return s
	}
	for _, r := range rows {
		// The name is never cut: two files whose names start alike must not
		// look like one, least of all here.
		line := []string{fmt.Sprint(r.Row), cell(r.shown)}
		if shown.Genre {
			line = append(line, field(r.current.Genre, r.File.Genre, r.New.Genre, r.Proposed.Genre))
		}
		if shown.Label {
			line = append(line, field(r.current.Label, r.File.Label, r.New.Label, r.Proposed.Label))
		}
		if shown.Year {
			line = append(line, field(r.current.Year, r.File.Year, r.New.Year, r.Proposed.Year))
		}
		if anyEdited {
			mark := ""
			if r.Edited() != (FieldSet{}) {
				mark = markEdited
			}
			if r.GenreNotOffered() {
				mark += " " + markNotOffered
			}
			line = append(line, mark)
		}
		fmt.Fprintln(tw, strings.Join(line, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if marked {
		fmt.Fprintln(w, libraryLegend)
	}
	return nil
}
