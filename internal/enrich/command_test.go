package enrich

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode"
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
	strongTitle  = "Strong Track"
	mediumTitle  = "Medium Track"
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
	writeMP3(t, c.strong, strongArtist, strongTitle, Fields{Genre: GenericGenres[0]})
	writeMP3(t, c.medium, mediumArtist, mediumTitle, Fields{})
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
		{Artist: strongArtist, Title: strongTitle}: {{Artist: strongArtist, Styles: []string{"Deep House"}, Label: "Strong Label", Year: 2015}},
		{Artist: mediumArtist, Title: mediumTitle}: {{Artist: mediumArtist + " Tribute", Styles: []string{"Techno"}, Year: 2001}},
	}}
	return c, src
}

func (c collection) config() config {
	return config{xmlPath: c.xml, musicDir: c.music, fields: AllFields()}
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

// messages is the lines of stderr that are not progress: the ones that say
// something went wrong.
func messages(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		if line != "" && !strings.HasPrefix(line, progressIndent) {
			lines = append(lines, line)
		}
	}
	return lines
}

// progressLines is the lines of stderr that report a track: "  2/3  ...".
func progressLines(stderr string) []string {
	var lines []string
	for _, line := range strings.Split(stderr, "\n") {
		rest, ok := strings.CutPrefix(line, progressIndent)
		if ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			lines = append(lines, line)
		}
	}
	return lines
}

// oneLine reports whether stderr s holds, progress aside, a single line, and
// that line mentions want.
func oneLine(s, want string) bool {
	m := messages(s)
	return len(m) == 1 && strings.Contains(m[0], want) && strings.HasSuffix(s, "\n")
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
	src.failing = map[Query]error{{Artist: mediumArtist, Title: mediumTitle}: context.Canceled}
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
	src.failing = map[Query]error{{Artist: mediumArtist, Title: mediumTitle}: fmt.Errorf("%w: disk full", ErrCacheWrite)}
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
	code, out, errOut := run(t, config{xmlPath: xml, musicDir: music, dryRun: true, fields: AllFields()}, src, "")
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

// The real chain, with Discogs answering 429 to everything.
func TestThrottlingThatNeverClearsStopsTheRunAtTheFirstTrack(t *testing.T) {
	c, _ := newCollection(t)
	discogsCalls, mbCalls := 0, 0
	discogs, slept := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		discogsCalls++
		w.WriteHeader(http.StatusTooManyRequests)
	})
	mb, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		mbCalls++
		w.Write([]byte(`{"recordings":[]}`))
	})
	path := filepath.Join(t.TempDir(), cacheFileName)
	cache := mustLoad(t, path)
	cfg := c.config()
	cfg.dryRun = true

	code, out, errOut := run(t, cfg, lookupSource(discogs, mb, cache), "")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	// One track's worth of attempts and waits, not maxConsecutiveFailures'.
	if discogsCalls != maxRetries+1 || len(*slept) != maxRetries || mbCalls != 0 {
		t.Errorf("%d Discogs requests, %d waits and %d MusicBrainz requests; want %d, %d and 0",
			discogsCalls, len(*slept), mbCalls, maxRetries+1, maxRetries)
	}
	if !strings.Contains(out, ReasonLookupFailed) {
		t.Errorf("the plan so far, with the throttled track as failed, was not shown:\n%s", out)
	}
	if !oneLine(errOut, ErrThrottled.Error()) || !strings.Contains(errOut, msgThrottled) || !strings.Contains(errOut, SourceDiscogs) {
		t.Errorf("stderr = %q; want one line naming %s, %q and %q", errOut, SourceDiscogs, ErrThrottled, msgThrottled)
	}
	if strings.Contains(errOut, msgSwitchedOff) {
		t.Errorf("stderr = %q; the primary is never switched off", errOut)
	}
	if len(cache.Entries) != 0 {
		t.Errorf("a throttled lookup left %d cache entries", len(cache.Entries))
	}
}

