package enrich

import (
	"io"
	"os"
	"strings"

	"github.com/bogem/id3v2/v2"
)

// FrameLabel is the ID3 frame holding the publisher, which is the label.
const FrameLabel = "TPUB"

// The other frames enrich reads, by ID. The IDs are the same in ID3v2.3 and
// ID3v2.4, except for the year, which has four.
const (
	frameArtist = "TPE1"
	frameTitle  = "TIT2"
	frameGenre  = "TCON"

	frameRecordingTime = "TDRC" // ID3v2.4
	frameYear          = "TYER" // ID3v2.3
	frameOriginalTime  = "TDOR" // ID3v2.4, original release
	frameOriginalYear  = "TORY" // ID3v2.3, original release
)

// Fields are the three tags enrich changes.
type Fields struct{ Genre, Label, Year string }

type fileTags struct {
	Artist, Title string
	Fields
}

// yearFrames are tried in this order, whatever the tag's version: taggers put
// v2.3 frames in v2.4 tags and the reverse.
var yearFrames = []string{frameRecordingTime, frameYear, frameOriginalTime, frameOriginalYear}

// readFrames are the only frames parsed; everything else, embedded artwork
// above all, is skipped without being read into memory.
var readFrames = append([]string{frameArtist, frameTitle, frameGenre, FrameLabel}, yearFrames...)

// parseTag reads the ID3v2 tag at the start of rd, parsing only readFrames.
// (ParseFrames takes descriptions or, as here, frame IDs.)
func parseTag(rd io.Reader) (*id3v2.Tag, error) {
	return id3v2.ParseReader(rd, id3v2.Options{Parse: true, ParseFrames: readFrames})
}

func fieldsOf(tag *id3v2.Tag) Fields {
	return Fields{
		Genre: clean(tag.GetTextFrame(frameGenre).Text, true),
		Label: clean(tag.GetTextFrame(FrameLabel).Text, true),
		Year:  yearOf(tag),
	}
}

// yearOf is the first year frame with a value. A year of zeros is no year.
func yearOf(tag *id3v2.Tag) string {
	for _, id := range yearFrames {
		if y := clean(tag.GetTextFrame(id).Text, true); strings.Trim(y, "0") != "" {
			return y
		}
	}
	return ""
}

// readFile reads the tags enrich works with, cleaned. It opens the file itself
// rather than through id3v2.Open, which leaves the file open when parsing fails.
func readFile(path string) (fileTags, error) {
	f, err := os.Open(path)
	if err != nil {
		return fileTags{}, err
	}
	defer f.Close()
	tag, err := parseTag(f)
	if err != nil {
		return fileTags{}, err
	}
	return fileTags{
		Artist: clean(tag.GetTextFrame(frameArtist).Text, false),
		Title:  clean(tag.GetTextFrame(frameTitle).Text, false),
		Fields: fieldsOf(tag),
	}, nil
}

// clean tidies tag text, which ID3v2.4 may hold as several values joined by
// NUL. With firstValue it returns the first value that is not blank (genre,
// label, year: one value is written back); without, all values joined by spaces
// (artist, title: every word helps the search). Either way the result is
// trimmed, so a lone or trailing NUL never passes for content.
func clean(s string, firstValue bool) string {
	if !firstValue {
		return strings.TrimSpace(strings.ReplaceAll(s, "\x00", " "))
	}
	for _, v := range strings.Split(s, "\x00") {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
