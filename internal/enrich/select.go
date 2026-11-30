package enrich

import (
	"path/filepath"
	"strings"

	"github.com/aronbirkir/djtools/internal/rekordbox"
)

// Track is a library track chosen for enrichment.
type Track struct {
	ID     string
	Path   string
	Artist string // from the XML; the file's own tags win when both exist
	Title  string
}

// Select returns the .mp3 tracks under musicDir (and under folder, when
// non-empty) whose genre is generic or whose label or year is missing. This is
// a cheap pre-filter on the XML; Build re-checks each file's own tags.
func Select(c *rekordbox.Collection, musicDir string, host rekordbox.Host, folder string) []Track {
	var out []Track
	for _, t := range c.Tracks {
		loc := rekordbox.ClassifyLocation(t.Location, musicDir, host)
		if loc.Kind != rekordbox.KindLocal {
			continue
		}
		if !strings.EqualFold(filepath.Ext(loc.Path), ".mp3") {
			continue
		}
		if folder != "" && !within(loc.Path, folder) {
			continue
		}
		if !IsGeneric(t.Genre) && t.Label != "" && t.Year != 0 {
			continue
		}
		out = append(out, Track{ID: t.TrackID, Path: loc.Path, Artist: t.Artist, Title: t.Name})
	}
	return out
}

func within(path, dir string) bool {
	p, d := strings.ToLower(filepath.Clean(path)), strings.ToLower(filepath.Clean(dir))
	return p == d || strings.HasPrefix(p, d+string(filepath.Separator))
}