func TestAStoppedRunWithOnlyCompleteTracksStillPrintsTheTotals(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	// First a track whose file is complete though the library's entry is not,
	// then one whose lookup is interrupted.
	doc := `<DJ_PLAYLISTS><COLLECTION Entries="2">` +
		trackXML("3", c.complete, "", "", 0) +
		trackXML("1", c.strong, GenericGenres[0], "", 0) +
		`</COLLECTION></DJ_PLAYLISTS>`
	if err := os.WriteFile(c.xml, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src.before = func(Query) { cancel() }
	src.err = context.Canceled
	var o, e bytes.Buffer
	if code := execute(ctx, cfg, src, &o, &e, strings.NewReader("")); code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	var want bytes.Buffer
	if err := Summary(&want, &Plan{Unchanged: 1}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(o.String(), want.String()) {
		t.Errorf("stdout lacks the totals %q:\n%s", want.String(), o.String())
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

// The library goes on calling a track generic after its file was written,
// until rekordbox reloads the tags; and a track with no match stays unmatched.
// Neither may use up the limit, or every limited run sees the same tracks.
func TestLimitCountsTheTracksProposedAnUpdate(t *testing.T) {
	root := t.TempDir()
	music := filepath.Join(root, "music")
	if err := os.Mkdir(music, 0o755); err != nil {
		t.Fatal(err)
	}
	const firstStyle, secondStyle = "Deep House", "Minimal Techno"
	generic := GenericGenres[0]
	src := &fakeSource{results: map[Query][]Candidate{}}
	doc := `<DJ_PLAYLISTS><COLLECTION Entries="4">`
	add := func(id, artist string, file Fields, style string) {
		path := filepath.Join(music, id+".mp3")
		writeMP3(t, path, artist, strongTitle, file)
		doc += trackXML(id, path, generic, "", 0)
		if style != "" {
			src.results[Query{Artist: artist, Title: strongTitle}] = []Candidate{{Artist: artist, Styles: []string{style}}}
		}
	}
	add("1", "Written Already", Fields{Genre: "Techno"}, "")
	add("2", "Never Found", Fields{Genre: generic}, "")
	add("3", "First Artist", Fields{Genre: generic}, firstStyle)
	add("4", "Second Artist", Fields{Genre: generic}, secondStyle)
	xml := filepath.Join(root, "rekordbox.xml")
	if err := os.WriteFile(xml, []byte(doc+`</COLLECTION></DJ_PLAYLISTS>`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config{xmlPath: xml, musicDir: music, fields: FieldSet{Genre: true}, dryRun: true, limit: 1}
	_, out, _ := run(t, cfg, src, "")
	if !strings.Contains(out, firstStyle) {
		t.Errorf("--limit 1 proposed nothing for the first track that can be updated:\n%s", out)
	}
	if strings.Contains(out, secondStyle) || src.calls != 2 {
		t.Errorf("--limit 1 went past the first update (%d lookups, want 2):\n%s", src.calls, out)
	}
	if first, _, _ := strings.Cut(out, "\n"); !strings.HasPrefix(first, "4 ") || !strings.Contains(first, fmt.Sprintf(msgStoppingAt, cfg.limit)) {
		t.Errorf("the first line should count all 4 selected tracks and name the limit: %q", first)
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

func TestRunStopsBeforeAnyLookupWhenTheCacheCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot write to")
	}
	t.Setenv(TokenEnv, testToken)
	dir := t.TempDir()
	xml := filepath.Join(dir, "rekordbox.xml")
	// No tracks: this test must never reach a real source.
	if err := os.WriteFile(xml, []byte(`<DJ_PLAYLISTS><COLLECTION Entries="0"></COLLECTION></DJ_PLAYLISTS>`), 0o644); err != nil {
		t.Fatal(err)
	}
	// A cache from an earlier run, in a folder that has since become read-only.
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(locked, cacheFileName)
	warm := mustLoad(t, cachePath)
	warm.Entries[cacheKey(NewDiscogs(testToken, ""), testQuery)] = []Candidate{strongCandidate()}
	warm.dirty++
	if err := warm.Save(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	var o, e bytes.Buffer
	code := Run([]string{"--dry-run", "--xml", xml, "--music", dir, "--cache", cachePath}, &o, &e, strings.NewReader(""))
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
	if !oneLine(e.String(), ErrCacheWrite.Error()) || !strings.Contains(e.String(), cachePath) {
		t.Errorf("stderr = %q; want one line with %q and the path %s", e.String(), ErrCacheWrite, cachePath)
	}
	if strings.Contains(e.String(), testToken) {
		t.Errorf("stderr carries the token: %q", e.String())
	}
	// It stopped before the XML was read, let alone a track looked up.
	if o.Len() != 0 {
		t.Errorf("the run went on past the check:\n%s", o.String())
	}
	// The check leaves the existing cache as it was and nothing else behind.
	if after, err := os.ReadFile(cachePath); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the cache file changed (err %v)", err)
	}

	// In a writable folder the check passes, and tidies up after itself.
	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Reset()
	if code := Run([]string{"--dry-run", "--xml", xml, "--music", dir, "--cache", cachePath}, &o, &e, strings.NewReader("")); code != exitOK {
		t.Errorf("exit %d in a writable folder: %s", code, e.String())
	}
	left, err := os.ReadDir(locked)
	if err != nil || len(left) != 1 || left[0].Name() != cacheFileName {
		t.Errorf("the cache folder holds %v (err %v), want only %s", left, err, cacheFileName)
	}
	if after, err := os.ReadFile(cachePath); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the cache file changed (err %v)", err)
	}
}

// sources is the chain Run builds, over fakes, with a cache file to reload.
type sources struct {
	discogs, musicbrainz *fakeSource
	path                 string
	cache                *Cache
}

func newSources(t *testing.T) *sources {
	t.Helper()
	s := &sources{
		discogs:     &fakeSource{name: SourceDiscogs, results: map[Query][]Candidate{}},
		musicbrainz: &fakeSource{name: SourceMusicBrainz, results: map[Query][]Candidate{}},
		path:        filepath.Join(t.TempDir(), cacheFileName),
	}
	s.cache = mustLoad(t, s.path)
	return s
}

func (s *sources) lookup(t *testing.T) ([]Candidate, error) {
	t.Helper()
	return lookupSource(s.discogs, s.musicbrainz, s.cache).Lookup(context.Background(), testQuery)
}

// reload saves the cache and reads it back, as the next run would.
func (s *sources) reload(t *testing.T) {
	t.Helper()
	if err := s.cache.Save(); err != nil {
		t.Fatal(err)
	}
	s.cache = mustLoad(t, s.path)
}

func (s *sources) wantCalls(t *testing.T, when string, discogs, musicbrainz int) {
	t.Helper()
	if s.discogs.calls != discogs || s.musicbrainz.calls != musicbrainz {
		t.Errorf("%s: %d Discogs and %d MusicBrainz requests, want %d and %d",
			when, s.discogs.calls, s.musicbrainz.calls, discogs, musicbrainz)
	}
}

func TestADiscogsMatchNeverAsksMusicBrainz(t *testing.T) {
	s := newSources(t)
	hit := []Candidate{{Source: SourceDiscogs, Artist: testArtist, Label: "Test Label"}}
	s.discogs.results[testQuery] = hit
	s.musicbrainz.results[testQuery] = []Candidate{{Source: SourceMusicBrainz, Artist: testArtist, Title: testTitle}}
	for _, when := range []string{"first run", "second run"} {
		got, err := s.lookup(t)
		if err != nil || len(got) != 1 || got[0].Source != SourceDiscogs {
			t.Errorf("%s: got %v, %v; want the Discogs match", when, got, err)
		}
		s.wantCalls(t, when, 1, 0)
		s.reload(t)
	}
	if _, ok := s.cache.Entries[cacheKey(s.musicbrainz, testQuery)]; ok {
		t.Error("the cache holds a MusicBrainz entry for a lookup MusicBrainz was never asked")
	}
}

func TestMusicBrainzIsAskedWhenDiscogsHasNoUsableMatchAndBothAnswersAreCached(t *testing.T) {
	fromMB := []Candidate{{Source: SourceMusicBrainz, Artist: testArtist, Title: testTitle, Year: 2015}}
	for name, fromDiscogs := range map[string][]Candidate{
		"nothing": nil,
		"weak":    {{Source: SourceDiscogs, Artist: "Somebody Else"}},
	} {
		s := newSources(t)
		s.discogs.results[testQuery] = fromDiscogs
		s.musicbrainz.results[testQuery] = fromMB
		for _, when := range []string{"first run", "second run"} {
			got, err := s.lookup(t)
			if err != nil || len(got) != 1 || got[0].Source != SourceMusicBrainz {
				t.Errorf("Discogs has %s, %s: got %v, %v; want the MusicBrainz match", name, when, got, err)
			}
			// The second run asks neither: Discogs's no-match is cached too.
			s.wantCalls(t, name+", "+when, 1, 1)
			s.reload(t)
		}
		for _, source := range []Source{s.discogs, s.musicbrainz} {
			if _, ok := s.cache.Entries[cacheKey(source, testQuery)]; !ok {
				t.Errorf("Discogs has %s: no cache entry under %s", name, source.Name())
			}
		}
		if len(s.cache.Entries) != 2 {
			t.Errorf("Discogs has %s: %d cache entries, want one for each source", name, len(s.cache.Entries))
		}
	}
}

func TestADiscogsFailureIsNotAnsweredByMusicBrainzNorCached(t *testing.T) {
	s := newSources(t)
	boom := errors.New("network down")
	s.discogs.err = boom
	s.musicbrainz.results[testQuery] = []Candidate{{Source: SourceMusicBrainz, Artist: testArtist, Title: testTitle}}
	if got, err := s.lookup(t); got != nil || !errors.Is(err, boom) {
		t.Errorf("got %v, %v; want Discogs's error", got, err)
	}
	s.wantCalls(t, "Discogs down", 1, 0)
	if len(s.cache.Entries) != 0 {
		t.Errorf("a failed lookup left %d cache entries", len(s.cache.Entries))
	}

	// The next run asks Discogs again, and its answer wins.
	s.reload(t)
	s.discogs.err = nil
	s.discogs.results[testQuery] = []Candidate{{Source: SourceDiscogs, Artist: testArtist}}
	got, err := s.lookup(t)
	if err != nil || len(got) != 1 || got[0].Source != SourceDiscogs {
		t.Errorf("after Discogs came back: got %v, %v; want the Discogs match", got, err)
	}
	s.wantCalls(t, "Discogs back", 2, 0)
}

func TestAMusicBrainzFailureKeepsTheDiscogsAnswerCached(t *testing.T) {
	s := newSources(t)
	s.musicbrainz.err = errors.New("network down")
	// The lookup is answered with what Discogs gave: here, nothing.
	if got, err := s.lookup(t); got != nil || err != nil {
		t.Errorf("got %v, %v; want Discogs's no-match and no error", got, err)
	}
	if _, ok := s.cache.Entries[cacheKey(s.musicbrainz, testQuery)]; ok {
		t.Error("the cache holds a MusicBrainz entry for a lookup MusicBrainz failed")
	}
	s.reload(t)
	s.musicbrainz.err = nil
	fromMB := []Candidate{{Source: SourceMusicBrainz, Artist: testArtist, Title: testTitle, Year: 2015}}
	s.musicbrainz.results[testQuery] = fromMB
	if got, err := s.lookup(t); err != nil || !reflect.DeepEqual(got, fromMB) {
		t.Errorf("got %v, %v; want the MusicBrainz match on the next run", got, err)
	}
	// Only the failed half is repeated.
	s.wantCalls(t, "rerun", 1, 2)
}

// The real MusicBrainz source, with a server that never answers, behind a
// Discogs that knows nothing: what the first real run met. No lookup fails,
// each costs one short timeout, and after maxFallbackFailures of them
// MusicBrainz is left alone.
func TestAMusicBrainzThatTimesOutIsSwitchedOffAndFailsNoLookup(t *testing.T) {
	mb, mbCalls := newHangingMB(t)
	discogs := &fakeSource{name: SourceDiscogs}
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	chain := lookupSource(discogs, mb, cache)
	qs := queriesFor(maxFallbackFailures + 2)
	for i, q := range qs {
		if got, err := chain.Lookup(context.Background(), q); got != nil || err != nil {
			t.Errorf("lookup %d: got %v, %v; want Discogs's no-match and no error", i, got, err)
		}
	}
	if discogs.calls != len(qs) || int(mbCalls.Load()) != maxFallbackFailures {
		t.Errorf("%d Discogs and %d MusicBrainz requests; want %d and %d", discogs.calls, mbCalls.Load(), len(qs), maxFallbackFailures)
	}
	if got := offNames(chain); !reflect.DeepEqual(got, []string{SourceMusicBrainz}) {
		t.Errorf("switched off %v, want %s", got, SourceMusicBrainz)
	}
	for key := range cache.Entries {
		if strings.HasPrefix(key, SourceMusicBrainz) {
			t.Errorf("the cache holds %q for a source that never answered", key)
		}
	}
	if len(cache.Entries) != len(qs) {
		t.Errorf("%d cache entries, want Discogs's %d answers", len(cache.Entries), len(qs))
	}
}

// linesWith is the lines of s that mention want.
func linesWith(s, want string) []string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, want) {
			lines = append(lines, line)
		}
	}
	return lines
}

// The owner is told that a source was switched off when it happens, not only
// under a summary that may be an hour away, and reminded there.
func TestASwitchOffIsReportedWhenItHappensAndAgainAfterTheSummary(t *testing.T) {
	c, _ := newCollection(t)
	const reason = "connection refused"
	discogs := &fakeSource{name: SourceDiscogs}
	mb := &fakeSource{name: SourceMusicBrainz, err: errors.New(reason + "\x1b[31m")}
	chain := &Fallback{Sources: []Source{discogs, mb}}
	// The collection has two tracks to look up: one failure each.
	if maxFallbackFailures != 2 {
		t.Fatalf("maxFallbackFailures = %d; this collection has 2 tracks that are looked up", maxFallbackFailures)
	}
	cfg := c.config()
	cfg.dryRun = true

	// One writer for both streams, to see the order they are written in.
	var both bytes.Buffer
	if code := execute(context.Background(), cfg, chain, &both, &both, strings.NewReader("")); code != exitOK {
		t.Fatalf("exit %d:\n%s", code, both.String())
	}
	out := both.String()
	var summary bytes.Buffer
	// Neither track gets a match; the complete one is not selected at all.
	if err := Summary(&summary, &Plan{Skipped: []Skip{{}, {}}}); err != nil {
		t.Fatal(err)
	}
	totals := strings.TrimSpace(summary.String()[strings.LastIndex(strings.TrimSpace(summary.String()), "\n")+1:])
	notices := linesWith(out, SourceMusicBrainz+" "+msgSwitchedOff)
	at := strings.Index(out, totals)
	if at < 0 {
		t.Fatalf("the output lacks the totals %q:\n%s", totals, out)
	}
	if len(notices) != 2 || strings.Index(out, notices[0]) > at || strings.LastIndex(out, notices[1]) < at {
		t.Fatalf("want %s reported as switched off once before the totals and once after:\n%s", SourceMusicBrainz, out)
	}
	for _, line := range notices {
		for _, want := range []string{reason, msgRetriedNextRun} {
			if !strings.Contains(line, want) {
				t.Errorf("the notice lacks %q: %q", want, line)
			}
		}
		if strings.ContainsFunc(line, unicode.IsControl) {
			t.Errorf("the notice carries control characters: %q", line)
		}
	}
	// The failed fallback is not a failed lookup.
	if strings.Contains(out, ReasonLookupFailed) {
		t.Errorf("a failing fallback was reported as a failed lookup:\n%s", out)
	}
}

// The whole dry run over the real sources, each answered by a local server:
// Discogs knows one track, MusicBrainz the other.
func TestDryRunFallsBackToMusicBrainz(t *testing.T) {
	c, _ := newCollection(t)
	const mbTitle = mediumTitle
	discogsCalls, mbCalls := 0, 0
	discogs, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		discogsCalls++
		if r.URL.Query().Get(paramArtist) == strongArtist {
			fmt.Fprintf(w, `{"results":[{"title":"%s - Some Release","year":"2015","label":["Strong Label"],"style":["Deep House"]}]}`, strongArtist)
			return
		}
		w.Write([]byte(`{"results":[]}`))
	})
	mb, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		mbCalls++
		// As the live search answers: no genres and no tags.
		fmt.Fprintf(w, `{"recordings":[{"title":%q,"artist-credit":[{"name":%q}],"first-release-date":"2001-05-01"}]}`,
			mbTitle, mediumArtist)
	})
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	cfg := c.config()
	cfg.dryRun = true

	for _, when := range []string{"first run", "second run"} {
		code, out, errOut := run(t, cfg, lookupSource(discogs, mb, cache), "")
		if code != exitOK {
			t.Fatalf("%s: exit %d: %s", when, code, errOut)
		}
		if strings.Contains(errOut, msgSwitchedOff) {
			t.Errorf("%s: stderr claims a source was switched off: %q", when, errOut)
		}
		var strongRow, mediumRow string
		for _, line := range strings.Split(out, "\n") {
			switch {
			case strings.HasPrefix(line, strongArtist):
				strongRow = line
			case strings.HasPrefix(line, mediumArtist):
				mediumRow = line
			}
		}
		if !strings.Contains(strongRow, SourceDiscogs) || !strings.Contains(strongRow, "Strong Label") {
			t.Errorf("%s: the Discogs row is %q:\n%s", when, strongRow, out)
		}
		// MusicBrainz has only a year to give, and its title matched: strong.
		for _, want := range []string{SourceMusicBrainz, BandStrong.String() + " 1.00", "2001"} {
			if !strings.Contains(mediumRow, want) {
				t.Errorf("%s: the MusicBrainz row lacks %q: %q\n%s", when, want, mediumRow, out)
			}
		}
		// Two tracks need work: the one Discogs has is answered by its first
		// search, the other goes through every search and then to MusicBrainz.
		// The second run is served from the cache.
		if want := 1 + len(discogsSearchTypes); discogsCalls != want || mbCalls != 1 {
			t.Errorf("%s: %d Discogs and %d MusicBrainz requests, want %d and 1", when, discogsCalls, mbCalls, want)
		}
	}
}

