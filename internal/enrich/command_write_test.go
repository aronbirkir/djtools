package enrich

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unicode"
)

// The tests of the runs that write: the normal run (strong matches after a
// confirmation, medium ones out to a review file) and the run that applies a
// review file that has been filled in.

// What newCollection's source proposes for its two tracks.
var (
	strongNew = Fields{Genre: "Deep House", Label: "Strong Label", Year: "2015"}
	mediumNew = Fields{Genre: "Techno", Year: "2001"}
)

// snapshot is the bytes of each file, to hold them to later.
func snapshot(t *testing.T, paths ...string) map[string][]byte {
	t.Helper()
	before := map[string][]byte{}
	for _, p := range paths {
		before[p] = mustRead(t, p)
	}
	return before
}

// wantUntouched fails the test for each file that is not what snapshot saw.
func wantUntouched(t *testing.T, before map[string][]byte) {
	t.Helper()
	for p, b := range before {
		if !bytes.Equal(mustRead(t, p), b) {
			t.Errorf("%s was changed", filepath.Base(p))
		}
	}
}

// wantTags fails the test unless the file at path holds want.
func wantTags(t *testing.T, path string, want Fields) {
	t.Helper()
	if got := readBack(t, path).Fields; got != want {
		t.Errorf("%s holds %+v, want %+v", filepath.Base(path), got, want)
	}
}

// add puts one more track in the collection: a tagged file, its entry in the
// XML, and the source's answer for it. It returns the file's path.
func (c collection) add(t *testing.T, src *fakeSource, name, artist, title string, cand Candidate) string {
	t.Helper()
	path := filepath.Join(c.music, name)
	writeMP3(t, path, artist, title, Fields{})
	const end = `</COLLECTION>`
	doc := string(mustRead(t, c.xml))
	added := strings.Replace(doc, end, trackXML(name, path, "", "", 0)+end, 1)
	if added == doc {
		t.Fatal("test is broken: the track was not added to the XML")
	}
	writeRaw(t, c.xml, []byte(added))
	src.results[Query{Artist: artist, Title: title}] = []Candidate{cand}
	return path
}

// lineWith is the first line of s that holds want, or "".
func lineWith(s, want string) string {
	if lines := linesWith(s, want); len(lines) > 0 {
		return lines[0]
	}
	return ""
}

func TestYesWritesTheStrongMatchesAndNoOthers(t *testing.T) {
	c, src := newCollection(t)
	before := snapshot(t, c.medium, c.complete, c.xml)
	cfg := c.config()
	cfg.yes = true
	code, out, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	wantTags(t, c.strong, strongNew)
	wantUntouched(t, before)
	wantOnlyFile3(t, c.music, c.strong, c.medium, c.complete)
	if strings.Contains(out, promptEnd) {
		t.Errorf("--yes still asked:\n%s", out)
	}
	for _, want := range []string{fmt.Sprintf(msgWritten, 1, 1), fmt.Sprintf(msgMediumNotApplied, 1, flagReview), msgReload} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if len(messages(errOut)) != 0 {
		t.Errorf("stderr reports something wrong: %q", messages(errOut))
	}
}

// wantOnlyFile3 is wantOnlyFile for a folder that holds several files.
func wantOnlyFile3(t *testing.T, dir string, paths ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		known := false
		for _, p := range paths {
			known = known || filepath.Base(p) == e.Name()
		}
		if !known {
			t.Errorf("%s was left in the folder", e.Name())
		}
	}
}

func TestWithoutAYesAtThePromptNothingIsWritten(t *testing.T) {
	// A y that no Enter follows is not an answer: the input ended in the middle.
	for _, answer := range []string{"", "n\n", "\n", "maybe\n", "yes please\n", "y", "yes"} {
		c, src := newCollection(t)
		before := snapshot(t, c.strong, c.medium, c.complete, c.xml)
		code, out, _ := run(t, c.config(), src, answer)
		if code != exitStopped {
			t.Errorf("answer %q: exit %d, want %d", answer, code, exitStopped)
		}
		wantUntouched(t, before)
		if !strings.Contains(out, promptEnd) || !strings.Contains(out, msgNothingWritten) {
			t.Errorf("answer %q: want the prompt and %q:\n%s", answer, msgNothingWritten, out)
		}
	}
}

func TestAYesAtThePromptWrites(t *testing.T) {
	for _, answer := range []string{"y\n", "YES\n", " yes \n"} {
		c, src := newCollection(t)
		before := snapshot(t, c.medium, c.complete, c.xml)
		code, out, errOut := run(t, c.config(), src, answer)
		if code != exitOK {
			t.Fatalf("answer %q: exit %d: %s", answer, code, errOut)
		}
		wantTags(t, c.strong, strongNew)
		wantUntouched(t, before)
		// The prompt names the number of files, and comes after the table.
		prompt := lineWith(out, promptEnd)
		if !strings.Contains(prompt, fmt.Sprintf(msgConfirm, fileCount(1))) || strings.Contains(prompt, fileCount(2)) || strings.Index(out, promptEnd) < strings.Index(out, arrow+" "+strongNew.Genre) {
			t.Errorf("answer %q: prompt %q; want it to name the one file, after the table:\n%s", answer, prompt, out)
		}
	}
}

// A strong match whose file the write step refuses is listed with the reason
// before anything is asked, in the dry run and in the real one, is not
// written, and makes the exit code say that not everything went through.
func TestAStrongFileThatWouldBeRefusedIsListedAndNotWritten(t *testing.T) {
	for _, dryRun := range []bool{true, false} {
		c, src := newCollection(t)
		if err := os.Chmod(c.strong, 0o444); err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, c.strong, c.medium, c.complete)
		cfg := c.config()
		cfg.dryRun, cfg.yes = dryRun, true
		code, out, errOut := run(t, cfg, src, "")
		if code != exitPartial {
			t.Errorf("dry run %v: exit %d, want %d: %s", dryRun, code, exitPartial, errOut)
		}
		wantUntouched(t, before)
		listed := listIndent + filepath.Base(c.strong) + ": " + ReasonReadOnly
		if !strings.Contains(out, headingRefused) || !strings.Contains(out, listed) {
			t.Errorf("dry run %v: stdout lacks %q under %q:\n%s", dryRun, listed, headingRefused, out)
		}
		if !strings.Contains(lineWith(out, StatusComplete), fmt.Sprintf(totalRefused, 1)) {
			t.Errorf("dry run %v: the totals do not count the refused file:\n%s", dryRun, out)
		}
		if strings.Contains(out, c.music) {
			t.Errorf("dry run %v: stdout shows where the music folder is:\n%s", dryRun, out)
		}
		if dryRun != strings.Contains(out, msgDryRun) || dryRun == strings.Contains(out, msgNoStrong) {
			t.Errorf("dry run %v: want %q only in the dry run and %q only in the real one:\n%s", dryRun, msgDryRun, msgNoStrong, out)
		}
	}
}

// A run with no refused file says nothing of refusals.
func TestWithNothingRefusedTheOutputDoesNotMentionRefusals(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	_, out, _ := run(t, cfg, src, "")
	if strings.Contains(out, headingRefused) {
		t.Errorf("stdout lists refusals:\n%s", out)
	}
}

