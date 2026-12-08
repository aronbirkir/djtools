package enrich

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bogem/id3v2/v2"
)

// writeFrames creates path with an ID3v2 tag of the given version (3 or 4)
// holding exactly the given text frames.
func writeFrames(t *testing.T, path string, version byte, frames map[string]string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(fakeAudio), 0o644); err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	tag.SetVersion(version)
	for id, text := range frames {
		tag.AddTextFrame(id, tag.DefaultEncoding(), text)
	}
	if err := tag.Save(); err != nil {
		t.Fatal(err)
	}
	tag.Close()

	// Check the fixture is what the test thinks it is.
	tag, err = id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tag.Close()
	if tag.Version() != version {
		t.Fatalf("fixture has an ID3v2.%d tag, want ID3v2.%d", tag.Version(), version)
	}
}

func TestYearIsReadFromAnyYearFrameInEitherTagVersion(t *testing.T) {
	const year, other = "2015", "1999"
	tests := []struct {
		name    string
		version byte
		frames  map[string]string
	}{
		{"v2.4 recording time", 4, map[string]string{frameRecordingTime: year}},
		{"v2.4 carrying only the v2.3 year frame", 4, map[string]string{frameYear: year}},
		{"v2.3 year", 3, map[string]string{frameYear: year}},
		{"v2.3 carrying only the v2.4 recording time", 3, map[string]string{frameRecordingTime: year}},
		{"v2.4 original release time only", 4, map[string]string{frameOriginalTime: year}},
		{"v2.3 original release year only", 3, map[string]string{frameOriginalYear: year}},
		{"recording time before year", 3, map[string]string{frameRecordingTime: year, frameYear: other}},
		{"year before original release time", 4, map[string]string{frameYear: year, frameOriginalTime: other}},
		{"original release time before original year", 4, map[string]string{frameOriginalTime: year, frameOriginalYear: other}},
		{"an all-zero frame is passed over", 4, map[string]string{frameRecordingTime: "0000", frameYear: year}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeFrames(t, path, tc.version, tc.frames)
			if got := readBack(t, path).Year; got != year {
				t.Errorf("Year = %q, want %q", got, year)
			}
		})
	}
}

func TestTagTextIsCleaned(t *testing.T) {
	const nul = "\x00"
	generic := GenericGenres[0]
	tests := []struct {
		name   string
		frames map[string]string
		want   fileTags
	}{
		{"multiple artists and titles are joined by spaces",
			map[string]string{frameArtist: "First" + nul + "Second", frameTitle: " One" + nul + "Two "},
			fileTags{Artist: "First Second", Title: "One Two"}},
		{"the first genre, label and year of several",
			map[string]string{frameGenre: generic + nul + "Techno", FrameLabel: "Label A" + nul + "Label B", frameRecordingTime: "2001" + nul + "2002"},
			fileTags{Fields: Fields{Genre: generic, Label: "Label A", Year: "2001"}}},
		{"empty leading values are passed over",
			map[string]string{frameGenre: nul + " Techno ", FrameLabel: " " + nul + nul + "Label B"},
			fileTags{Fields: Fields{Genre: "Techno", Label: "Label B"}}},
		{"a lone NUL is no value",
			map[string]string{frameGenre: nul, FrameLabel: nul, frameRecordingTime: nul},
			fileTags{}},
		{"a trailing NUL is dropped",
			map[string]string{frameGenre: generic + nul, FrameLabel: "Label A" + nul},
			fileTags{Fields: Fields{Genre: generic, Label: "Label A"}}},
		{"a year of zeros is no year",
			map[string]string{frameRecordingTime: "0000"},
			fileTags{}},
		{"a single zero is no year",
			map[string]string{frameYear: " 0 "},
			fileTags{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeFrames(t, path, 4, tc.frames)
			if got := readBack(t, path); got != tc.want {
				t.Errorf("read %+q, want %+q", got, tc.want)
			}
		})
	}
}

// openFiles counts this process's open file descriptors.
func openFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Skipf("cannot count open files here: %v", err)
	}
	return len(entries)
}

func TestReadFileClosesTheFileWhenTheTagIsBroken(t *testing.T) {
	// An ID3v2.2 header: the library rejects the version after opening the file.
	path := filepath.Join(t.TempDir(), "old.mp3")
	if err := os.WriteFile(path, []byte("ID3\x02\x00\x00\x00\x00\x00\x0a"+strings.Repeat("\x00", 10)+fakeAudio), 0o644); err != nil {
		t.Fatal(err)
	}
	const reads = 20
	before := openFiles(t)
	for i := 0; i < reads; i++ {
		if _, err := readFile(path); err == nil {
			t.Fatal("test is broken: the file was read without an error")
		}
	}
	if leaked := openFiles(t) - before; leaked > 0 {
		t.Errorf("%d files left open after %d failed reads", leaked, reads)
	}
}

func TestParseTagSkipsFramesEnrichDoesNotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "art.mp3")
	if err := os.WriteFile(path, []byte(fakeAudio), 0o644); err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	tag.AddAttachedPicture(id3v2.PictureFrame{
		Encoding: id3v2.EncodingUTF8, MimeType: "image/jpeg", PictureType: id3v2.PTFrontCover,
		Picture: []byte(strings.Repeat("artwork", 1000)),
	})
	tag.AddTextFrame(frameArtist, tag.DefaultEncoding(), testArtist)
	tag.AddTextFrame(FrameLabel, tag.DefaultEncoding(), "Test Label")
	if err := tag.Save(); err != nil {
		t.Fatal(err)
	}
	tag.Close()

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	parsed, err := parseTag(f)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.GetTextFrame(frameArtist).Text; got != testArtist {
		t.Errorf("artist = %q, want %q", got, testArtist)
	}
	if n := len(parsed.GetFrames(parsed.CommonID("Attached picture"))); n != 0 {
		t.Errorf("parsed %d picture frames; artwork should be skipped", n)
	}
	for id := range parsed.AllFrames() {
		if !contains(readFrames, id) {
			t.Errorf("parsed frame %s, which enrich does not read", id)
		}
	}
	if got := readBack(t, path); got.Artist != testArtist || got.Label != "Test Label" {
		t.Errorf("readFile = %+v", got)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
