package enrich

import (
	"path/filepath"
	"reflect"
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
		{TrackID: "6", Location: "file://localhostC:/music/win.mp3", Genre: ""},
		{TrackID: "7", Location: loc("/elsewhere/x.mp3"), Genre: ""},
		{TrackID: "8", Location: "file://localhosttidal:tracks:62303032", Genre: ""},
		{TrackID: "9", Location: loc("/music/bb/generic.mp3"), Genre: ""},
		{TrackID: "10", Location: loc("/music/b/._appledouble.mp3"), Genre: ""},
		{TrackID: "11", Location: loc("/music/b/blanklabel.mp3"), Genre: "Deep House", Label: " \t", Year: 2001},
		{TrackID: "12", Location: loc("/music/b/nolabel.mp3"), Genre: "", Artist: "duplicate"},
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

	got := Select(c, music, rekordbox.HostPOSIX, "", AllFields())
	if want := []string{"1", "3", "4", "9", "11"}; !equal(ids(got), want) {
		t.Errorf("Select = %v, want %v", ids(got), want)
	}
	if got[0].Path != "/music/a/generic.mp3" {
		t.Errorf("Path = %q", got[0].Path)
	}
	// So does the path as the owner knows it, from the music folder down.
	if want := filepath.Join("a", "generic.mp3"); got[0].Rel != want {
		t.Errorf("Rel = %q, want %q", got[0].Rel, want)
	}
	// The library's values travel with the track.
	src := c.Tracks[0]
	if got[0].Genre != src.Genre || got[0].Label != src.Label || got[0].Year != src.Year {
		t.Errorf("track carries genre %q label %q year %d, want %q %q %d",
			got[0].Genre, got[0].Label, got[0].Year, src.Genre, src.Label, src.Year)
	}
	got = Select(c, music, rekordbox.HostPOSIX, "/music/b", AllFields())
	if want := []string{"3", "4", "11"}; !equal(ids(got), want) {
		t.Errorf("Select with folder = %v, want %v", ids(got), want)
	}
	got = Select(c, music, rekordbox.HostPOSIX, "/music/B", AllFields())
	if want := []string{"3", "4", "11"}; !equal(ids(got), want) {
		t.Errorf("folder match must ignore case, got %v, want %v", ids(got), want)
	}
}

func TestWithin(t *testing.T) {
	tests := []struct {
		name, path, dir string
		want            bool
	}{
		{"inside", "/music/b/x.mp3", "/music/b", true},
		{"sibling with shared prefix", "/music/bb/x.mp3", "/music/b", false},
		{"root contains everything", "/music/b/x.mp3", "/", true},
		{"trailing separator on dir", "/music/b/x.mp3", "/music/b/", true},
		{"case", "/music/B/x.mp3", "/music/b", true},
		{"NFC path, NFD dir", "/music/Bj\u00f6rk/x.mp3", "/music/Bjo\u0308rk", true},
		{"NFD path, NFC dir", "/music/Bjo\u0308rk/x.mp3", "/music/Bj\u00f6rk", true},
		{"the dir itself", "/music/b", "/music/b", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := within(tc.path, tc.dir); got != tc.want {
				t.Errorf("within(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
			}
		})
	}
}

func TestRelativeTo(t *testing.T) {
	for _, tc := range []struct{ path, dir, want string }{
		{"/music/Disco/x.mp3", "/music", filepath.Join("Disco", "x.mp3")},
		{"/music/x.mp3", "/music/", "x.mp3"},
		// Not under the folder: there is no relative name to show.
		{"/elsewhere/x.mp3", "/music", ""},
		{"/musical/x.mp3", "/music", ""},
		{"/music", "/music", ""},
		{"/music/x.mp3", "", ""},
	} {
		if got := relativeTo(tc.path, tc.dir); got != tc.want {
			t.Errorf("relativeTo(%q, %q) = %q, want %q", tc.path, tc.dir, got, tc.want)
		}
	}
}

// Each chosen field selects the tracks that lack it by the XML, and no others.
func TestSelectLooksOnlyAtTheChosenFields(t *testing.T) {
	const music = "/music"
	loc := func(name string) string { return "file://localhost/music/" + name + ".mp3" }
	c := &rekordbox.Collection{Tracks: []rekordbox.Track{
		{TrackID: "generic", Location: loc("1"), Genre: GenericGenres[0], Label: "L", Year: 2001},
		{TrackID: "no label", Location: loc("2"), Genre: "Deep House", Year: 2001},
		{TrackID: "no year", Location: loc("3"), Genre: "Deep House", Label: "L"},
		{TrackID: "generic, no label", Location: loc("4"), Genre: GenericGenres[1], Year: 2001},
		{TrackID: "complete", Location: loc("5"), Genre: "Deep House", Label: "L", Year: 2001},
		{TrackID: "nothing", Location: loc("6")},
	}}
	for _, tc := range []struct {
		fields FieldSet
		want   []string
	}{
		{FieldSet{Genre: true}, []string{"generic", "generic, no label", "nothing"}},
		{FieldSet{Label: true}, []string{"no label", "generic, no label", "nothing"}},
		{FieldSet{Year: true}, []string{"no year", "nothing"}},
		{FieldSet{Genre: true, Label: true}, []string{"generic", "no label", "generic, no label", "nothing"}},
		{AllFields(), []string{"generic", "no label", "no year", "generic, no label", "nothing"}},
	} {
		var got []string
		for _, track := range Select(c, music, rekordbox.HostPOSIX, "", tc.fields) {
			got = append(got, track.ID)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("fields %s: selected %q, want %q", tc.fields, got, tc.want)
		}
	}
}