func TestTheReviewFileIsWrittenBeforeThePromptAndSurvivesADecline(t *testing.T) {
	c, src := newCollection(t)
	before := snapshot(t, c.strong, c.medium, c.complete)
	review := filepath.Join(t.TempDir(), reviewName)
	cfg := c.config()
	cfg.reviewPath = review
	code, out, _ := run(t, cfg, src, "n\n")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	wantUntouched(t, before)
	s := openSheet(t, review)
	if len(s.rows) != 1 || s.get(t, 0, colPath) != c.medium || s.get(t, 0, colDecision) != "" {
		t.Errorf("the review file holds %v; want the one medium match, undecided", s.rows)
	}
	said, asked := strings.Index(out, fmt.Sprintf(msgReviewWritten, 1, review)), strings.Index(out, promptEnd)
	if said < 0 || asked < said {
		t.Errorf("want %q before the prompt:\n%s", fmt.Sprintf(msgReviewWritten, 1, review), out)
	}
	if !strings.Contains(out, colDecision) || !strings.Contains(out, DecisionAccept) {
		t.Errorf("stdout does not say how to use the review file:\n%s", out)
	}
}

// The review file appears while the lookups run: writing it then fails, and
// the run stops there, before the prompt and before any tag.
func TestAReviewFileThatCannotBeWrittenStopsTheRunBeforeAnyTag(t *testing.T) {
	c, src := newCollection(t)
	before := snapshot(t, c.strong, c.medium, c.complete)
	review := filepath.Join(t.TempDir(), reviewName)
	const theirs = "someone else's file"
	src.before = func(Query) { writeRaw(t, review, []byte(theirs)) }
	cfg := c.config()
	cfg.reviewPath, cfg.yes = review, true
	code, out, errOut := run(t, cfg, src, "y\n")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	wantUntouched(t, before)
	if string(mustRead(t, review)) != theirs {
		t.Error("the file at the review path was replaced")
	}
	if !oneLine(errOut, msgReviewFailed) || !strings.Contains(errOut, ErrReviewExists.Error()) {
		t.Errorf("stderr = %q; want one line with %q and %q", errOut, msgReviewFailed, ErrReviewExists)
	}
	if strings.Contains(out, promptEnd) || strings.Contains(out, msgReload) {
		t.Errorf("the run went on past the review file:\n%s", out)
	}
}

// A review file in a folder that is not there is found before the lookups.
func TestAReviewPathInNoFolderStopsTheRunBeforeAnyLookup(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.reviewPath, cfg.yes = filepath.Join(t.TempDir(), "nowhere", reviewName), true
	code, _, errOut := run(t, cfg, src, "")
	if code != exitStopped || src.calls != 0 || !oneLine(errOut, "--"+flagReview) {
		t.Errorf("exit %d after %d lookups, stderr %q; want the run stopped at once over --%s", code, src.calls, errOut, flagReview)
	}
}

func TestWithNoStrongMatchNothingIsAsked(t *testing.T) {
	c, src := newCollection(t)
	delete(src.results, Query{Artist: strongArtist, Title: strongTitle})
	before := snapshot(t, c.strong, c.medium, c.complete)
	review := filepath.Join(t.TempDir(), reviewName)
	cfg := c.config()
	cfg.reviewPath = review
	code, out, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Errorf("exit %d, want %d: %s", code, exitOK, errOut)
	}
	wantUntouched(t, before)
	if strings.Contains(out, promptEnd) || !strings.Contains(out, msgNoStrong) {
		t.Errorf("want %q and no prompt:\n%s", msgNoStrong, out)
	}
	if len(openSheet(t, review).rows) != 1 {
		t.Error("the medium match was not written to the review file")
	}
}

// changingReader answers the prompt with a yes, and changes a file first: the
// file is rewritten while the prompt is open.
type changingReader struct {
	change func()
	answer io.Reader
}

func (r *changingReader) Read(p []byte) (int, error) {
	if r.change != nil {
		r.change()
		r.change = nil
	}
	return r.answer.Read(p)
}

func TestAFileChangedWhileThePromptWasOpenIsReportedAndLeftAlone(t *testing.T) {
	c, src := newCollection(t)
	var changed []byte
	stdin := &changingReader{answer: strings.NewReader("y\n"), change: func() {
		writeMP3(t, c.strong, strongArtist, "Another Track", Fields{Genre: GenericGenres[0]})
		changed = mustRead(t, c.strong)
	}}
	var o, e bytes.Buffer
	code := execute(context.Background(), c.config(), src, &o, &e, stdin)
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	if changed == nil || !bytes.Equal(mustRead(t, c.strong), changed) {
		t.Error("the file that changed was written to")
	}
	wantOnlyFile3(t, c.music, c.strong, c.medium, c.complete)
	want := errPrefix + filepath.Base(c.strong) + ": " + ReasonChanged
	if !oneLine(e.String(), want) {
		t.Errorf("stderr = %q; want one line %q", e.String(), want)
	}
	if !strings.Contains(o.String(), fmt.Sprintf(msgWritten, 0, 1)) || strings.Contains(o.String(), msgReload) {
		t.Errorf("stdout should count 0 of 1 written, and not ask for a reload:\n%s", o.String())
	}
}

func TestDryRunNeverCreatesTheReviewFile(t *testing.T) {
	c, src := newCollection(t)
	before := snapshot(t, c.strong, c.medium, c.complete)
	dir := t.TempDir()
	review := filepath.Join(dir, reviewName)
	cfg := c.config()
	cfg.dryRun, cfg.reviewPath, cfg.yes = true, review, true
	code, out, errOut := run(t, cfg, src, "y\n")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	wantUntouched(t, before)
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("the dry run left %v in the review file's folder (err %v)", left, err)
	}
	if !strings.Contains(out, fmt.Sprintf(msgReviewWouldWrite, 1, review)) || !strings.Contains(out, msgDryRun) {
		t.Errorf("stdout lacks %q or %q:\n%s", fmt.Sprintf(msgReviewWouldWrite, 1, review), msgDryRun, out)
	}
}

// reviewRound is a first run over newCollection that writes its strong match
// and puts its medium one in a review file. more, when given, adds to the
// collection first.
type reviewRound struct {
	collection
	src    *fakeSource
	cfg    config // of the run that applies the review: --review is set
	review string
}

func newReviewRound(t *testing.T, more func(c collection, src *fakeSource)) *reviewRound {
	t.Helper()
	c, src := newCollection(t)
	if more != nil {
		more(c, src)
	}
	r := &reviewRound{collection: c, src: src, review: filepath.Join(t.TempDir(), reviewName)}
	r.cfg = c.config()
	r.cfg.reviewPath = r.review
	first := r.cfg
	first.yes = true
	if code, out, errOut := run(t, first, src, ""); code != exitOK {
		t.Fatalf("the first run: exit %d\n%s\n%s", code, out, errOut)
	}
	wantTags(t, c.strong, strongNew)
	wantTags(t, c.medium, Fields{})
	return r
}

// edit changes the review file the way a person would, and saves it.
func (r *reviewRound) edit(t *testing.T, change func(s *sheet)) {
	t.Helper()
	s := openSheet(t, r.review)
	change(s)
	s.save(t, r.review)
}

// rowOf is the row of the sheet that is for the file at path.
func rowOf(t *testing.T, s *sheet, path string) int {
	t.Helper()
	for i := range s.rows {
		if s.get(t, i, colPath) == path {
			return i
		}
	}
	t.Fatalf("no row for %s", path)
	return -1
}