func TestHelpNamesBothSources(t *testing.T) {
	var o, e bytes.Buffer
	if code := Run([]string{"--help"}, &o, &e, strings.NewReader("")); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	help := strings.ToLower(e.String())
	for _, source := range []string{SourceDiscogs, SourceMusicBrainz} {
		if !strings.Contains(help, source) {
			t.Errorf("the help does not mention %s:\n%s", source, e.String())
		}
	}
}

// The real chain, with Discogs knowing nothing and MusicBrainz answering 503
// to everything: the fallback being busy must not stop the run.
func TestABusyMusicBrainzDoesNotStopTheRun(t *testing.T) {
	c, _ := newCollection(t)
	discogsCalls, mbCalls := 0, 0
	discogs, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		discogsCalls++
		w.Write([]byte(`{"results":[]}`))
	})
	mb, _ := newTestMB(t, func(w http.ResponseWriter, r *http.Request) {
		mbCalls++
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	cfg := c.config()
	cfg.dryRun = true

	code, out, errOut := run(t, cfg, lookupSource(discogs, mb, cache), "")
	if code != exitOK {
		t.Errorf("exit %d, want %d: %s", code, exitOK, errOut)
	}
	// Both tracks that need work reach Discogs, which makes every search for
	// each; MusicBrainz is given up on during the first and not asked for the
	// second.
	if want := 2 * len(discogsSearchTypes); discogsCalls != want || mbCalls != maxRetries+1 {
		t.Errorf("%d Discogs and %d MusicBrainz requests; want %d and %d", discogsCalls, mbCalls, want, maxRetries+1)
	}
	if strings.Contains(out, ReasonLookupFailed) {
		t.Errorf("a busy fallback was reported as a failed lookup:\n%s", out)
	}
	// Said when it happens and again after the summary, with the reason.
	notices := linesWith(errOut, SourceMusicBrainz+" "+msgSwitchedOff)
	if len(notices) != 2 || notices[0] != notices[1] || !strings.Contains(notices[0], ErrThrottled.Error()) || !strings.Contains(notices[0], msgRetriedNextRun) {
		t.Errorf("stderr = %q; want two lines naming %s with %q, %q and %q", errOut, SourceMusicBrainz, msgSwitchedOff, ErrThrottled, msgRetriedNextRun)
	}
	// The Discogs no-matches are kept; nothing is filed under MusicBrainz, so
	// the next run asks it for both tracks.
	if len(cache.Entries) != 2 {
		t.Errorf("%d cache entries, want the two Discogs answers", len(cache.Entries))
	}
	for key := range cache.Entries {
		if strings.HasPrefix(key, SourceMusicBrainz) {
			t.Errorf("the cache holds %q for a source that never answered", key)
		}
	}
}

// The chain Run builds, over fakes: MusicBrainz stays throttled.
func TestAThrottledMusicBrainzIsSwitchedOffAndNothingIsCachedForIt(t *testing.T) {
	s := newSources(t)
	other := Query{Artist: testArtist, Title: "Another Track"}
	weak := []Candidate{{Source: SourceDiscogs, Artist: "Somebody Else"}}
	s.discogs.results[testQuery] = weak
	s.musicbrainz.err = fmt.Errorf("%s: %w", SourceMusicBrainz, ErrThrottled)
	chain := lookupSource(s.discogs, s.musicbrainz, s.cache)

	got, err := chain.Lookup(context.Background(), testQuery)
	if err != nil || len(got) != 1 || got[0].Source != SourceDiscogs {
		t.Errorf("got %v, %v; want Discogs's weak candidate and no error", got, err)
	}
	if got, err := chain.Lookup(context.Background(), other); got != nil || err != nil {
		t.Errorf("next lookup: got %v, %v; want a no-match", got, err)
	}
	s.wantCalls(t, "MusicBrainz throttled", 2, 1)
	if got, want := offNames(chain), []string{SourceMusicBrainz}; !reflect.DeepEqual(got, want) {
		t.Errorf("switched off %v, want %v", got, want)
	}
	for _, q := range []Query{testQuery, other} {
		if _, ok := s.cache.Entries[cacheKey(s.musicbrainz, q)]; ok {
			t.Errorf("%+v: the cache holds a MusicBrainz entry though it never answered", q)
		}
		if _, ok := s.cache.Entries[cacheKey(s.discogs, q)]; !ok {
			t.Errorf("%+v: Discogs's answer was not cached", q)
		}
	}

	// The next run starts with nothing switched off: MusicBrainz is asked for
	// both, Discogs for neither.
	s.reload(t)
	s.musicbrainz.err = nil
	fromMB := []Candidate{{Source: SourceMusicBrainz, Artist: testArtist, Title: testTitle, Year: 2015}}
	s.musicbrainz.results[testQuery] = fromMB
	chain = lookupSource(s.discogs, s.musicbrainz, s.cache)
	got, err = chain.Lookup(context.Background(), testQuery)
	if err != nil || len(got) != 1 || got[0].Source != SourceMusicBrainz {
		t.Errorf("next run: got %v, %v; want the MusicBrainz match", got, err)
	}
	if _, err := chain.Lookup(context.Background(), other); err != nil {
		t.Error(err)
	}
	s.wantCalls(t, "next run", 2, 3)
	if off := chain.SwitchedOff(); len(off) != 0 {
		t.Errorf("next run: SwitchedOff() = %v, want none", off)
	}
}

// A 503 that outlasts the retries ends as ErrThrottled too, so its text must
// not claim rate-limiting alone.
func TestErrThrottledCoversAnOutage(t *testing.T) {
	// "Service Unavailable": the status's own last word.
	words := strings.Fields(strings.ToLower(http.StatusText(http.StatusServiceUnavailable)))
	if want := words[len(words)-1]; !strings.Contains(ErrThrottled.Error(), want) {
		t.Errorf("ErrThrottled says %q; want it to cover a service that is %s", ErrThrottled, want)
	}
}

// What Run asks unless told otherwise: Discogs alone, through the cache.
// MusicBrainz supplies only a year and can be slow, so it is asked for.
// Nothing is looked up here, so nothing is sent.
func TestRunAsksDiscogsAloneByDefault(t *testing.T) {
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	chain := realSources(testToken, cache, false)
	if got := chain.Name(); got != SourceDiscogs {
		t.Errorf("Name() = %q, want %q alone", got, SourceDiscogs)
	}
	if len(chain.Sources) != 1 {
		t.Fatalf("%d sources in the chain, want 1", len(chain.Sources))
	}
	cached, ok := chain.Sources[0].(*Cached)
	if !ok || cached.Cache != cache || cached.SaveEvery != saveEvery {
		t.Fatalf("the source is a %T; want Discogs saved to the run's cache every %d lookups", chain.Sources[0], saveEvery)
	}
	if d, ok := cached.Inner.(*Discogs); !ok || d.BaseURL != discogsBase || d.Token != testToken {
		t.Errorf("the source is not the real Discogs with the run's token")
	}
	if strings.Contains(chain.Name(), testToken) {
		t.Error("the chain's name carries the token")
	}
}

// The flag is off unless given, and it is what Run hands to realSources.
func TestTheMusicBrainzFlagIsOffByDefault(t *testing.T) {
	var e bytes.Buffer
	cfg, _, ok := parseFlags([]string{"--dry-run"}, &e)
	if !ok || cfg.musicBrainz {
		t.Errorf("without the flag: ok %v, musicBrainz %v; want it off (stderr %q)", ok, cfg.musicBrainz, e.String())
	}
	cfg, _, ok = parseFlags([]string{"--dry-run", "--" + flagMusicBrainz}, &e)
	if !ok || !cfg.musicBrainz {
		t.Errorf("with --%s: ok %v, musicBrainz %v; want it on (stderr %q)", flagMusicBrainz, ok, cfg.musicBrainz, e.String())
	}
}

// The help must not promise MusicBrainz by default, and says what asking it
// costs.
func TestHelpSaysMusicBrainzIsOptional(t *testing.T) {
	var o, e bytes.Buffer
	if code := Run([]string{"--help"}, &o, &e, strings.NewReader("")); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var flagHelp string
	lines := strings.Split(e.String(), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "-"+flagMusicBrainz) && i+1 < len(lines) {
			flagHelp = strings.ToLower(lines[i+1])
		}
	}
	for _, want := range []string{"year", "slow"} {
		if !strings.Contains(flagHelp, want) {
			t.Errorf("the help for --%s does not say %q: %q\n%s", flagMusicBrainz, want, flagHelp, e.String())
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "looks tracks up") && strings.Contains(strings.ToLower(line), SourceMusicBrainz) && !strings.Contains(line, "--"+flagMusicBrainz) {
			t.Errorf("the usage promises MusicBrainz without naming --%s: %q", flagMusicBrainz, line)
		}
	}
}

