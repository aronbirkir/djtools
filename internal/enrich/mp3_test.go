package enrich

import (
	"os"
	"testing"

	"github.com/bogem/id3v2/v2"
)

const fakeAudio = "not-real-audio-bytes"

// writeMP3 creates path as a tiny file carrying the given tags.
func writeMP3(t *testing.T, path, artist, title string, f Fields) {
	t.Helper()
	if err := os.WriteFile(path, []byte(fakeAudio), 0o644); err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tag.Close()
	tag.SetArtist(artist)
	tag.SetTitle(title)
	if f.Genre != "" {
		tag.SetGenre(f.Genre)
	}
	if f.Label != "" {
		tag.AddTextFrame(FrameLabel, tag.DefaultEncoding(), f.Label)
	}
	if f.Year != "" {
		tag.SetYear(f.Year)
	}
	if err := tag.Save(); err != nil {
		t.Fatal(err)
	}
}

func readBack(t *testing.T, path string) fileTags {
	t.Helper()
	ft, err := readFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return ft
}