func TestAReviewFileIsWrittenFilledInAndApplied(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	before := snapshot(t, r.strong, r.complete, r.xml, r.review)
	calls := r.src.calls
	cfg := r.cfg
	cfg.yes = true
	code, out, errOut := run(t, cfg, r.src, "")
	if code != exitOK {
		t.Fatalf("exit %d:\n%s\n%s", code, out, errOut)
	}
	wantTags(t, r.medium, mediumNew)
	wantUntouched(t, before) // the review file among them: it is not removed or changed
	if r.src.calls != calls {
		t.Errorf("applying the review made %d lookups", r.src.calls-calls)
	}
	// Rows as they were proposed need no prompt under --yes.
	if strings.Contains(out, promptEnd) || strings.Contains(out, markEdited) {
		t.Errorf("want no prompt and no row marked %q:\n%s", markEdited, out)
	}
	row := lineWith(out, filepath.Base(r.medium))
	if !strings.Contains(row, arrow+" "+mediumNew.Genre) || !strings.Contains(row, arrow+" "+mediumNew.Year) {
		t.Errorf("the row to write is not shown with its values: %q\n%s", row, out)
	}
	for _, want := range []string{fmt.Sprintf(msgReviewCounts, 1, 0, 0), fmt.Sprintf(msgWritten, 1, 1), msgReload, msgReviewUsed} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

// Without --yes the rows are shown and asked about like any other write.
func TestApplyingAReviewAsksFirst(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	before := snapshot(t, r.medium)
	code, out, _ := run(t, r.cfg, r.src, "n\n")
	if code != exitStopped || !strings.Contains(out, promptEnd) || !strings.Contains(out, msgNothingWritten) {
		t.Errorf("exit %d; want the prompt declined:\n%s", code, out)
	}
	wantUntouched(t, before)
	if strings.Contains(out, msgEditedNeedCount) {
		t.Errorf("no row was edited, but stdout says %q", msgEditedNeedCount)
	}
	if code, _, errOut := run(t, r.cfg, r.src, "y\n"); code != exitOK {
		t.Fatalf("exit %d after a yes: %s", code, errOut)
	}
	wantTags(t, r.medium, mediumNew)
}

// Run itself: with a review file to apply there is nothing to look up, so no
// token is asked for and no cache is opened or made.
func TestApplyingAReviewNeedsNoTokenAndNoCache(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	t.Setenv(TokenEnv, "") // restored when the test ends
	if err := os.Unsetenv(TokenEnv); err != nil {
		t.Fatal(err)
	}
	// A cache that would stop a run that opened it.
	corrupt := filepath.Join(t.TempDir(), cacheFileName)
	writeRaw(t, corrupt, []byte("not json"))
	args := []string{"--xml", r.xml, "--music", r.music, "--" + flagReview, r.review}

	var o, e bytes.Buffer
	before := snapshot(t, r.medium, corrupt)
	if code := Run(append([]string{"--dry-run", "--cache", corrupt}, args...), &o, &e, strings.NewReader("")); code != exitOK {
		t.Fatalf("dry run: exit %d: %s", code, e.String())
	}
	wantUntouched(t, before)
	if !strings.Contains(o.String(), msgDryRun) || !strings.Contains(o.String(), filepath.Base(r.medium)) {
		t.Errorf("the dry run did not show the row:\n%s", o.String())
	}

	o.Reset()
	e.Reset()
	if code := Run(append([]string{"--yes", "--cache", corrupt}, args...), &o, &e, strings.NewReader("")); code != exitOK {
		t.Fatalf("exit %d: %s", code, e.String())
	}
	wantTags(t, r.medium, mediumNew)
	if _, err := os.Stat(filepath.Join(filepath.Dir(r.xml), cacheFileName)); !os.IsNotExist(err) {
		t.Errorf("a cache was made next to the XML (err %v)", err)
	}
	if strings.Contains(e.String(), TokenEnv) {
		t.Errorf("stderr asks for the token: %q", e.String())
	}
}

// Without a review file to apply, the same command line still needs the token.
func TestARunThatLooksUpStillNeedsTheToken(t *testing.T) {
	c, _ := newCollection(t)
	t.Setenv(TokenEnv, "")
	var o, e bytes.Buffer
	args := []string{"--xml", c.xml, "--music", c.music, "--" + flagReview, filepath.Join(t.TempDir(), reviewName)}
	if code := Run(args, &o, &e, strings.NewReader("")); code != exitStopped || !strings.Contains(e.String(), TokenEnv) {
		t.Errorf("exit %d, stderr %q", code, e.String())
	}
}

// editedRound is a review round whose one row is accepted with its genre
// changed to genre. offered are the release's styles, the proposed one first.
func editedRound(t *testing.T, genre string, offered ...string) *reviewRound {
	t.Helper()
	r := newReviewRound(t, func(c collection, src *fakeSource) {
		if len(offered) > 0 {
			q := Query{Artist: mediumArtist, Title: mediumTitle}
			src.results[q][0].Styles = offered
		}
	})
	r.edit(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewGenre, genre)
	})
	return r
}

// An edited row is never written on --yes alone, nor on a y: a column that
// moved in the spreadsheet shows as edited rows, and what stands in its way is
// a question that only the number of those rows answers. A y already waiting
// on stdin (typed ahead, or piped in) is not that.
func TestAnEditedRowIsNotWrittenUnlessItsCountIsTyped(t *testing.T) {
	for _, yes := range []bool{true, false} {
		for _, answer := range []string{"", "n\n", "y\n", "yes\n", "2\n", "0\n", "1", "1 1\n", "-1\n", "+1\n", "01\n"} {
			r := editedRound(t, "Acid")
			before := snapshot(t, r.medium, r.review)
			cfg := r.cfg
			cfg.yes = yes
			code, out, _ := run(t, cfg, r.src, answer)
			if code != exitStopped {
				t.Errorf("--yes %v, answer %q: exit %d, want %d", yes, answer, code, exitStopped)
			}
			wantUntouched(t, before)
			for _, want := range []string{fmt.Sprintf(msgConfirmEdited, fileCount(1), 1, 1), msgNothingWritten, msgEditedNeedCount} {
				if !strings.Contains(out, want) {
					t.Errorf("--yes %v, answer %q: stdout lacks %q:\n%s", yes, answer, want, out)
				}
			}
			if strings.Contains(out, promptEnd) {
				t.Errorf("--yes %v, answer %q: an edited row was asked about with a yes-or-no question:\n%s", yes, answer, out)
			}
		}
	}
}

func TestAnEditedRowIsWrittenAfterItsCountAndMarkedInTheTable(t *testing.T) {
	for _, yes := range []bool{true, false} {
		r := editedRound(t, "Acid")
		cfg := r.cfg
		cfg.yes = yes
		code, out, errOut := run(t, cfg, r.src, " 1 \n")
		if code != exitOK {
			t.Fatalf("--yes %v: exit %d:\n%s\n%s", yes, code, out, errOut)
		}
		wantTags(t, r.medium, Fields{Genre: "Acid", Year: mediumNew.Year})
		// The row says what will be written, what was proposed, and that the
		// genre is not one the release offered; all of it before the question.
		row := lineWith(out, filepath.Base(r.medium))
		for _, want := range []string{arrow + " Acid", mediumNew.Genre, markEdited, markNotOffered} {
			if !strings.Contains(row, want) {
				t.Errorf("--yes %v: the row lacks %q: %q", yes, want, row)
			}
		}
		counts, question := fmt.Sprintf(msgReviewCounts, 1, 1, 1), fmt.Sprintf(msgConfirmEdited, fileCount(1), 1, 1)
		if at := strings.Index(out, counts); at < 0 || strings.Index(out, question) < at || at < strings.Index(out, row) {
			t.Errorf("--yes %v: want the row, then %q, then %q:\n%s", yes, counts, question, out)
		}
	}
}