// With --musicbrainz: Discogs, then MusicBrainz, each cached by itself in the
// one cache.
func TestRunAsksDiscogsThenMusicBrainzEachThroughTheCacheWhenAsked(t *testing.T) {
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	chain := realSources(testToken, cache, true)
	if got, want := chain.Name(), SourceDiscogs+fallbackNameSeparator+SourceMusicBrainz; got != want {
		t.Errorf("Name() = %q, want %q", got, want)
	}
	if len(chain.Sources) != 2 {
		t.Fatalf("%d sources in the chain, want 2", len(chain.Sources))
	}
	for i, wantName := range []string{SourceDiscogs, SourceMusicBrainz} {
		cached, ok := chain.Sources[i].(*Cached)
		if !ok {
			t.Errorf("source %d (%s) is a %T; want it cached by itself", i, wantName, chain.Sources[i])
			continue
		}
		if cached.Cache != cache || cached.SaveEvery != saveEvery {
			t.Errorf("%s: not saved to the run's cache every %d lookups", wantName, saveEvery)
		}
		if cached.Inner.Name() != wantName {
			t.Errorf("source %d is %s, want %s", i, cached.Inner.Name(), wantName)
		}
	}
	// The real services, with the token going to Discogs alone.
	if d, ok := chain.Sources[0].(*Cached).Inner.(*Discogs); !ok || d.BaseURL != discogsBase || d.Token != testToken {
		t.Errorf("the first source is not the real Discogs with the run's token")
	}
	if m, ok := chain.Sources[1].(*Cached).Inner.(*MusicBrainz); !ok || m.BaseURL != mbBase {
		t.Errorf("the second source is not the real MusicBrainz")
	}
	if strings.Contains(chain.Name(), testToken) {
		t.Error("the chain's name carries the token")
	}
}

