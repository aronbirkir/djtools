package enrich

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	for _, answer := range []string{"", "n\n", "\n", "maybe\n", "yes please\n"} {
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
		if !strings.Contains(prompt, "1 file") || strings.Index(out, promptEnd) < strings.Index(out, arrow+" "+strongNew.Genre) {
			t.Errorf("answer %q: prompt %q; want it to name 1 file, after the table:\n%s", answer, prompt, out)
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
		listed := "  " + filepath.Base(c.strong) + ": " + ReasonReadOnly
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
	delete(src.results, Query{Artist: strongArtist, Title: "Strong Track"})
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
	want := "dj enrich: " + filepath.Base(c.strong) + ": " + ReasonChanged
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
	if strings.Contains(out, msgEditedNeedYes) {
		t.Errorf("no row was edited, but stdout says %q", msgEditedNeedYes)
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
			q := Query{Artist: mediumArtist, Title: "Medium Track"}
			src.results[q][0].Styles = offered
		}
	})
	r.edit(t, func(s *sheet) {
		accept(t, s, 0)
		s.set(t, 0, colNewGenre, genre)
	})
	return r
}

// An edited row is never written on --yes alone: a column that moved in the
// spreadsheet shows as edited rows, and the prompt is what stands in its way.
func TestAnEditedRowIsNotWrittenWithoutAYesAtThePrompt(t *testing.T) {
	for _, yes := range []bool{true, false} {
		for _, answer := range []string{"", "n\n"} {
			r := editedRound(t, "Acid")
			before := snapshot(t, r.medium, r.review)
			cfg := r.cfg
			cfg.yes = yes
			code, out, _ := run(t, cfg, r.src, answer)
			if code != exitStopped {
				t.Errorf("--yes %v, answer %q: exit %d, want %d", yes, answer, code, exitStopped)
			}
			wantUntouched(t, before)
			for _, want := range []string{promptEnd, msgNothingWritten, msgEditedNeedYes} {
				if !strings.Contains(out, want) {
					t.Errorf("--yes %v, answer %q: stdout lacks %q:\n%s", yes, answer, want, out)
				}
			}
		}
	}
}

func TestAnEditedRowIsWrittenAfterAYesAndMarkedInTheTable(t *testing.T) {
	for _, yes := range []bool{true, false} {
		r := editedRound(t, "Acid")
		cfg := r.cfg
		cfg.yes = yes
		code, out, errOut := run(t, cfg, r.src, "y\n")
		if code != exitOK {
			t.Fatalf("--yes %v: exit %d:\n%s\n%s", yes, code, out, errOut)
		}
		wantTags(t, r.medium, Fields{Genre: "Acid", Year: mediumNew.Year})
		// The row says what will be written, what was proposed, and that the
		// genre is not one the release offered; all of it before the prompt.
		row := lineWith(out, filepath.Base(r.medium))
		for _, want := range []string{arrow + " Acid", mediumNew.Genre, markEdited, markNotOffered} {
			if !strings.Contains(row, want) {
				t.Errorf("--yes %v: the row lacks %q: %q", yes, want, row)
			}
		}
		counts := fmt.Sprintf(msgReviewCounts, 1, 1, 1)
		if at := strings.Index(out, counts); at < 0 || strings.Index(out, promptEnd) < at || at < strings.Index(out, row) {
			t.Errorf("--yes %v: want the row, then %q, then the prompt:\n%s", yes, counts, out)
		}
		if !strings.Contains(lineWith(out, promptEnd), "1") {
			t.Errorf("--yes %v: the prompt does not count the edited rows: %q", yes, lineWith(out, promptEnd))
		}
	}
}

// A genre changed to another style of the same release is edited, and shown
// so, but is not remarked on as one from nowhere.
func TestAGenreChangedToAnotherStyleOnOfferIsEditedOnly(t *testing.T) {
	r := editedRound(t, "Acid", mediumNew.Genre, "Acid")
	code, out, errOut := run(t, r.cfg, r.src, "y\n")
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
	code, out, errOut := run(t, r.cfg, r.src, "y\n")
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
		s.set(t, 0, colDecision, "x\x1b[31m\ty")
		s.set(t, 0, colTrack, "evil\x1b[2Jname")
	})
	code, out, errOut := run(t, r.cfg, r.src, "")
	if code != exitPartial {
		t.Errorf("exit %d, want %d", code, exitPartial)
	}
	for _, s := range []string{out, errOut} {
		if strings.ContainsFunc(strings.ReplaceAll(s, "\n", ""), func(r rune) bool { return r < ' ' || r == 0x7f }) {
			t.Errorf("the output carries control characters: %q", s)
		}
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
	if m := messages(e.String()); len(m) != 1 || !strings.Contains(m[0], msgApplyInterrupted) {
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
	if !strings.Contains(o.String(), fmt.Sprintf(msgWritten, 0, 1)) || !strings.Contains(e.String(), msgApplyInterrupted) {
		t.Errorf("want 0 of 1 written and %q:\n%s\n%s", msgApplyInterrupted, o.String(), e.String())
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