// With two edited rows the number to type is 2, and the 1 that would have
// answered for one row does not.
func TestTheCountToTypeIsTheNumberOfEditedRows(t *testing.T) {
	for answer, written := range map[string]bool{"1\n": false, "2\n": true, "3\n": false} {
		var second string
		r := newReviewRound(t, func(c collection, src *fakeSource) {
			second = c.add(t, src, "second.mp3", mediumArtist, "Second Track",
				Candidate{Artist: mediumArtist + " Tribute", Styles: []string{"House"}, Year: 2002})
		})
		r.edit(t, func(s *sheet) {
			for i := range s.rows {
				accept(t, s, i)
				s.set(t, i, colNewGenre, "Acid")
			}
		})
		before := snapshot(t, r.medium, second)
		code, out, _ := run(t, r.cfg, r.src, answer)
		if !strings.Contains(out, fmt.Sprintf(msgConfirmEdited, fileCount(2), 2, 2)) {
			t.Errorf("answer %q: the question does not ask for 2:\n%s", answer, out)
		}
		if written {
			if code != exitOK {
				t.Errorf("answer %q: exit %d", answer, code)
			}
			wantTags(t, r.medium, Fields{Genre: "Acid", Year: mediumNew.Year})
			wantTags(t, second, Fields{Genre: "Acid", Year: "2002"})
		} else {
			if code != exitStopped {
				t.Errorf("answer %q: exit %d, want %d", answer, code, exitStopped)
			}
			wantUntouched(t, before)
		}
	}
}

// A genre changed to another style of the same release is edited, and shown
// so, but is not remarked on as one from nowhere.
func TestAGenreChangedToAnotherStyleOnOfferIsEditedOnly(t *testing.T) {
	r := editedRound(t, "Acid", mediumNew.Genre, "Acid")
	code, out, errOut := run(t, r.cfg, r.src, "1\n")
	if code != exitOK {
		t.Fatalf("exit %d:\n%s\n%s", code, out, errOut)
	}
	wantTags(t, r.medium, Fields{Genre: "Acid", Year: mediumNew.Year})
	row := lineWith(out, filepath.Base(r.medium))
	if !strings.Contains(row, markEdited) || strings.Contains(out, markNotOffered) || !strings.Contains(out, fmt.Sprintf(msgReviewCounts, 1, 1, 0)) {
		t.Errorf("want the row marked %q and nothing marked %q:\n%s", markEdited, markNotOffered, out)
	}
}

// A blanked value is an edit too, and is not written.
func TestABlankedValueIsShownAsAnEditAndNotWritten(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewYear, "")
	})
	code, out, errOut := run(t, r.cfg, r.src, "1\n")
	if code != exitOK {
		t.Fatalf("exit %d:\n%s\n%s", code, out, errOut)
	}
	wantTags(t, r.medium, Fields{Genre: mediumNew.Genre})
	row := lineWith(out, filepath.Base(r.medium))
	if !strings.Contains(row, markEdited) || !strings.Contains(row, mediumNew.Year) || strings.Contains(row, arrow+" "+mediumNew.Year) {
		t.Errorf("want the row marked %q, naming the year %s that was proposed and is not written: %q", markEdited, mediumNew.Year, row)
	}
}

// What the file says is printed safely, whatever it holds.
func TestTextFromTheReviewFileIsPrintedSafely(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) {
		s.set(t, 0, colDecision, "x\x1b[31m\ty\u202e")
		s.set(t, 0, colTrack, "evil\x1b[2Jna\nme\u2028\u200b")
	})
	code, out, errOut := run(t, r.cfg, r.src, "")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	wantPrintable(t, out, errOut)
	if problem := lineWith(out, ProblemDecision); !strings.Contains(problem, "evil") || !strings.Contains(problem, "me") {
		t.Errorf("the row's name is not on the line of its problem: a line break got through:\n%s", out)
	}
	if !strings.Contains(out, ProblemDecision) {
		t.Errorf("stdout lacks the row's problem:\n%s", out)
	}
}

func TestARowForAFileOutsideTheMusicFolderIsNotApplied(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	before := snapshot(t, r.medium)
	// The same library, asked about another music folder.
	cfg := r.cfg
	cfg.musicDir, cfg.yes = t.TempDir(), true
	code, out, _ := run(t, cfg, r.src, "y\n")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	wantUntouched(t, before)
	if !strings.Contains(out, headingRowProblems) || !strings.Contains(lineWith(out, ProblemOutsideMusic), fmt.Sprintf(rowLabel, 2)) {
		t.Errorf("stdout lacks the second row with %q under %q:\n%s", ProblemOutsideMusic, headingRowProblems, out)
	}
	if strings.Contains(out, promptEnd) {
		t.Errorf("there is nothing to write, but the run asked:\n%s", out)
	}
}

func TestARowForAFileThatIsNotInTheLibraryIsNotApplied(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	before := snapshot(t, r.medium)
	// The track has been removed from the library since.
	writeRaw(t, r.xml, []byte(`<DJ_PLAYLISTS><COLLECTION Entries="1">`+
		trackXML("1", r.strong, GenericGenres[0], "", 0)+`</COLLECTION></DJ_PLAYLISTS>`))
	cfg := r.cfg
	cfg.yes = true
	code, out, _ := run(t, cfg, r.src, "y\n")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	wantUntouched(t, before)
	if !strings.Contains(lineWith(out, ProblemNotInLibrary), filepath.Base(r.medium)) {
		t.Errorf("stdout lacks the row with %q:\n%s", ProblemNotInLibrary, out)
	}
}

// The owner gave the track a genre in rekordbox after the review file was
// written: the row's genre must not go over it.
func TestARowIsHeldToTheLibraryAsItIsNow(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	before := snapshot(t, r.medium)
	const chosen = "Minimal"
	writeRaw(t, r.xml, []byte(`<DJ_PLAYLISTS><COLLECTION Entries="2">`+
		trackXML("1", r.strong, GenericGenres[0], "", 0)+
		trackXML("2", r.medium, chosen, "", 0)+`</COLLECTION></DJ_PLAYLISTS>`))
	cfg := r.cfg
	cfg.yes = true
	code, out, _ := run(t, cfg, r.src, "y\n")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	wantUntouched(t, before)
	problem := lineWith(out, ProblemWriteRule)
	if !strings.Contains(problem, chosen) || !strings.Contains(problem, filepath.Base(r.medium)) {
		t.Errorf("stdout lacks the row with %q and the genre kept:\n%s", ProblemWriteRule, out)
	}
}