// progressCollection is newCollection with all three tracks selected: the
// complete file's library entry lacks its values, so the file is read (and
// found complete) between the two that are looked up.
func progressCollection(t *testing.T) (config, *fakeSource) {
	t.Helper()
	c, src := newCollection(t)
	doc := `<DJ_PLAYLISTS><COLLECTION Entries="3">` +
		trackXML("1", c.strong, GenericGenres[0], "", 0) +
		trackXML("3", c.complete, "", "", 0) +
		trackXML("2", c.medium, "", "", 0) +
		`</COLLECTION></DJ_PLAYLISTS>`
	if err := os.WriteFile(c.xml, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	// As a real source's candidates do, these say where they are from.
	for _, cands := range src.results {
		for i := range cands {
			cands[i].Source = SourceDiscogs
		}
	}
	cfg := c.config()
	cfg.dryRun = true
	return cfg, src
}

// One line on stderr for each track looked up, as it happens: the count, the
// track, and what came of it. Tracks that needed no lookup are only counted.
func TestProgressIsOneLineForEachTrackLookedUp(t *testing.T) {
	cfg, src := progressCollection(t)
	code, out, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	lines := progressLines(errOut)
	if len(lines) != 2 {
		t.Fatalf("%d progress lines, want one for each of the 2 tracks looked up:\n%s", len(lines), errOut)
	}
	for i, want := range [][]string{
		{progressIndent + "1/3", strongArtist + trackSeparator + strongTitle, BandStrong.String(), SourceDiscogs},
		{progressIndent + "3/3", mediumArtist + trackSeparator + mediumTitle, BandMedium.String(), SourceDiscogs},
	} {
		at := 0
		for _, part := range want {
			next := strings.Index(lines[i][at:], part)
			if next < 0 {
				t.Errorf("line %d = %q; want it to hold %q, in that order", i, lines[i], want)
				break
			}
			at += next + len(part)
		}
	}
	// The count jumps from 1 to 3; the line after the jump says why.
	if strings.Contains(lines[0], msgNoLookup) || !strings.Contains(lines[1], "1 "+msgNoLookup) {
		t.Errorf("want only the second line to say that 1 track %s:\n%s", msgNoLookup, errOut)
	}
	if strings.Contains(errOut, StatusComplete) {
		t.Errorf("a track that needed no lookup got a line of its own:\n%s", errOut)
	}
	if len(messages(errOut)) != 0 {
		t.Errorf("stderr holds more than progress: %q", messages(errOut))
	}

	// --verbose gives every track its line, and stdout is the same either way:
	// the table and the totals, with no progress in them.
	cfg.verbose = true
	code, verboseOut, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Fatalf("--%s: exit %d: %s", flagVerbose, code, errOut)
	}
	lines = progressLines(errOut)
	if len(lines) != 3 || !strings.Contains(lines[1], progressIndent+"2/3") || !strings.Contains(lines[1], StatusComplete) {
		t.Errorf("--%s: want 3 progress lines, the second for the complete track:\n%s", flagVerbose, errOut)
	}
	if strings.Contains(errOut, msgNoLookup) {
		t.Errorf("--%s: every track has its line, so there is nothing to count:\n%s", flagVerbose, errOut)
	}
	if verboseOut != out {
		t.Errorf("stdout differs with --%s:\n%s\nwithout:\n%s", flagVerbose, verboseOut, out)
	}
	if len(progressLines(out)) != 0 || strings.Contains(out, msgPaced) || strings.Contains(out, msgNoLookup) {
		t.Errorf("stdout carries progress:\n%s", out)
	}
	var plan bytes.Buffer
	if err := Summary(&plan, &Plan{Unchanged: 1}); err != nil {
		t.Fatal(err)
	}
	totals := strings.SplitN(strings.TrimSpace(plan.String()), ", ", 3)[2]
	if !strings.HasPrefix(out, fmt.Sprintf("3 tracks to look up (%s: %s)\n", msgFields, AllFields())) || !strings.Contains(out, totals) {
		t.Errorf("stdout lacks its first line or the totals %q:\n%s", totals, out)
	}
}

