package rekordbox

import (
	"strings"
	"testing"
)

func TestParseReadsLabel(t *testing.T) {
	const label = "Test Label"
	doc := `<DJ_PLAYLISTS><COLLECTION Entries="1"><TRACK TrackID="1" Name="A" Label="` + label + `"/></COLLECTION></DJ_PLAYLISTS>`
	c, err := Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Tracks[0].Label; got != label {
		t.Errorf("Label = %q, want %q", got, label)
	}
}