// Two medium matches: one row marked with something that is no decision, the
// other accepted. The good row is written and the exit code tells of the other.
func TestARowWithAProblemDoesNotStopTheGoodRows(t *testing.T) {
	var second string
	r := newReviewRound(t, func(c collection, src *fakeSource) {
		second = c.add(t, src, "second.mp3", mediumArtist, "Second Track",
			Candidate{Artist: mediumArtist + " Tribute", Styles: []string{"House"}, Year: 2002})
	})
	r.edit(t, func(s *sheet) {
		if len(s.rows) != 2 {
			t.Fatalf("test is broken: %d rows in the review file, want 2", len(s.rows))
		}
		accept(t, s, rowOf(t, s, second))
		s.set(t, rowOf(t, s, r.medium), colDecision, "x")
	})
	before := snapshot(t, r.medium)
	cfg := r.cfg
	cfg.yes = true
	code, out, errOut := run(t, cfg, r.src, "")
	if code != exitPartial {
		t.Errorf("exit %d, want %d:\n%s\n%s", code, exitPartial, out, errOut)
	}
	wantTags(t, second, Fields{Genre: "House", Year: "2002"})
	wantUntouched(t, before)
	problem := lineWith(out, ProblemDecision)
	if !strings.Contains(problem, fmt.Sprintf(rowLabel, 2+rowOf(t, openSheet(t, r.review), r.medium))) || !strings.Contains(problem, filepath.Base(r.medium)) {
		t.Errorf("stdout lacks the problem row, with its number and name:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf(msgWritten, 1, 1)) {
		t.Errorf("stdout lacks %q:\n%s", fmt.Sprintf(msgWritten, 1, 1), out)
	}
}

func TestAFileChangedSinceTheReviewWasWrittenIsNotWritten(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	writeMP3(t, r.medium, mediumArtist, "Another Track", Fields{})
	before := snapshot(t, r.medium)
	cfg := r.cfg
	cfg.yes = true
	code, out, _ := run(t, cfg, r.src, "y\n")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	wantUntouched(t, before)
	if !strings.Contains(out, headingRefused) || !strings.Contains(out, filepath.Base(r.medium)+": "+ReasonChanged) {
		t.Errorf("stdout lacks the file with %q under %q:\n%s", ReasonChanged, headingRefused, out)
	}
}

// An applied review file is finished with: its rows are for files as they
// were before it was applied.
func TestAReviewFileAppliedTwiceWritesNothingTheSecondTime(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	cfg := r.cfg
	cfg.yes = true
	if code, _, errOut := run(t, cfg, r.src, ""); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	before := snapshot(t, r.strong, r.medium, r.complete, r.review)
	code, out, _ := run(t, cfg, r.src, "y\n")
	if code != exitPartial {
		t.Errorf("the second time: exit %d, want %d", code, exitPartial)
	}
	wantUntouched(t, before)
	if !strings.Contains(out, filepath.Base(r.medium)+": "+ReasonChanged) || strings.Contains(out, fmt.Sprintf(msgWritten, 1, 1)) {
		t.Errorf("want the row refused with %q and nothing written:\n%s", ReasonChanged, out)
	}
}

func TestDryRunWithAFilledInReviewShowsTheRowsAndWritesNothing(t *testing.T) {
	r := editedRound(t, "Acid")
	before := snapshot(t, r.strong, r.medium, r.complete, r.xml, r.review)
	calls := r.src.calls
	cfg := r.cfg
	cfg.dryRun, cfg.yes = true, true
	code, out, errOut := run(t, cfg, r.src, "y\n")
	if code != exitOK {
		t.Fatalf("exit %d:\n%s\n%s", code, out, errOut)
	}
	wantUntouched(t, before)
	if r.src.calls != calls {
		t.Errorf("the dry run made %d lookups", r.src.calls-calls)
	}
	row := lineWith(out, filepath.Base(r.medium))
	if !strings.Contains(row, arrow+" Acid") || !strings.Contains(row, markEdited) || !strings.Contains(out, fmt.Sprintf(msgReviewCounts, 1, 1, 1)) {
		t.Errorf("the dry run does not show what would be written:\n%s", out)
	}
	if strings.Contains(out, promptEnd) || !strings.HasSuffix(strings.TrimSpace(out), msgDryRun) {
		t.Errorf("want no prompt, and %q last:\n%s", msgDryRun, out)
	}
}

// A file that is no review file stops the run; it is never taken for an
// empty one, and never written over.
func TestAReviewFileThatCannotBeReadStopsTheRun(t *testing.T) {
	c, src := newCollection(t)
	review := filepath.Join(t.TempDir(), reviewName)
	writeRaw(t, review, []byte("a shopping list\n"))
	before := snapshot(t, c.strong, c.medium, review)
	cfg := c.config()
	cfg.reviewPath, cfg.yes = review, true
	code, _, errOut := run(t, cfg, src, "y\n")
	if code != exitStopped || src.calls != 0 || !oneLine(errOut, ErrReviewColumns.Error()) {
		t.Errorf("exit %d after %d lookups, stderr %q; want the run stopped over %q", code, src.calls, errOut, ErrReviewColumns)
	}
	wantUntouched(t, before)
}

// A review file with no row marked says so and writes nothing.
func TestAReviewFileWithNothingMarkedWritesNothing(t *testing.T) {
	r := newReviewRound(t, nil)
	before := snapshot(t, r.medium)
	cfg := r.cfg
	cfg.yes = true
	code, out, errOut := run(t, cfg, r.src, "")
	if code != exitOK {
		t.Errorf("exit %d: %s", code, errOut)
	}
	wantUntouched(t, before)
	if !strings.Contains(out, msgNoRows) || !strings.Contains(out, colDecision) || strings.Contains(out, promptEnd) {
		t.Errorf("want %q, how to mark a row, and no prompt:\n%s", msgNoRows, out)
	}
}

// cancelOn is a stderr that cancels the run when a line with trigger passes:
// Ctrl-C pressed the moment that line appears.
type cancelOn struct {
	bytes.Buffer
	trigger string
	cancel  context.CancelFunc
}

func (w *cancelOn) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.trigger) {
		w.cancel()
	}
	return w.Buffer.Write(p)
}

func TestAnInterruptStopsTheWritingBetweenFiles(t *testing.T) {
	c, src := newCollection(t)
	second := c.add(t, src, "strong2.mp3", "Second Artist", "Second Track",
		Candidate{Artist: "Second Artist", Styles: []string{"Disco"}})
	before := snapshot(t, second, c.medium)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := c.config()
	cfg.yes, cfg.verbose = true, true
	var o bytes.Buffer
	e := &cancelOn{trigger: statusWritten, cancel: cancel}
	code := execute(ctx, cfg, src, &o, e, strings.NewReader(""))
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	wantTags(t, c.strong, strongNew) // the file in hand was finished
	wantUntouched(t, before)
	wantOnlyFile3(t, c.music, c.strong, c.medium, c.complete, second)
	if !strings.Contains(o.String(), fmt.Sprintf(msgWritten, 1, 2)) || !strings.Contains(o.String(), msgReload) {
		t.Errorf("stdout does not say that 1 of 2 was written:\n%s", o.String())
	}
	if m := messages(e.String()); len(m) != 1 || !strings.Contains(m[0], msgApplyInterrupted) || strings.Contains(m[0], msgApplyNotStarted) {
		t.Errorf("stderr = %q; want one line with %q", e.String(), msgApplyInterrupted)
	}
}