// When the run ends on tracks that needed no lookup, one last line brings the
// count to the end.
func TestProgressEndsWithTheCountOfTracksThatNeededNoLookup(t *testing.T) {
	c, src := newCollection(t)
	doc := `<DJ_PLAYLISTS><COLLECTION Entries="2">` +
		trackXML("1", c.strong, GenericGenres[0], "", 0) +
		trackXML("3", c.complete, "", "", 0) +
		`</COLLECTION></DJ_PLAYLISTS>`
	if err := os.WriteFile(c.xml, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := c.config()
	cfg.dryRun = true
	_, _, errOut := run(t, cfg, src, "")
	lines := progressLines(errOut)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], progressIndent+"2/2") || !strings.Contains(lines[1], "1 "+msgNoLookup) {
		t.Errorf("want a last line %s2/2 saying 1 %s:\n%s", progressIndent, msgNoLookup, errOut)
	}
}

func TestTheVerboseFlagIsOffByDefault(t *testing.T) {
	var e bytes.Buffer
	if cfg, _, ok := parseFlags(nil, &e); !ok || cfg.verbose {
		t.Errorf("without the flag: ok %v, verbose %v; want it off", ok, cfg.verbose)
	}
	if cfg, _, ok := parseFlags([]string{"--" + flagVerbose}, &e); !ok || !cfg.verbose {
		t.Errorf("with --%s: ok %v, verbose %v; want it on (stderr %q)", flagVerbose, ok, cfg.verbose, e.String())
	}
}

