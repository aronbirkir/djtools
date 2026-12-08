package enrich

import (
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/aronbirkir/djtools/internal/rekordbox"
)

// Track is a library track chosen for enrichment.
type Track struct {
	ID   string
	Path string
	// Rel is Path from the music folder down ("Disco/x.mp3"), for naming the
	// track to the owner; "" when Path is not under the music folder.
	Rel    string
	Artist string // from the XML; the file's own tags win when both exist
	Title  string
	// The library's own values, used for a field the file's tags leave empty
	// (a file with only an ID3v1 tag reads as empty throughout).
	Genre string
	Label string
	Year  int // 0 when missing
}

// Select returns the .mp3 tracks under musicDir (and under folder, when
// non-empty) that need work in one of the chosen fields: a generic genre, a
// missing label, a missing year. This is a cheap pre-filter on the XML; Build
// re-checks each file's own tags.
func Select(c *rekordbox.Collection, musicDir string, host rekordbox.Host, folder string, fields FieldSet) []Track {
	var out []Track
	for _, t := range libraryTracks(c, musicDir, host) {
		if folder != "" && !within(t.Path, folder) {
			continue
		}
		year := ""
		if t.Year != 0 {
			year = strconv.Itoa(t.Year)
		}
		if !fields.needsWork(Fields{Genre: t.Genre, Label: t.Label, Year: year}) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// libraryTracks is every .mp3 track of the library whose file is under
// musicDir, whether it needs work or not, in the library's order.
func libraryTracks(c *rekordbox.Collection, musicDir string, host rekordbox.Host) []Track {
	var out []Track
	seen := map[string]bool{}
	for _, t := range c.Tracks {
		loc := rekordbox.ClassifyLocation(t.Location, musicDir, host)
		if loc.Kind != rekordbox.KindLocal {
			continue
		}
		if !strings.EqualFold(filepath.Ext(loc.Path), ".mp3") {
			continue
		}
		// AppleDouble sidecars ("._x.mp3") are not music; rename skips them too.
		if strings.HasPrefix(filepath.Base(loc.Path), ".") {
			continue
		}
		// The same file listed twice yields one Track; the first entry wins.
		key := fold(loc.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Track{ID: t.TrackID, Path: loc.Path, Rel: relativeTo(loc.Path, musicDir), Artist: t.Artist, Title: t.Name,
			Genre: t.Genre, Label: t.Label, Year: t.Year})
	}
	return out
}

// relativeTo is path from dir down, or "" when path is not inside dir. The
// two are compared the way within compares them, folded name by name, so a
// folder spelled in another case or another Unicode form is still the folder;
// what is returned is the rest of path as path spells it.
func relativeTo(path, dir string) string {
	if dir == "" {
		return ""
	}
	sep := string(filepath.Separator)
	p, d := filepath.Clean(path), filepath.Clean(dir)
	names := strings.Split(p, sep)
	under := strings.Split(strings.TrimSuffix(d, sep), sep) // the root ends in a separator
	if len(names) <= len(under) {
		return ""
	}
	for i, name := range under {
		if fold(names[i]) != fold(name) {
			return ""
		}
	}
	return strings.Join(names[len(under):], sep)
}

// within reports whether path is dir or sits inside it. Both are folded the
// way rename folds names (NFC, lower case), so differently spelled forms of the
// same folder agree.
func within(path, dir string) bool {
	p, d := fold(filepath.Clean(path)), fold(filepath.Clean(dir))
	if p == d {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(d, sep) { // the root already ends in one
		d += sep
	}
	return strings.HasPrefix(p, d)
}

func fold(p string) string {
	return strings.ToLower(norm.NFC.String(p))
}