// An interrupt before the answer: a yes that comes after it writes nothing.
func TestAnInterruptBeforeTheWritingStartsWritesNothing(t *testing.T) {
	c, src := newCollection(t)
	before := snapshot(t, c.strong, c.medium)
	ctx, cancel := context.WithCancel(context.Background())
	stdin := &changingReader{answer: strings.NewReader("y\n"), change: cancel}
	var o, e bytes.Buffer
	if code := execute(ctx, c.config(), src, &o, &e, stdin); code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	wantUntouched(t, before)
	if !strings.Contains(o.String(), fmt.Sprintf(msgWritten, 0, 1)) || !oneLine(e.String(), msgApplyNotStarted) || strings.Contains(e.String(), msgApplyInterrupted) {
		t.Errorf("want 0 of 1 written and %q, not %q:\n%s\n%s", msgApplyNotStarted, msgApplyInterrupted, o.String(), e.String())
	}
}

func TestApplyContextStopsBeforeTheNextFile(t *testing.T) {
	var entries []Entry
	for range 3 {
		path := filepath.Join(t.TempDir(), "t.mp3")
		writeMP3(t, path, testArtist, testTitle, Fields{})
		entries = append(entries, entryFor(t, path, Fields{Genre: "Deep House"}))
	}
	before := snapshot(t, entries[1].Path, entries[2].Path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen []string
	res, err := ApplyContext(ctx, entries, func(done int, e Entry, reason string) {
		seen = append(seen, fmt.Sprint(done, e.Path, reason))
		cancel()
	})
	if err != context.Canceled || res.Written != 1 || len(res.Failures) != 0 {
		t.Fatalf("result %+v, err %v; want one file written and the context's error", res, err)
	}
	if want := []string{fmt.Sprint(1, entries[0].Path, "")}; fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("reported %v, want %v", seen, want)
	}
	wantTags(t, entries[0].Path, Fields{Genre: "Deep House"})
	wantUntouched(t, before)

	// A failure is reported with its reason, and the rest goes on.
	entries[1].Planned = FileState{}
	seen = nil
	res, err = ApplyContext(context.Background(), entries[1:], func(done int, e Entry, reason string) {
		seen = append(seen, fmt.Sprint(done, reason))
	})
	if err != nil || res.Written != 1 || len(res.Failures) != 1 {
		t.Fatalf("result %+v, err %v", res, err)
	}
	if want := []string{fmt.Sprint(1, ReasonNoIdentity), fmt.Sprint(2, "")}; fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("reported %v, want %v", seen, want)
	}
}

// EntryRefusal is every check Apply makes before it writes, and writes nothing.
func TestEntryRefusalSaysWhatApplyWouldRefuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	good := entryFor(t, path, Fields{Genre: "Deep House"})
	before := snapshot(t, path)
	if got := EntryRefusal(good); got != "" {
		t.Errorf("an entry Apply would write is refused: %q", got)
	}
	noState, badValue, nothing := good, good, good
	noState.Planned = FileState{}
	badValue.New = Fields{Year: "20155"}
	nothing.New = Fields{}
	other := good
	other.File.Genre = "Techno"
	for want, e := range map[string]Entry{
		ReasonNoIdentity: noState, ReasonInvalidValue: badValue, ReasonNothingToWrite: nothing, ReasonChanged: other,
	} {
		if got := EntryRefusal(e); got != want && !strings.HasPrefix(got, want+": ") {
			t.Errorf("EntryRefusal = %q, want %q", got, want)
		}
		wantRefused(t, e, want, path, before[path])
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if got := EntryRefusal(good); got != ReasonReadOnly || got != WriteRefusal(path) {
		t.Errorf("EntryRefusal = %q, WriteRefusal = %q; want both %q", got, WriteRefusal(path), ReasonReadOnly)
	}
	wantUntouched(t, before)
}

func TestTheReviewFlag(t *testing.T) {
	var e bytes.Buffer
	if cfg, _, ok := parseFlags(nil, &e); !ok || cfg.reviewPath != "" {
		t.Errorf("without the flag: ok %v, review %q; want none", ok, cfg.reviewPath)
	}
	if cfg, _, ok := parseFlags([]string{"--" + flagReview, reviewName}, &e); !ok || cfg.reviewPath != reviewName {
		t.Errorf("with --%s: ok %v, review %q (stderr %q)", flagReview, ok, cfg.reviewPath, e.String())
	}
	e.Reset()
	parseFlags([]string{"--help"}, &e)
	for _, want := range []string{"-" + flagReview, colDecision, DecisionAccept} {
		if !strings.Contains(e.String(), want) {
			t.Errorf("the help lacks %q:\n%s", want, e.String())
		}
	}
}

// wantPrintable fails the test when an output holds a character that could
// move the cursor, change the order text is shown in, or not be seen: a
// control character other than the line's own end, or one of the Unicode
// format and separator characters.
func wantPrintable(t *testing.T, outputs ...string) {
	t.Helper()
	for _, s := range outputs {
		bad := func(r rune) bool {
			return r != '\n' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp))
		}
		if strings.ContainsFunc(s, bad) {
			t.Errorf("the output carries characters that are not safe to print: %q", s)
		}
	}
}

func TestCellReplacesWhatCannotBeSeen(t *testing.T) {
	for _, hidden := range []string{"\u202e", "\u200b", "\u2028", "\u2029", "\ufeff", "\u00ad", "\u2066"} {
		got := cell("a" + hidden + "b")
		if want := "a" + string(cellReplacement) + "b"; got != want {
			t.Errorf("cell(a %U b) = %q, want %q", []rune(hidden)[0], got, want)
		}
	}
	// A control character is a space, as it was, and everything else itself.
	if got, want := cell("a\tb\x1bc d\u00e9\u4e2d"), "a b c d\u00e9\u4e2d"; got != want {
		t.Errorf("cell = %q, want %q", got, want)
	}
	wantPrintable(t, string(cellReplacement))
}

// Two files whose names start alike, in one folder, with their genres the
// wrong way round in the review file: the table must tell the two apart, or
// the owner cannot see which file gets which genre.
func TestTheReviewTableShowsEveryFileNameWhole(t *testing.T) {
	start := strings.Repeat("a long name ", 2*maxTrackWidth/len("a long name "))
	nameA, nameB := start+"A.mp3", start+"B.mp3"
	var a, b string
	r := newReviewRound(t, func(c collection, src *fakeSource) {
		a = c.add(t, src, nameA, mediumArtist, "Track A", Candidate{Artist: mediumArtist + " Tribute", Styles: []string{"House"}})
		b = c.add(t, src, nameB, mediumArtist, "Track B", Candidate{Artist: mediumArtist + " Tribute", Styles: []string{"Disco"}})
	})
	r.edit(t, func(s *sheet) {
		ra, rb := rowOf(t, s, a), rowOf(t, s, b)
		accept(t, s, ra)
		accept(t, s, rb)
		ga, gb := s.get(t, ra, colNewGenre), s.get(t, rb, colNewGenre)
		s.set(t, ra, colNewGenre, gb)
		s.set(t, rb, colNewGenre, ga)
	})
	cfg := r.cfg
	cfg.dryRun = true
	_, out, _ := run(t, cfg, r.src, "")
	rowA, rowB := lineWith(out, arrow+" Disco"), lineWith(out, arrow+" House")
	if !strings.Contains(rowA, nameA) || !strings.Contains(rowB, nameB) || strings.Contains(rowA, nameB) || strings.Contains(rowB, nameA) {
		t.Errorf("want each row to name its own file whole:\n%s", out)
	}
	if strings.Contains(rowA, ellipsis) || strings.Contains(rowB, ellipsis) {
		t.Errorf("a file name was cut:\n%s", out)
	}
}