// What a tag or an error holds must not break the line or run on for ever.
func TestAProgressLineIsSafeToPrintAndItsTrackIsCut(t *testing.T) {
	long := strings.Repeat("long title ", maxTrackWidth)
	line := progressLine(Progress{Done: 12, Total: 50, Track: "Art\x1b[31mist" + trackSeparator + long, Status: ReasonLookupFailed + ": a\nb\tc", LookedUp: true})
	if strings.ContainsFunc(line, unicode.IsControl) {
		t.Errorf("the line carries control characters: %q", line)
	}
	rest, ok := strings.CutPrefix(line, progressIndent+"12/50"+progressIndent)
	track, status, found := strings.Cut(rest, ellipsis+": ")
	if !ok || !found || len([]rune(track))+1 != maxTrackWidth || !strings.HasPrefix(status, ReasonLookupFailed) {
		t.Errorf("line = %q; want the count, the track cut to %d characters ending in %s, then the status", line, maxTrackWidth, ellipsis)
	}
}

// Before the first lookup the owner is told how fast it can go, for the
// sources this run asks and no others.
func TestThePaceNoteNamesTheSourcesInUseAndTheirIntervals(t *testing.T) {
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	alone := paceNote(realSources(testToken, cache, false))
	both := paceNote(realSources(testToken, cache, true))
	for _, want := range []string{msgPaced, SourceDiscogs, discogsInterval.String()} {
		if !strings.Contains(alone, want) || !strings.Contains(both, want) {
			t.Errorf("want %q in both notes:\n%s\n%s", want, alone, both)
		}
	}
	if strings.Contains(alone, SourceMusicBrainz) {
		t.Errorf("the note names a source that is not asked: %q", alone)
	}
	// After Discogs's part, MusicBrainz's own.
	_, rest, _ := strings.Cut(both, SourceDiscogs)
	if _, after, found := strings.Cut(rest, SourceMusicBrainz); !found || !strings.Contains(after, mbInterval.String()) {
		t.Errorf("the note for both sources lacks %s and its interval %v: %q", SourceMusicBrainz, mbInterval, both)
	}
	for _, note := range []string{alone, both} {
		if strings.Contains(note, testToken) || strings.Contains(note, "\n") || !strings.HasPrefix(note, progressIndent) {
			t.Errorf("note = %q; want one indented line without the token", note)
		}
	}
	// A track can take several requests of a source, and the note says how many.
	for _, src := range []paced{NewDiscogs(testToken, ""), NewMusicBrainz("")} {
		pace := src.Pacing()[0]
		if want := fmt.Sprintf(msgPerTrack, pace.PerTrack); pace.PerTrack < 2 || !strings.Contains(both, pace.Source+" "+fmt.Sprintf(msgPace, pace.Interval)+want) {
			t.Errorf("the note does not say %s may take %q: %q", pace.Source, want, both)
		}
	}
	// A source that is not paced gets no note.
	if note := paceNote(&fakeSource{}); note != "" {
		t.Errorf("an unpaced source got the note %q", note)
	}
}

