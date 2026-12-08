package enrich

import (
	"io"
	"os"
	"strings"
	"time"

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

// FileState is what a file was when it was read: enough to tell, later, that
// the path still holds that file. Artist and Title are the file's own tags,
// cleaned, never the library's. An entry made from a file carries it
// (Entry.Planned), and Apply writes only to a file in exactly that state.
type FileState struct {
	Artist, Title string
	Size          int64
	ModTime       time.Time
}

// known reports whether s was taken from a file at all: the zero FileState,
// of an entry made by hand, must never pass for "nothing has changed".
func (s FileState) known() bool { return !s.ModTime.IsZero() }

// same reports whether s and other are one state.
func (s FileState) same(other FileState) bool {
	return s.Artist == other.Artist && s.Title == other.Title &&
		s.Size == other.Size && s.ModTime.Equal(other.ModTime)
}

// readFile reads the tags enrich works with, cleaned. It opens the file itself
// rather than through id3v2.Open, which leaves the file open when parsing fails.
func readFile(path string) (fileTags, error) {
	tags, _, err := readState(path)
	return tags, err
}

// readState is readFile together with the state the file was read in.
func readState(path string) (fileTags, FileState, error) {
	f, err := os.Open(path)
	if err != nil {
		return fileTags{}, FileState{}, err
	}
	defer f.Close()
	return readOpen(f)
}

// readOpen reads the tags and the state of f, an open file, from its start.
// Size and modification time are taken before the tags are read, from the
// same open file, so they are those of the bytes that were parsed.
func readOpen(f *os.File) (fileTags, FileState, error) {
	info, err := f.Stat()
	if err != nil {
		return fileTags{}, FileState{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fileTags{}, FileState{}, err
	}
	tag, err := parseTag(f)
	if err != nil {
		return fileTags{}, FileState{}, err
	}
	tags := fileTags{
		Artist: clean(tag.GetTextFrame(frameArtist).Text, false),
		Title:  clean(tag.GetTextFrame(frameTitle).Text, false),
		Fields: fieldsOf(tag),
	}
	return tags, FileState{Artist: tags.Artist, Title: tags.Title, Size: info.Size(), ModTime: info.ModTime()}, nil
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