// A y typed on a pipe is still an answer to the plain question: only a
// terminal's pending input is discarded before it is asked.
func TestInputThatIsNotATerminalIsNotDiscarded(t *testing.T) {
	c, src := newCollection(t)
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	if _, err := wr.WriteString("y\n"); err != nil {
		t.Fatal(err)
	}
	wr.Close()
	var o, e bytes.Buffer
	if code := execute(context.Background(), c.config(), src, &o, &e, rd); code != exitOK {
		t.Fatalf("exit %d: %s", code, e.String())
	}
	wantTags(t, c.strong, strongNew)
}

// A medium match whose file the write step refuses is listed, still goes to
// the review file, and the run says how many such rows the file holds. The
// row cannot be applied while the cause stands, and can once it is gone: the
// file's content and modification time are what the row is held to, and
// making a file writable changes neither.
func TestARefusedMediumMatchGoesToTheReviewFileAndIsAppliedOnceTheCauseIsGone(t *testing.T) {
	c, src := newCollection(t)
	if err := os.Chmod(c.medium, 0o444); err != nil {
		t.Fatal(err)
	}
	r := &reviewRound{collection: c, src: src, review: filepath.Join(t.TempDir(), reviewName)}
	r.cfg = c.config()
	r.cfg.reviewPath, r.cfg.yes = r.review, true
	code, out, errOut := run(t, r.cfg, src, "")
	if code != exitOK {
		t.Errorf("exit %d, want %d (only a refused strong match changes it): %s", code, exitOK, errOut)
	}
	listed := listIndent + filepath.Base(c.medium) + ": " + ReasonReadOnly
	if !strings.Contains(out, listed) || !strings.Contains(out, fmt.Sprintf(msgReviewRefusedRows, 1)) {
		t.Errorf("stdout lacks %q or %q:\n%s", listed, fmt.Sprintf(msgReviewRefusedRows, 1), out)
	}
	r.edit(t, func(s *sheet) { accept(t, s, rowOf(t, s, c.medium)) })

	before := snapshot(t, c.medium)
	code, out, _ = run(t, r.cfg, src, "")
	if code != exitPartial || !strings.Contains(out, filepath.Base(c.medium)+": "+ReasonReadOnly) {
		t.Errorf("while read-only: exit %d, want %d and the row listed:\n%s", code, exitPartial, out)
	}
	wantUntouched(t, before)

	if err := os.Chmod(c.medium, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := run(t, r.cfg, src, ""); code != exitOK {
		t.Fatalf("once writable: exit %d\n%s\n%s", code, out, errOut)
	}
	wantTags(t, c.medium, mediumNew)
}

// A run with no refused medium match says nothing of such rows.
func TestWithNoRefusedMediumMatchTheReviewFileIsNotRemarkedOn(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.reviewPath, cfg.yes = filepath.Join(t.TempDir(), reviewName), true
	_, out, _ := run(t, cfg, src, "")
	if strings.Contains(out, fmt.Sprintf(msgReviewRefusedRows, 0)) {
		t.Errorf("stdout counts refused rows where there are none:\n%s", out)
	}
}

// A medium match that cannot go in the review file is listed, and the exit
// code says that not everything went through, in the dry run as well.
func TestAMatchLeftOutOfTheReviewFileIsListedAndCounts(t *testing.T) {
	for _, dryRun := range []bool{true, false} {
		c, src := newCollection(t)
		// Its other styles hold a line break, which a CSV does not give back.
		src.results[Query{Artist: mediumArtist, Title: mediumTitle}][0].Styles = []string{"Techno", "Ac\nid"}
		cfg := c.config()
		cfg.reviewPath, cfg.yes, cfg.dryRun = filepath.Join(t.TempDir(), reviewName), true, dryRun
		code, out, errOut := run(t, cfg, src, "")
		if code != exitPartial {
			t.Errorf("dry run %v: exit %d, want %d: %s", dryRun, code, exitPartial, errOut)
		}
		if !strings.Contains(out, headingLeftOut) || !strings.Contains(lineWith(out, ProblemLineBreak), filepath.Base(c.medium)) {
			t.Errorf("dry run %v: stdout lacks the match under %q:\n%s", dryRun, headingLeftOut, out)
		}
		if _, err := os.Lstat(cfg.reviewPath); !os.IsNotExist(err) {
			t.Errorf("dry run %v: a review file was made for no row (err %v)", dryRun, err)
		}
		if !dryRun {
			wantTags(t, c.strong, strongNew) // the strong match is not held up by it
		}
	}
}

// The review file is written, but the name it was first written under could
// not be removed: said, and the exit code tells of it.
func TestAFileLeftBesideTheReviewFileIsSaidAndCounts(t *testing.T) {
	c, src := newCollection(t)
	defer func(old func(string) error) { removeTemp = old }(removeTemp)
	removeTemp = func(string) error { return syscall.EIO }
	cfg := c.config()
	cfg.reviewPath, cfg.yes = filepath.Join(t.TempDir(), reviewName), true
	code, out, errOut := run(t, cfg, src, "")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	if !oneLine(errOut, ErrReviewTempLeft.Error()) || !strings.Contains(out, fmt.Sprintf(msgReviewWritten, 1, cfg.reviewPath)) {
		t.Errorf("want %q on stderr and the review file counted:\n%s\n%s", ErrReviewTempLeft, out, errOut)
	}
	wantTags(t, c.strong, strongNew)
	if len(openSheet(t, cfg.reviewPath).rows) != 1 {
		t.Error("the review file does not hold its row")
	}
}

// --music spelled in another case is the same folder to the selection, and
// must be to the names shown and to the review file's track column.
func TestTracksAreNamedFromTheMusicFolderDownHoweverItIsSpelled(t *testing.T) {
	if got, want := relativeTo(filepath.FromSlash("/Music/DJ/Disco/A Track.mp3"), filepath.FromSlash("/music/dj")), filepath.FromSlash("Disco/A Track.mp3"); got != want {
		t.Errorf("relativeTo = %q, want %q", got, want)
	}
	for _, outside := range [][2]string{{"/music/dj", "/music/dj"}, {"/music/djs/a.mp3", "/music/dj"}, {"/music/a.mp3", "/music/dj"}, {"/music/dj/a.mp3", ""}} {
		if got := relativeTo(filepath.FromSlash(outside[0]), filepath.FromSlash(outside[1])); got != "" {
			t.Errorf("relativeTo(%q, %q) = %q, want none", outside[0], outside[1], got)
		}
	}

	c, src := newCollection(t)
	if err := os.Chmod(c.strong, 0o444); err != nil {
		t.Fatal(err)
	}
	cfg := c.config()
	cfg.musicDir = filepath.Join(filepath.Dir(c.music), strings.ToUpper(filepath.Base(c.music)))
	cfg.reviewPath, cfg.yes = filepath.Join(t.TempDir(), reviewName), true
	code, out, errOut := run(t, cfg, src, "")
	if code != exitPartial {
		t.Fatalf("exit %d, want %d: %s", code, exitPartial, errOut)
	}
	if !strings.Contains(out, listIndent+filepath.Base(c.strong)+": "+ReasonReadOnly) || strings.Contains(out, filepath.Dir(c.music)) {
		t.Errorf("want the file named from the music folder down, and the folder nowhere:\n%s", out)
	}
	if got := openSheet(t, cfg.reviewPath).get(t, 0, colTrack); got != filepath.Base(c.medium) {
		t.Errorf("the review file's %s column = %q, want %q", colTrack, got, filepath.Base(c.medium))
	}
}

// The library's tracks are under one path and --music is another way to the
// same folder: nothing matches, and the run says why instead of "0 tracks".
func TestAMusicFolderThatHoldsNoneOfTheLibrarysTracksIsRemarkedOn(t *testing.T) {
	c, src := newCollection(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(c.music, link); err != nil {
		t.Skip("no symbolic links here: ", err)
	}
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.config()
	cfg.musicDir, cfg.dryRun = link, true
	_, out, errOut := run(t, cfg, src, "")
	said := fmt.Sprintf(msgNoneUnderMusic, 3, link)
	if src.calls != 0 || !oneLine(errOut, said) || !strings.Contains(errOut, fmt.Sprintf(msgMusicResolves, resolved)) {
		t.Errorf("after %d lookups stderr = %q; want one line with %q and where the link leads, %s\n%s", src.calls, errOut, said, resolved, out)
	}
	// Applying a review file says the same.
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	cfg = r.cfg
	cfg.musicDir = link
	if _, _, errOut := run(t, cfg, r.src, ""); !strings.Contains(errOut, fmt.Sprintf(msgNoneUnderMusic, 3, link)) {
		t.Errorf("applying a review: stderr = %q; want %q", errOut, fmt.Sprintf(msgNoneUnderMusic, 3, link))
	}
	// A music folder that holds the tracks is not remarked on.
	cfg = c.config()
	cfg.dryRun = true
	if _, _, errOut := run(t, cfg, src, ""); len(messages(errOut)) != 0 {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestANegativeLimitIsAUsageError(t *testing.T) {
	var e bytes.Buffer
	if _, code, ok := parseFlags([]string{"--" + flagLimit, "-1"}, &e); ok || code != exitStopped || !strings.Contains(e.String(), "-"+flagLimit) {
		t.Errorf("ok %v, exit %d, stderr %q; want a usage error naming the flag", ok, code, e.String())
	}
	if _, _, ok := parseFlags([]string{"--" + flagLimit, "0"}, &e); !ok {
		t.Error("--limit 0 is refused")
	}
}

// A token pasted with a line break after it is the token without it, and one
// that is only white space is no token.
func TestTheTokenIsTrimmed(t *testing.T) {
	t.Setenv(TokenEnv, " \t"+testToken+"\r\n")
	if got := tokenFromEnv(); got != testToken {
		t.Errorf("the token read has %d characters, want %d", len(got), len(testToken))
	}
	t.Setenv(TokenEnv, " \n")
	var o, e bytes.Buffer
	if code := Run([]string{"--dry-run"}, &o, &e, strings.NewReader("")); code != exitStopped || !strings.Contains(e.String(), TokenEnv) {
		t.Errorf("exit %d, stderr %q; want the run stopped for want of a token", code, e.String())
	}
}

// Something at the --review path that is no file to read: the run stops, and
// neither looks anything up nor writes anything, there or to a tag.
func TestAReviewPathThatIsNoReadableFileStopsTheRun(t *testing.T) {
	for name, place := range map[string]func(t *testing.T, path string){
		"a folder": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a link that leads nowhere": func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(filepath.Dir(path), "nothing"), path); err != nil {
				t.Skip("no symbolic links here: ", err)
			}
		},
		"a file that may not be read": func(t *testing.T, path string) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("needs a file this user cannot read")
			}
			writeRaw(t, path, []byte("x"))
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, src := newCollection(t)
			dir := t.TempDir()
			review := filepath.Join(dir, reviewName)
			place(t, review)
			before := snapshot(t, c.strong, c.medium, c.complete)
			cfg := c.config()
			cfg.reviewPath, cfg.yes = review, true
			code, out, errOut := run(t, cfg, src, "y\n")
			if code != exitStopped || src.calls != 0 || len(messages(errOut)) != 1 || !strings.HasPrefix(messages(errOut)[0], errPrefix+"--"+flagReview) {
				t.Errorf("exit %d after %d lookups, stderr %q; want the run stopped over --%s\n%s", code, src.calls, errOut, flagReview, out)
			}
			wantUntouched(t, before)
			if left, err := os.ReadDir(dir); err != nil || len(left) != 1 || left[0].Name() != reviewName {
				t.Errorf("the folder holds %v (err %v), want only what was put there", left, err)
			}
		})
	}
}