// The real Discogs source, paced as in a real run but with its waits recorded
// instead of slept: the note comes first on stderr, and nowhere on stdout.
func TestThePaceNoteComesBeforeTheFirstLookup(t *testing.T) {
	c, _ := newCollection(t)
	discogs, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[]}`))
	})
	discogs.Interval = discogsInterval
	cfg := c.config()
	cfg.dryRun = true
	cache := mustLoad(t, filepath.Join(t.TempDir(), cacheFileName))
	code, out, errOut := run(t, cfg, lookupSource(discogs, nil, cache), "")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	first, _, _ := strings.Cut(errOut, "\n")
	if !strings.Contains(first, msgPaced) || !strings.Contains(first, discogsInterval.String()) || len(progressLines(errOut)) != 2 {
		t.Errorf("stderr = %q; want the pace note first, then the 2 tracks", errOut)
	}
	if strings.Contains(out, msgPaced) || strings.Contains(errOut, testToken) {
		t.Errorf("the note is on stdout, or stderr carries the token:\n%s\n%s", out, errOut)
	}
}

// The whole run: a track that is skipped and one whose lookup fails are listed
// by their path under the music folder, not by where that folder is.
func TestTheSummaryNamesTracksFromTheMusicFolderDown(t *testing.T) {
	c, src := newCollection(t)
	src.results = nil // the strong track finds nothing
	src.failing = map[Query]error{{Artist: mediumArtist, Title: mediumTitle}: errors.New("network down")}
	cfg := c.config()
	cfg.dryRun = true
	code, out, errOut := run(t, cfg, src, "")
	if code != exitPartial {
		t.Fatalf("exit %d, want %d: %s", code, exitPartial, errOut)
	}
	for _, want := range []string{
		"  " + filepath.Base(c.strong) + ": " + ReasonNoResults,
		"  " + filepath.Base(c.medium) + ": " + ReasonLookupFailed,
	} {
		if !oneLine(out, want) && !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, c.music) {
		t.Errorf("stdout shows where the music folder is (%s):\n%s", c.music, out)
	}
}

func TestTheFieldsFlagDefaultsToAllThree(t *testing.T) {
	var e bytes.Buffer
	cfg, _, ok := parseFlags(nil, &e)
	if !ok || cfg.fields != AllFields() {
		t.Errorf("fields = %s (ok %v), want all: %s", cfg.fields, ok, AllFields())
	}
	cfg, _, ok = parseFlags([]string{"--" + flagFields, strings.ToUpper(fieldGenre) + ", " + fieldYear}, &e)
	if want := (FieldSet{Genre: true, Year: true}); !ok || cfg.fields != want {
		t.Errorf("fields = %s (ok %v), want %s; stderr %q", cfg.fields, ok, want, e.String())
	}
}

// A field that does not exist is a usage error: the run ends in parseFlags,
// before there is a source to ask.
func TestAnUnknownFieldIsAUsageError(t *testing.T) {
	for _, bad := range []string{"bpm", "", fieldGenre + ",bpm", fieldGenre + ","} {
		var e bytes.Buffer
		_, code, ok := parseFlags([]string{"--dry-run", "--" + flagFields, bad}, &e)
		if ok || code != exitStopped {
			t.Errorf("--%s %q: ok %v, exit %d; want the run stopped with %d", flagFields, bad, ok, code, exitStopped)
		}
		if !strings.Contains(e.String(), "-"+flagFields) {
			t.Errorf("--%s %q: stderr = %q; want the flag named", flagFields, bad, e.String())
		}
		for _, name := range fieldNames {
			if !strings.Contains(e.String(), name) {
				t.Errorf("--%s %q: stderr does not list %q: %q", flagFields, bad, name, e.String())
			}
		}
	}
}

func TestHelpExplainsTheFieldsFlag(t *testing.T) {
	var e bytes.Buffer
	if _, code, ok := parseFlags([]string{"--help"}, &e); ok || code != exitOK {
		t.Fatalf("ok %v, exit %d", ok, code)
	}
	help := e.String()
	for _, want := range append([]string{"-" + flagFields, "--" + flagFields + " " + fieldGenre, "default"}, fieldNames...) {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q:\n%s", want, help)
		}
	}
}

// A run on genre alone: tracks are chosen by their genre, only a genre is
// proposed, and the table has no column for the fields left out.
func TestARunOnGenreAloneSelectsAndProposesOnlyGenres(t *testing.T) {
	c, src := newCollection(t)
	// A fourth track: a specific genre, no label, no year. Not for this run.
	specific := filepath.Join(c.music, "specific.mp3")
	writeMP3(t, specific, "Specific Artist", "Specific Track", Fields{Genre: "Techno"})
	doc, err := os.ReadFile(c.xml)
	if err != nil {
		t.Fatal(err)
	}
	const end = `</COLLECTION>`
	added := strings.Replace(string(doc), end, trackXML("4", specific, "Techno", "", 0)+end, 1)
	if added == string(doc) {
		t.Fatal("test is broken: the track was not added to the XML")
	}
	if err := os.WriteFile(c.xml, []byte(added), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := c.config()
	cfg.dryRun = true
	_, all, _ := run(t, cfg, src, "")
	allCalls := src.calls
	src.calls = 0
	cfg.fields = FieldSet{Genre: true}
	code, out, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	first, _, _ := strings.Cut(out, "\n")
	if want := fmt.Sprintf("2 tracks to look up (%s: %s)", msgFields, fieldGenre); first != want {
		t.Errorf("first line = %q, want %q", first, want)
	}
	if firstAll, _, _ := strings.Cut(all, "\n"); firstAll != fmt.Sprintf("3 tracks to look up (%s: %s)", msgFields, AllFields()) || allCalls != 3 {
		t.Errorf("with every field: first line %q after %d lookups; want 3 tracks and 3 lookups", firstAll, allCalls)
	}
	if src.calls != 2 {
		t.Errorf("%d lookups, want 2: the track with a specific genre is not looked up", src.calls)
	}
	header := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "TRACK") {
			header = line
		}
	}
	if !strings.Contains(header, columnGenre) || strings.Contains(header, columnLabel) || strings.Contains(header, columnYear) {
		t.Errorf("header = %q; want %s and neither %s nor %s", header, columnGenre, columnLabel, columnYear)
	}
	if !strings.Contains(out, arrow+" Deep House") || strings.Contains(out, "Strong Label") || strings.Contains(out, "2015") || strings.Contains(out, "Specific") {
		t.Errorf("want only genres proposed, and nothing of the track with a specific genre:\n%s", out)
	}
}
