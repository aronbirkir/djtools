package enrich

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// collection is a temporary rekordbox export plus the music folder it points at.
type collection struct {
	xml, music string
	strong     string // path of a track with a strong match
	medium     string // path of a track with a medium match
	complete   string // path of a track that needs nothing
}

const (
	strongArtist = "Strong Artist"
	mediumArtist = "Medium Artist"
)

func trackXML(id, path, genre, label string, year int) string {
	loc := "file://localhost" + (&url.URL{Path: path}).EscapedPath()
	return fmt.Sprintf(`<TRACK TrackID=%q Name="x" Artist="y" Genre=%q Label=%q Year="%d" Location=%q/>`,
		id, genre, label, year, loc)
}

func newCollection(t *testing.T) (collection, *fakeSource) {
	t.Helper()
	root := t.TempDir()
	music := filepath.Join(root, "music")
	if err := os.Mkdir(music, 0o755); err != nil {
		t.Fatal(err)
	}
	c := collection{
		xml:      filepath.Join(root, "rekordbox.xml"),
		music:    music,
		strong:   filepath.Join(music, "strong.mp3"),
		medium:   filepath.Join(music, "medium.mp3"),
		complete: filepath.Join(music, "complete.mp3"),
	}
	writeMP3(t, c.strong, strongArtist, "Strong Track", Fields{Genre: GenericGenres[0]})
	writeMP3(t, c.medium, mediumArtist, "Medium Track", Fields{})
	writeMP3(t, c.complete, "Done Artist", "Done Track", Fields{Genre: "Techno", Label: "L", Year: "2000"})

	doc := `<DJ_PLAYLISTS><COLLECTION Entries="3">` +
		trackXML("1", c.strong, GenericGenres[0], "", 0) +
		trackXML("2", c.medium, "", "", 0) +
		trackXML("3", c.complete, "Techno", "L", 2000) +
		`</COLLECTION></DJ_PLAYLISTS>`
	if err := os.WriteFile(c.xml, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{results: map[Query][]Candidate{
		{Artist: strongArtist, Title: "Strong Track"}: {{Artist: strongArtist, Styles: []string{"Deep House"}, Label: "Strong Label", Year: 2015}},
		{Artist: mediumArtist, Title: "Medium Track"}: {{Artist: mediumArtist + " Tribute", Styles: []string{"Techno"}, Year: 2001}},
	}}
	return c, src
}

func (c collection) config() config {
	return config{xmlPath: c.xml, musicDir: c.music}
}

func run(t *testing.T, cfg config, src Source, stdin string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = execute(context.Background(), cfg, src, &o, &e, strings.NewReader(stdin))
	return code, o.String(), e.String()
}

func TestDryRunShowsThePlanAndChangesNothing(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	files := []string{c.strong, c.medium, c.complete, c.xml}
	before := map[string][]byte{}
	for _, path := range files {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = b
	}
	code, out, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Deep House") {
		t.Errorf("output lacks the proposed genre:\n%s", out)
	}
	for _, path := range files {
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before[path]) {
			t.Errorf("the dry run changed %s", filepath.Base(path))
		}
	}
}