// The review file was written for genre and year; the run that applies it
// works on the genre alone. A row that would write a year is not applied.
func TestARowForAFieldTheApplyingRunDoesNotWorkOnIsNotApplied(t *testing.T) {
	r := newReviewRound(t, nil)
	r.edit(t, func(s *sheet) { accept(t, s, 0) })
	before := snapshot(t, r.medium)
	cfg := r.cfg
	cfg.yes, cfg.fields = true, FieldSet{Genre: true}
	code, out, _ := run(t, cfg, r.src, "y\n")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	wantUntouched(t, before)
	if problem := lineWith(out, ProblemFieldNotChosen); !strings.Contains(problem, fieldYear) || !strings.Contains(problem, filepath.Base(r.medium)) {
		t.Errorf("stdout lacks the row with %q and the field:\n%s", ProblemFieldNotChosen, out)
	}
}

// A file name and a proposed genre written to take over the terminal reach
// the plan, the review file and the table of the review, and are printed
// without the characters that would do it.
func TestHostileNamesAndValuesAreNeutralisedInEveryTable(t *testing.T) {
	const hostile = "\x1b[2J\u202e"
	var evil string
	r := newReviewRound(t, func(c collection, src *fakeSource) {
		evil = c.add(t, src, "ev"+hostile+"il.mp3", mediumArtist, "Evil Track",
			Candidate{Artist: mediumArtist + " Tribute", Styles: []string{"Hou" + hostile + "se"}, Year: 2003})
	})
	// The owner types a genre of their own over the one proposed.
	r.edit(t, func(s *sheet) {
		row := rowOf(t, s, evil)
		if !strings.Contains(s.get(t, row, colProposedGenre), hostile) {
			t.Fatal("test is broken: the hostile genre is not in the review file")
		}
		accept(t, s, row)
		s.set(t, row, colNewGenre, "Acid")
	})
	cfg := r.cfg
	cfg.dryRun = true
	code, out, errOut := run(t, cfg, r.src, "")
	if code != exitOK {
		t.Fatalf("exit %d:\n%s\n%s", code, out, errOut)
	}
	wantPrintable(t, out, errOut)
	row := lineWith(out, arrow+" Acid")
	shown := strings.ReplaceAll(hostile, "\x1b", " ")
	shown = strings.ReplaceAll(shown, "\u202e", string(cellReplacement))
	if !strings.Contains(row, "ev"+shown+"il.mp3") || !strings.Contains(row, "Hou"+shown+"se") || !strings.Contains(row, markEdited) {
		t.Errorf("want the row with its name and the proposed genre, made safe:\n%s", out)
	}

	// The run that looks up prints the same name and genre in its own table.
	lookup := r.collection.config()
	lookup.dryRun = true
	_, out, errOut = run(t, lookup, r.src, "")
	wantPrintable(t, out, errOut)
	if !strings.Contains(out, "Hou"+shown+"se") {
		t.Errorf("the plan's table lacks the genre, made safe:\n%s", out)
	}
}
