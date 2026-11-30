package enrich

import (
	"bytes"
	"context"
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
	code, out, errOut := run(t, cfg, src, "")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Deep House") {
		t.Errorf("output lacks the proposed genre:\n%s", out)
	}
	if got := readBack(t, c.strong).Genre; got != GenericGenres[0] {
		t.Errorf("dry run changed the genre to %q", got)
	}
}

func TestWithoutDryRunTheTagWritingIsNotAvailableYet(t *testing.T) {
	c, src := newCollection(t)
	code, _, _ := run(t, c.config(), src, "")
	if code != exitStopped {
		t.Errorf("exit %d, want %d", code, exitStopped)
	}
}

func TestLimitAndFolderNarrowTheRun(t *testing.T) {
	c, src := newCollection(t)
	cfg := c.config()
	cfg.dryRun = true
	cfg.limit = 1
	_, out, _ := run(t, cfg, src, "")
	if strings.Contains(out, "Medium Track") && strings.Contains(out, "Strong Track") {
		t.Errorf("--limit 1 should look at one track only:\n%s", out)
	}

	cfg = c.config()
	cfg.dryRun = true
	cfg.folder = filepath.Join(c.music, "nowhere")
	_, out, _ = run(t, cfg, src, "")
	if strings.Contains(out, "Track") {
		t.Errorf("a folder with no tracks should list none:\n%s", out)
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