func TestWithoutDryRunTheTagWritingIsNotAvailableYet(t *testing.T) {
	c, src := newCollection(t)
	code, _, errOut := run(t, c.config(), src, "")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	if src.calls != 0 {
		t.Errorf("made %d lookups before refusing; want none", src.calls)
	}
	if !strings.Contains(errOut, msgNoWrites) {
		t.Errorf("stderr lacks the reason:\n%s", errOut)
	}

	// The refusal comes before the XML is even opened.
	cfg := c.config()
	cfg.xmlPath = filepath.Join(c.music, "no-such.xml")
	if code, _, errOut := run(t, cfg, src, ""); code != exitStopped || !strings.Contains(errOut, msgNoWrites) {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

// oneLine reports whether s is a single line that mentions want.
func oneLine(s, want string) bool {
	return strings.Contains(s, want) && strings.Count(s, "\n") == 1 && strings.HasSuffix(s, "\n")
}

func TestAnInterruptedRunShowsWhatItHasAndSaysSo(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src.before = func(q Query) {
		if q.Artist == mediumArtist { // the second lookup
			cancel()
		}
	}
	src.failing = map[Query]error{{Artist: mediumArtist, Title: "Medium Track"}: context.Canceled}
	var o, e bytes.Buffer
	code := execute(ctx, cfg, src, &o, &e, strings.NewReader(""))
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	if !strings.Contains(o.String(), "Deep House") {
		t.Errorf("the plan so far was not shown:\n%s", o.String())
	}
	if !oneLine(e.String(), msgInterrupted) {
		t.Errorf("stderr = %q", e.String())
	}
}

func TestACacheWriteFailureStopsTheRun(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	src.failing = map[Query]error{{Artist: mediumArtist, Title: "Medium Track"}: fmt.Errorf("%w: disk full", ErrCacheWrite)}
	code, out, errOut := run(t, cfg, src, "")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	if !strings.Contains(out, "Deep House") {
		t.Errorf("the plan so far was not shown:\n%s", out)
	}
	if !oneLine(errOut, ErrCacheWrite.Error()) {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestRepeatedLookupFailuresStopTheRun(t *testing.T) {
	root := t.TempDir()
	music := filepath.Join(root, "music")
	if err := os.Mkdir(music, 0o755); err != nil {
		t.Fatal(err)
	}
	total := 2 * maxConsecutiveFailures
	doc := `<DJ_PLAYLISTS><COLLECTION>`
	for i := 0; i < total; i++ {
		path := filepath.Join(music, fmt.Sprintf("%02d.mp3", i))
		writeMP3(t, path, testArtist, fmt.Sprintf("%s %02d", testTitle, i), Fields{})
		doc += trackXML(fmt.Sprint(i), path, "", "", 0)
	}
	doc += `</COLLECTION></DJ_PLAYLISTS>`
	xml := filepath.Join(root, "rekordbox.xml")
	if err := os.WriteFile(xml, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{err: errors.New("network down")}
	code, out, errOut := run(t, config{xmlPath: xml, musicDir: music, dryRun: true}, src, "")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	if src.calls != maxConsecutiveFailures {
		t.Errorf("made %d lookups, want to stop after %d", src.calls, maxConsecutiveFailures)
	}
	if !strings.Contains(out, ReasonLookupFailed) {
		t.Errorf("the failures so far were not shown:\n%s", out)
	}
	if !oneLine(errOut, ErrTooManyFailures.Error()) {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestLimitAndFolderNarrowTheRun(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	cfg.limit = 1
	_, out, _ := run(t, cfg, src, "")
	if src.calls != 1 {
		t.Errorf("--limit 1 looked up %d tracks, want 1:\n%s", src.calls, out)
	}

	cfg = c.config()
	cfg.dryRun = true
	cfg.folder = filepath.Join(c.music, "nowhere")
	_, out, _ = run(t, cfg, src, "")
	if src.calls != 1 || strings.Contains(out, "Track") {
		t.Errorf("a folder with no tracks should look none up (%d lookups in all, want 1) and list none:\n%s", src.calls, out)
	}
}

func TestRunStopsWithoutAToken(t *testing.T) {
	t.Setenv(TokenEnv, "")
	var o, e bytes.Buffer
	code := Run([]string{"--dry-run"}, &o, &e, strings.NewReader(""))
	if code != exitStopped || !strings.Contains(e.String(), TokenEnv) {
		t.Errorf("exit %d, stderr %q", code, e.String())
	}
}

func TestRunRejectsStrayArguments(t *testing.T) {
	t.Setenv(TokenEnv, "x")
	var o, e bytes.Buffer
	if code := Run([]string{"stray"}, &o, &e, strings.NewReader("")); code != exitStopped {
		t.Errorf("exit %d", code)
	}
}

func TestTheCacheDefaultsToSittingNextToTheXML(t *testing.T) {
	t.Setenv(TokenEnv, "x")
	dir := t.TempDir()
	xml := filepath.Join(dir, "rekordbox.xml")
	// No tracks, so the run makes no lookups.
	if err := os.WriteFile(xml, []byte(`<DJ_PLAYLISTS><COLLECTION Entries="0"></COLLECTION></DJ_PLAYLISTS>`), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--dry-run", "--xml", xml, "--music", dir}
	var o, e bytes.Buffer
	if code := Run(args, &o, &e, strings.NewReader("")); code != exitOK {
		t.Fatalf("exit %d: %s", code, e.String())
	}

	// A corrupt file where the cache should be shows which file Run opens.
	beside := filepath.Join(dir, cacheFileName)
	if err := os.WriteFile(beside, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.Reset()
	if code := Run(args, &o, &e, strings.NewReader("")); code != exitStopped || !strings.Contains(e.String(), beside) {
		t.Errorf("exit %d, stderr %q; want the cache next to the XML (%s) to be read", code, e.String(), beside)
	}

	// --cache still chooses another file.
	e.Reset()
	other := filepath.Join(t.TempDir(), "other.json")
	if code := Run(append(args, "--cache", other), &o, &e, strings.NewReader("")); code != exitOK {
		t.Errorf("exit %d with --cache: %s", code, e.String())
	}
}
