package enrich

import (
	"testing"

	"github.com/aronbirkir/djtools/internal/rekordbox"
)

func TestSelect(t *testing.T) {
	const music = "/music"
	loc := func(p string) string { return "file://localhost" + p }
	c := &rekordbox.Collection{Tracks: []rekordbox.Track{
		{TrackID: "1", Location: loc("/music/a/generic.mp3"), Genre: GenericGenres[0], Label: "L", Year: 2001},
		{TrackID: "2", Location: loc("/music/a/complete.mp3"), Genre: "Deep House", Label: "L", Year: 2001},
		{TrackID: "3", Location: loc("/music/b/nolabel.mp3"), Genre: "Deep House", Year: 2001},
		{TrackID: "4", Location: loc("/music/b/noyear.mp3"), Genre: "Deep House", Label: "L"},
		{TrackID: "5", Location: loc("/music/b/generic.flac"), Genre: ""},
		{TrackID: "6", Location: loc("/C:/music/win.mp3"), Genre: ""},
		{TrackID: "7", Location: loc("/elsewhere/x.mp3"), Genre: ""},
		{TrackID: "8", Location: "tidal:tracks:1", Genre: ""},
	}}

	ids := func(ts []Track) []string {
		var out []string
		for _, t := range ts {
			out = append(out, t.ID)
		}
		return out
	}
	equal := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	got := Select(c, music, rekordbox.HostPOSIX, "")
	if want := []string{"1", "3", "4"}; !equal(ids(got), want) {
		t.Errorf("Select = %v, want %v", ids(got), want)
	}
	if got[0].Path != "/music/a/generic.mp3" {
		t.Errorf("Path = %q", got[0].Path)
	}
	got = Select(c, music, rekordbox.HostPOSIX, "/music/b")
	if want := []string{"3", "4"}; !equal(ids(got), want) {
		t.Errorf("Select with folder = %v, want %v", ids(got), want)
	}
	got = Select(c, music, rekordbox.HostPOSIX, "/music/B")
	if len(got) != 2 {
		t.Errorf("folder match must ignore case, got %v", ids(got))
	}
}
