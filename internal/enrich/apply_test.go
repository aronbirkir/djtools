package enrich

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bogem/id3v2/v2"
)

// mustRead is the whole of the file at path.
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeMPEG starts as MPEG audio does: a frame header (MPEG-1 layer III,
// 128 kbit/s, 44.1 kHz). A file with no tag must start so to be given one.
const fakeMPEG = "\xff\xfb\x90\x64" + fakeAudio

// id3v1Trailer is an ID3v1 tag, which sits at the end of a file.
var id3v1Trailer = append([]byte("TAG"), bytes.Repeat([]byte{' '}, 125)...)

// entryFor is an entry proposing add for the file at path, planned just now:
// File and Planned are what readState finds there.
func entryFor(t *testing.T, path string, add Fields) Entry {
	t.Helper()
	tags, state, err := readState(path)
	if err != nil {
		t.Fatal(err)
	}
	return Entry{Path: path, Old: tags.Fields, File: tags.Fields, Planned: state, New: add}
}

// wantRefused applies e and fails the test unless it is the one failure, for
// reason (with or without detail), and the file at path still holds before.
func wantRefused(t *testing.T, e Entry, reason, path string, before []byte) {
	t.Helper()
	res := Apply([]Entry{e})
	if res.Written != 0 || len(res.Failures) != 1 {
		t.Fatalf("result %+v", res)
	}
	if got := res.Failures[0].Reason; got != reason && !strings.HasPrefix(got, reason+": ") {
		t.Errorf("reason %q, want %q", got, reason)
	}
	if !bytes.Equal(mustRead(t, path), before) {
		t.Error("the file was changed")
	}
	wantOnlyFile(t, filepath.Dir(path), filepath.Base(path))
}

// mustApply applies one entry and fails the test unless it was written.
func mustApply(t *testing.T, e Entry) {
	t.Helper()
	if res := Apply([]Entry{e}); res.Written != 1 || len(res.Failures) != 0 {
		t.Fatalf("result %+v", res)
	}
}

// fullTag reads every frame of the file at path with the id3v2 library, which
// shares no code with the write step.
func fullTag(t *testing.T, path string) *id3v2.Tag {
	t.Helper()
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tag.Close() })
	return tag
}

// rawSize is n as an ID3v2 frame size: four plain bytes in v2.3, four
// synchsafe (seven-bit) bytes in v2.4.
func rawSize(version byte, n int) []byte {
	if version == 4 {
		return []byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
	}
	return []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
}

// rawFrame is one frame as it lies in a file.
func rawFrame(version byte, id string, flags [2]byte, body []byte) []byte {
	b := append([]byte(id), rawSize(version, len(body))...)
	b = append(b, flags[:]...)
	return append(b, body...)
}

// rawFile is a file with a tag of the given version and header flags, made of
// parts (frames, padding, anything), followed by fakeAudio.
func rawFile(version, flags byte, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	b := append([]byte(id3Marker), version, 0, flags)
	b = append(b, rawSize(4, len(body))...) // the tag's size is synchsafe in both versions
	b = append(b, body...)
	return append(b, fakeAudio...)
}

func writeRaw(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// latin1 is a text frame's body in ISO-8859-1, as most v2.3 taggers write it:
// no terminator. The text must be ASCII.
func latin1(text string) []byte { return append([]byte{0}, text...) }

// utf8Text is a text frame's body in UTF-8, which only ID3v2.4 has.
func utf8Text(text string) []byte { return append([]byte{3}, text...) }

// utf16Text is a text frame's body in UTF-16, little-endian after its
// byte-order mark. The text must be within the basic plane.
func utf16Text(text string) []byte {
	b := []byte{1, 0xff, 0xfe}
	for _, r := range text {
		b = append(b, byte(r), byte(r>>8))
	}
	return b
}

// plainText is the body an ASCII value is expected to be written with.
func plainText(version byte, text string) []byte {
	if version == 4 {
		return utf8Text(text)
	}
	return latin1(text)
}

// ownYearFrame is where a tag of the version keeps the year, by the ID3
// specifications.
func ownYearFrame(version byte) string {
	if version == 4 {
		return frameRecordingTime
	}
	return frameYear
}

func TestApplyWritesOnlyTheProposedFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	old := Fields{Genre: GenericGenres[0], Label: "Kept Label"}
	writeMP3(t, path, testArtist, testTitle, old)

	mustApply(t, entryFor(t, path, Fields{Genre: "Deep House", Year: "2015"}))
	got := readBack(t, path)
	if got.Genre != "Deep House" || got.Year != "2015" {
		t.Errorf("tags = %+v", got.Fields)
	}
	if got.Label != "Kept Label" {
		t.Errorf("Label = %q; a field with no proposed value must be left alone", got.Label)
	}
	if got.Artist != testArtist || got.Title != testTitle {
		t.Errorf("artist/title changed: %q / %q", got.Artist, got.Title)
	}
}

func TestApplyKeepsTheAudio(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	mustApply(t, entryFor(t, path, Fields{Label: "New Label"}))
	if !strings.HasSuffix(string(mustRead(t, path)), fakeAudio) {
		t.Error("the audio bytes after the tag were not preserved")
	}
	if got := readBack(t, path).Label; got != "New Label" {
		t.Errorf("Label = %q", got)
	}
}

func TestApplyKeepsArtworkAndComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{Genre: GenericGenres[0]})
	picture := []byte(strings.Repeat("artwork", 1000))
	const comment = "8A - Energy 6"
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	tag.AddAttachedPicture(id3v2.PictureFrame{
		Encoding: id3v2.EncodingUTF8, MimeType: "image/jpeg", PictureType: id3v2.PTFrontCover, Picture: picture,
	})
	tag.AddCommentFrame(id3v2.CommentFrame{Encoding: id3v2.EncodingUTF8, Language: "eng", Text: comment})
	if err := tag.Save(); err != nil {
		t.Fatal(err)
	}
	tag.Close()

	mustApply(t, entryFor(t, path, Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}))

	after := fullTag(t, path)
	pictures := after.GetFrames(after.CommonID("Attached picture"))
	if len(pictures) != 1 || !bytes.Equal(pictures[0].(id3v2.PictureFrame).Picture, picture) {
		t.Errorf("the artwork was not preserved: %d picture frames", len(pictures))
	}
	comments := after.GetFrames(after.CommonID("Comments"))
	if len(comments) != 1 || comments[0].(id3v2.CommentFrame).Text != comment {
		t.Errorf("the comment was not preserved: %v", comments)
	}
	if after.Artist() != testArtist || after.Title() != testTitle {
		t.Errorf("artist/title changed: %q / %q", after.Artist(), after.Title())
	}
}

// Frames Apply does not write must come out exactly as they went in, whatever
// is in them: text in UTF-16 (which the id3v2 library re-encodes when it
// writes a tag), frames with flags set, frames the library does not know.
func TestApplyLeavesOtherFramesByteForByte(t *testing.T) {
	utf16 := func(s string) []byte { // little-endian with a byte-order mark
		b := []byte{0xff, 0xfe}
		for _, r := range s {
			b = append(b, byte(r), byte(r>>8))
		}
		return b
	}
	for _, version := range []byte{3, 4} {
		t.Run("v2."+string('0'+version), func(t *testing.T) {
			kept := [][]byte{
				rawFrame(version, frameTitle, [2]byte{}, append([]byte{1}, utf16(testTitle)...)),
				rawFrame(version, frameArtist, [2]byte{}, latin1(testArtist)),
				// A comment: encoding, language, description, terminator, text.
				rawFrame(version, "COMM", [2]byte{}, bytes.Join([][]byte{{1}, []byte("eng"), utf16(""), {0, 0}, utf16("8A - Energy 6")}, nil)),
				rawFrame(version, "PRIV", [2]byte{0x40, 0}, []byte("owner\x00\x01\x02\x03binary")),
				rawFrame(version, "GEOB", [2]byte{}, bytes.Repeat([]byte{0xfe, 0x00, 0xff}, 300)),
				rawFrame(version, "TXXX", [2]byte{}, append([]byte{1}, append(utf16("KEY"), append([]byte{0, 0}, utf16("8A")...)...)...)),
			}
			replaced := rawFrame(version, frameGenre, [2]byte{}, latin1(GenericGenres[0]))
			padding := make([]byte, 512)
			parts := append([][]byte{kept[0], kept[1], replaced}, kept[2:]...)
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, rawFile(version, 0, append(parts, padding)...))

			mustApply(t, entryFor(t, path, Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}))

			after := mustRead(t, path)
			at := 0
			for i, frame := range kept {
				found := bytes.Index(after[at:], frame)
				if found < 0 {
					t.Fatalf("frame %d (%s) is not in the file as it was, or not in its old order", i, frame[:4])
				}
				at += found + len(frame)
			}
			if bytes.Contains(after, replaced) {
				t.Error("the old genre frame is still in the file")
			}
			if !bytes.HasSuffix(after, []byte(fakeAudio)) {
				t.Error("the audio bytes after the tag were not preserved")
			}
			got := readBack(t, path)
			want := fileTags{Artist: testArtist, Title: testTitle, Fields: Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}}
			if got != want {
				t.Errorf("read %+v, want %+v", got, want)
			}
			if v := fullTag(t, path).Version(); v != version {
				t.Errorf("the tag is now ID3v2.%d, was ID3v2.%d", v, version)
			}
		})
	}
}

func TestApplySkipsFilesChangedSincePlanning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{Genre: "Techno"})
	e := entryFor(t, path, Fields{Genre: "Deep House"})
	e.File = Fields{Genre: GenericGenres[0]} // what the plan saw; the file's genre has since changed
	e.Old = e.File
	before := mustRead(t, path)

	res := Apply([]Entry{e})
	if res.Written != 0 || len(res.Failures) != 1 || res.Failures[0].Reason != ReasonChanged {
		t.Errorf("result %+v", res)
	}
	if len(res.Failures) == 1 && res.Failures[0].Path != path {
		t.Errorf("the failure's Path = %q, want the file's path", res.Failures[0].Path)
	}
	if !bytes.Equal(mustRead(t, path), before) {
		t.Error("a changed file was modified anyway")
	}
}

// Old may hold what the rekordbox library says rather than what is in the
// file. Only File is what the file was planned from.
func TestApplyDoesNotTakeALibraryValueForAChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	file := Fields{Genre: GenericGenres[0]}
	writeMP3(t, path, testArtist, testTitle, file)
	old := Fields{Genre: GenericGenres[0], Label: "Label From The Library", Year: "1999"}

	e := entryFor(t, path, Fields{Genre: "Deep House"})
	e.Old = old
	mustApply(t, e)
	if got := readBack(t, path).Fields; got != (Fields{Genre: "Deep House"}) {
		t.Errorf("tags = %+v", got)
	}
}

func TestApplyOneFailureDoesNotStopTheRest(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.mp3")
	writeMP3(t, good, testArtist, testTitle, Fields{})
	missing := filepath.Join(dir, "missing.mp3")
	res := Apply([]Entry{
		{Path: missing, New: Fields{Genre: "Deep House"}},
		entryFor(t, good, Fields{Genre: "Deep House"}),
	})
	if res.Written != 1 || len(res.Failures) != 1 {
		t.Fatalf("result %+v", res)
	}
	if f := res.Failures[0]; f.Path != missing || !strings.HasPrefix(f.Reason, ReasonUnreadable) {
		t.Errorf("failure %+v", f)
	}
	if strings.Contains(res.Failures[0].Reason, dir) {
		t.Errorf("the reason repeats the file's path: %q", res.Failures[0].Reason)
	}
	if got := readBack(t, good).Genre; got != "Deep House" {
		t.Errorf("the file after the failed one was not written: genre %q", got)
	}
}

func TestApplyWritesTheYearFrameOfTheTagsVersion(t *testing.T) {
	const year = "2015"
	tests := []struct {
		name    string
		version byte
		frames  map[string]string
		want    string
		wantNot string
	}{
		{"v2.3 with no year", 3, map[string]string{frameArtist: testArtist}, frameYear, frameRecordingTime},
		{"v2.4 with no year", 4, map[string]string{frameArtist: testArtist}, frameRecordingTime, frameYear},
		{"v2.3 with a year of zeros in its own frame", 3, map[string]string{frameYear: "0000"}, frameYear, frameRecordingTime},
		{"v2.4 with a year of zeros in its own frame", 4, map[string]string{frameRecordingTime: "0000"}, frameRecordingTime, frameYear},
		{"v2.3 with a year of zeros in the v2.4 frame", 3, map[string]string{frameRecordingTime: "0000"}, frameYear, frameRecordingTime},
		{"v2.4 with a year of zeros in the v2.3 frame", 4, map[string]string{frameYear: "0"}, frameRecordingTime, frameYear},
		{"v2.3 with zeros in both", 3, map[string]string{frameYear: "0000", frameRecordingTime: "0000"}, frameYear, frameRecordingTime},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeFrames(t, path, tc.version, tc.frames)
			mustApply(t, entryFor(t, path, Fields{Year: year}))

			tag := fullTag(t, path)
			if tag.Version() != tc.version {
				t.Errorf("the tag is now ID3v2.%d", tag.Version())
			}
			if got := tag.GetFrames(tc.want); len(got) != 1 || got[0].(id3v2.TextFrame).Text != year {
				t.Errorf("%s frames = %v, want one holding %s", tc.want, got, year)
			}
			if got := tag.GetFrames(tc.wantNot); len(got) != 0 {
				t.Errorf("the tag also has a %s frame: %v", tc.wantNot, got)
			}
			if n := bytes.Count(mustRead(t, path), []byte(tc.want)); n != 1 {
				t.Errorf("%s occurs %d times in the file, want once", tc.want, n)
			}
		})
	}
}

func TestApplyReplacesAFrameInsteadOfAddingASecond(t *testing.T) {
	const newLabel = "New Label"
	for _, version := range []byte{3, 4} {
		path := filepath.Join(t.TempDir(), "t.mp3")
		writeFrames(t, path, version, map[string]string{frameGenre: GenericGenres[0], FrameLabel: "Old Label"})
		mustApply(t, entryFor(t, path, Fields{Genre: "Deep House", Label: newLabel}))

		after := mustRead(t, path)
		for _, id := range []string{FrameLabel, frameGenre} {
			if n := bytes.Count(after, []byte(id)); n != 1 {
				t.Errorf("v2.%d: %s occurs %d times in the file, want once", version, id, n)
			}
		}
		if got := readBack(t, path).Fields; got != (Fields{Genre: "Deep House", Label: newLabel}) {
			t.Errorf("v2.%d: tags = %+v", version, got)
		}
	}
}

// Two frames of one kind are not valid, but files have them. Every one goes
// when the field is written.
func TestApplyReplacesEveryDuplicateOfAFrame(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeRaw(t, path, rawFile(3, 0,
		rawFrame(3, frameGenre, [2]byte{}, latin1(GenericGenres[0])),
		rawFrame(3, frameArtist, [2]byte{}, latin1(testArtist)),
		rawFrame(3, frameGenre, [2]byte{}, latin1(GenericGenres[1])),
	))
	mustApply(t, entryFor(t, path, Fields{Genre: "Deep House"}))
	if n := bytes.Count(mustRead(t, path), []byte(frameGenre)); n != 1 {
		t.Errorf("%s occurs %d times in the file, want once", frameGenre, n)
	}
	if got := readBack(t, path); got.Genre != "Deep House" || got.Artist != testArtist {
		t.Errorf("read %+v", got)
	}
}

func TestApplyWritesTextEveryReaderCanDecode(t *testing.T) {
	for _, label := range []string{"Plain Label", "Motörhead Música", "Мелодия", "日本コロムビア", "Łódź 𝄞 Records"} {
		for _, version := range []byte{3, 4} {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeFrames(t, path, version, map[string]string{frameArtist: testArtist})
			mustApply(t, entryFor(t, path, Fields{Label: label}))
			if got := readBack(t, path).Label; got != label {
				t.Errorf("v2.%d: Label = %q, want %q", version, got, label)
			}
			if got := fullTag(t, path).GetTextFrame(FrameLabel).Text; got != label {
				t.Errorf("v2.%d: a full parse reads the label as %q, want %q", version, got, label)
			}
		}
	}
}

func TestApplyGivesAFileWithNoTagANewOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	content := append([]byte(fakeMPEG), id3v1Trailer...)
	writeRaw(t, path, content)
	add := Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}
	mustApply(t, entryFor(t, path, add))

	if got := readBack(t, path).Fields; got != add {
		t.Errorf("tags = %+v, want %+v", got, add)
	}
	after := mustRead(t, path)
	if !bytes.HasPrefix(after, []byte(id3Marker)) || !bytes.HasSuffix(after, content) {
		t.Errorf("the file is not a tag followed by what it held before: %q", after)
	}
	tag := fullTag(t, path)
	if tag.Version() != newTagVersion {
		t.Errorf("the new tag is ID3v2.%d, want ID3v2.%d", tag.Version(), newTagVersion)
	}
	own := ownYearFrame(newTagVersion)
	if len(tag.GetFrames(own)) != 1 || len(tag.GetFrames(frameYear))+len(tag.GetFrames(frameRecordingTime)) != 1 {
		t.Errorf("the new ID3v2.%d tag does not hold its year in %s alone", tag.Version(), own)
	}
}

// A tag put in front of anything but MPEG audio makes a file no player can
// open (a WAV or MP4 named .mp3), or one with two tags.
func TestApplyGivesNoTagToWhatIsNotMPEGAudio(t *testing.T) {
	tests := []struct {
		name    string
		content []byte
	}{
		{"an empty file", nil},
		{"a WAV file", []byte("RIFF\x24\x08\x00\x00WAVEfmt \x10\x00\x00\x00" + fakeAudio)},
		{"an MP4 file", []byte("\x00\x00\x00\x20ftypM4A \x00\x00\x00\x00" + fakeAudio)},
		{"a FLAC file", []byte("fLaC\x00\x00\x00\x22" + fakeAudio)},
		{"zero bytes before a tag", append(make([]byte, 64), rawFile(3, 0, rawFrame(3, frameGenre, [2]byte{}, latin1(GenericGenres[0])))...)},
		{"text", []byte(fakeAudio)},
		{"UTF-16 text", []byte("\xff\xfea\x00b\x00c\x00d\x00")},
		{"half a frame header", []byte("\xff\xfb")},
		{"a frame header without the whole sync", []byte("\xff\x1b\x90\x64" + fakeAudio)},
		{"a frame header with the reserved MPEG version", []byte("\xff\xeb\x90\x64" + fakeAudio)},
		{"a frame header with the reserved layer", []byte("\xff\xf9\x90\x64" + fakeAudio)},
		{"MPEG audio of layer I", []byte("\xff\xff\x90\x64" + fakeAudio)},
		{"MPEG audio of layer II", []byte("\xff\xfd\x90\x64" + fakeAudio)},
		{"a frame header with the bad bitrate", []byte("\xff\xfb\xf0\x64" + fakeAudio)},
		{"a frame header with no bitrate", []byte("\xff\xfb\x00\x64" + fakeAudio)},
		{"a frame header with the reserved sample rate", []byte("\xff\xfb\x9c\x64" + fakeAudio)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, tc.content)
			// Planning cannot read every one of these; an entry is made anyway.
			planned, state, _ := readState(path)
			e := Entry{Path: path, File: planned.Fields, Planned: state, New: Fields{Genre: "Deep House"}}
			wantRefused(t, e, ReasonNotAudio, path, tc.content)
			if got := WriteRefusal(path); !strings.HasPrefix(got, ReasonNotAudio) {
				t.Errorf("WriteRefusal = %q, want %q", got, ReasonNotAudio)
			}
		})
	}
}

func TestApplyRefusesTagsItCannotWriteSafely(t *testing.T) {
	artist := func(version byte) []byte { return rawFrame(version, frameArtist, [2]byte{}, latin1(testArtist)) }
	genre := func(version byte) []byte { return rawFrame(version, frameGenre, [2]byte{}, latin1(GenericGenres[0])) }
	tests := []struct {
		name    string
		content []byte
		reason  string
	}{
		{"v2.3 with the unsynchronisation flag", rawFile(3, tagFlagUnsynchronised, artist(3), genre(3)), ReasonUnsynchronised},
		{"v2.4 with the unsynchronisation flag", rawFile(4, tagFlagUnsynchronised, artist(4), genre(4)), ReasonUnsynchronised},
		{"v2.3 with the extended-header flag", rawFile(3, tagFlagExtendedHeader, artist(3), genre(3)), ReasonExtendedHeader},
		{"v2.4 with the extended-header flag", rawFile(4, tagFlagExtendedHeader, artist(4), genre(4)), ReasonExtendedHeader},
		{"v2.4 with a footer", rawFile(4, tagFlagFooter, artist(4), genre(4)), ReasonFooter},
		{"ID3v2.2", rawFile(2, 0, []byte("TP1\x00\x00\x05\x00Test"), make([]byte, 16)), ReasonTagVersion},
		{"a version after ID3v2.4", rawFile(5, 0, artist(4), genre(4)), ReasonTagVersion},
		{"a tag of padding only", rawFile(4, 0, make([]byte, 64)), ReasonNoFrames},
		{"v2.3 tag of padding only", rawFile(3, 0, make([]byte, 64)), ReasonNoFrames},
		{"bytes that are no frame after the last frame", rawFile(3, 0, artist(3), []byte("not a frame at all")), ReasonMalformed},
		{"padding that is not empty", rawFile(3, 0, artist(3), make([]byte, 20), []byte("left over"), make([]byte, 20)), ReasonMalformed},
		{"a frame longer than the tag", rawFile(3, 0, artist(3), append([]byte(frameGenre), 0, 0, 4, 0, 0, 0, 0, 'x')), ReasonMalformed},
		{"a frame of no size before other frames", rawFile(3, 0, rawFrame(3, FrameLabel, [2]byte{}, nil), genre(3)), ReasonMalformed},
		// A frame of 200 bytes with its size written plainly in a v2.4 tag, as
		// old iTunes versions did: 200 is not a synchsafe byte.
		{"v2.4 with a frame size that is not synchsafe", rawFile(4, 0, artist(4),
			append(append([]byte("PRIV"), rawSize(3, 200)...), append([]byte{0, 0}, make([]byte, 200)...)...)), ReasonMalformed},
		// The same with a size whose bytes all pass for synchsafe: 300 is read
		// as 172, and what follows is the rest of the frame, not a frame.
		{"v2.4 with a plain frame size that passes for synchsafe", rawFile(4, 0, artist(4),
			append(append([]byte("PRIV"), rawSize(3, 300)...), append([]byte{0, 0}, bytes.Repeat([]byte{7}, 300)...)...)), ReasonMalformed},
		{"a tag longer than the file", append([]byte(id3Marker), 3, 0, 0, 0, 0, 0x7f, 0x7f), ReasonMalformed},
		{"v2.3 with the experimental flag", rawFile(3, tagFlagExperimental, artist(3), genre(3)), ReasonTagHeader},
		{"v2.4 with the experimental flag", rawFile(4, tagFlagExperimental, artist(4), genre(4)), ReasonTagHeader},
		{"v2.3 with the flag that is the footer's in v2.4", rawFile(3, tagFlagFooter, artist(3), genre(3)), ReasonTagHeader},
		{"v2.3 with a flag no version has", rawFile(3, 1<<3, artist(3), genre(3)), ReasonTagHeader},
		{"v2.4 with a flag no version has", rawFile(4, 1<<0, artist(4), genre(4)), ReasonTagHeader},
		{"v2.3 with a revision", revised(rawFile(3, 0, artist(3), genre(3))), ReasonTagHeader},
		{"v2.4 with a revision", revised(rawFile(4, 0, artist(4), genre(4))), ReasonTagHeader},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, tc.content)
			// What planning read, when it could read the file at all.
			planned, state, _ := readState(path)

			e := Entry{Path: path, File: planned.Fields, Planned: state, New: Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}}
			wantRefused(t, e, tc.reason, path, tc.content)
			if got := WriteRefusal(path); got != tc.reason && !strings.HasPrefix(got, tc.reason+": ") {
				t.Errorf("WriteRefusal = %q, want %q", got, tc.reason)
			}
			if !bytes.Equal(mustRead(t, path), tc.content) {
				t.Error("WriteRefusal changed the file")
			}
		})
	}
}

// revised is content, a file starting with a tag, with the tag's revision
// byte set.
func revised(content []byte) []byte {
	content[revisionOffset] = 1
	return content
}

// wantOnlyFile fails the test when dir holds anything but the one file: a
// write step that leaves its working files behind litters the music folder.
func wantOnlyFile(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != name {
			t.Errorf("%s was left in the folder", e.Name())
		}
	}
}

func TestApplyLeavesNothingElseInTheFolderAndKeepsTheFileMode(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o644, 0o664} {
		dir := t.TempDir()
		path := filepath.Join(dir, "t.mp3")
		writeMP3(t, path, testArtist, testTitle, Fields{})
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		mustApply(t, entryFor(t, path, Fields{Genre: "Deep House"}))
		wantOnlyFile(t, dir, "t.mp3")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Errorf("mode %v after writing, was %v", got, mode)
		}
	}
}

func TestApplyLeavesTheFileWhenTheNewOneCannotBeWritten(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write to a read-only folder")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	e := entryFor(t, path, Fields{Genre: "Deep House"})
	before := mustRead(t, path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })

	res := Apply([]Entry{e})
	if res.Written != 0 || len(res.Failures) != 1 || !strings.HasPrefix(res.Failures[0].Reason, ReasonWriteFailed) {
		t.Fatalf("result %+v", res)
	}
	if !bytes.Equal(mustRead(t, path), before) {
		t.Error("the file was changed")
	}
	wantOnlyFile(t, dir, "t.mp3")
}

// Writing replaces the file, which would turn a link into a copy.
func TestApplyRefusesWhatIsNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.mp3")
	writeMP3(t, target, testArtist, testTitle, Fields{})
	link := filepath.Join(dir, "link.mp3")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	before := mustRead(t, target)

	res := Apply([]Entry{entryFor(t, link, Fields{Genre: "Deep House"})})
	if res.Written != 0 || len(res.Failures) != 1 || res.Failures[0].Reason != ReasonNotRegular {
		t.Fatalf("result %+v", res)
	}
	if !bytes.Equal(mustRead(t, target), before) {
		t.Error("the file behind the link was changed")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is no longer a link: %v, %v", info, err)
	}
}

func TestApplyFailsAnEntryWithNothingToWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	before := mustRead(t, path)
	res := Apply([]Entry{entryFor(t, path, Fields{})})
	if res.Written != 0 || len(res.Failures) != 1 || res.Failures[0].Reason != ReasonNothingToWrite {
		t.Fatalf("result %+v", res)
	}
	if !bytes.Equal(mustRead(t, path), before) {
		t.Error("the file was changed")
	}
}

// The fields compared are usually all empty, before and after: they cannot
// tell that the path now holds another track. The state recorded when the
// file was read can.
func TestApplyRefusesAFileThatIsNotTheOnePlanned(t *testing.T) {
	const otherTitle = "Best Track" // as long as testTitle: a file of the same size
	tests := []struct {
		name   string
		change func(t *testing.T, path string, e *Entry)
		reason string
	}{
		{"another track at the path, with the same fields, size and time",
			func(t *testing.T, path string, e *Entry) {
				writeMP3(t, path, testArtist, otherTitle, Fields{})
				if err := os.Chtimes(path, e.Planned.ModTime, e.Planned.ModTime); err != nil {
					t.Fatal(err)
				}
				if _, state, _ := readState(path); state.Size != e.Planned.Size || !state.ModTime.Equal(e.Planned.ModTime) {
					t.Fatalf("test is broken: the other track's file is %+v, the planned one %+v", state, e.Planned)
				}
			}, ReasonChanged},
		{"the same tags and time, another size",
			func(t *testing.T, path string, e *Entry) {
				writeRaw(t, path, append(mustRead(t, path), "more audio"...))
				if err := os.Chtimes(path, e.Planned.ModTime, e.Planned.ModTime); err != nil {
					t.Fatal(err)
				}
			}, ReasonChanged},
		{"the same bytes, written at another time",
			func(t *testing.T, path string, e *Entry) {
				later := e.Planned.ModTime.Add(time.Hour)
				if err := os.Chtimes(path, later, later); err != nil {
					t.Fatal(err)
				}
			}, ReasonChanged},
		{"an entry that does not say what the file was",
			func(t *testing.T, path string, e *Entry) { e.Planned = FileState{} }, ReasonNoIdentity},
		{"an entry that has only the artist and title",
			func(t *testing.T, path string, e *Entry) {
				e.Planned = FileState{Artist: e.Planned.Artist, Title: e.Planned.Title}
			}, ReasonNoIdentity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeMP3(t, path, testArtist, testTitle, Fields{})
			e := entryFor(t, path, Fields{Genre: "Deep House"})
			tc.change(t, path, &e)
			wantRefused(t, e, tc.reason, path, mustRead(t, path))
		})
	}
}

// Entry.Artist and Entry.Title fall back to the library's. Planned must hold
// the file's own, or a library name would stand in for a tag that is not there.
func TestBuildRecordsTheStateTheFileWasReadIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeFrames(t, path, 4, map[string]string{frameTitle: testTitle, frameGenre: GenericGenres[0]})
	src := &fakeSource{results: map[Query][]Candidate{testQuery: {strongCandidate()}}}
	p, err := Build(context.Background(), []Track{{Path: path, Artist: testArtist}}, src, AllFields(), nil)
	if err != nil || len(p.Entries) != 1 {
		t.Fatalf("plan %+v, error %v", p, err)
	}
	e := p.Entries[0]
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	want := FileState{Title: testTitle, Size: info.Size(), ModTime: info.ModTime()}
	if !e.Planned.same(want) || e.Planned.Artist != "" {
		t.Errorf("Planned = %+v, want %+v", e.Planned, want)
	}
	if e.Artist != testArtist {
		t.Errorf("Artist = %q, want the library's %q", e.Artist, testArtist)
	}
	mustApply(t, e)
	if got := readBack(t, path); got.Genre != e.New.Genre || got.Artist != "" {
		t.Errorf("after applying the plan's own entry the file reads %+v", got)
	}
}

func TestApplyRefusesAYearThatIsNotAYear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	before := mustRead(t, path)
	for _, year := range []string{"15", "201", "20155", "abcd", "0000", " 2015", "2015 ", "20.5", "-201", "+201", "２０１５", "2015-03-02", "2015\x002016"} {
		wantRefused(t, entryFor(t, path, Fields{Year: year}), ReasonInvalidValue, path, before)
	}
	for _, year := range []string{"2015", "1999", "0001"} {
		mustApply(t, entryFor(t, path, Fields{Year: year}))
		if got := readBack(t, path).Year; got != year {
			t.Errorf("Year = %q, want %q", got, year)
		}
	}
}

func TestDiscogsYearOutsideTheBelievableRangeIsUnknown(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	last := now.Year() + mbYearsAhead
	tests := []struct {
		year string // as the JSON value
		want int
	}{
		{`"2015"`, 2015},
		{`2012`, 2012},
		{strconv.Itoa(mbMinYear), mbMinYear},
		{strconv.Quote(strconv.Itoa(last)), last},
		{strconv.Itoa(mbMinYear - 1), 0},
		{strconv.Quote(strconv.Itoa(last + 1)), 0},
		{`"0"`, 0},
		{`0`, 0},
		{`""`, 0},
		{`null`, 0},
		{`"20155"`, 0},
		{`20155`, 0},
		{`"215"`, 0},
		{`"-2015"`, 0},
		{`"abcd"`, 0},
	}
	for _, tc := range tests {
		d, _ := newTestDiscogs(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"results":[{"title":%q,"year":%s}]}`, testArtist+discogsTitleSeparator+testTitle, tc.year)
		})
		d.Now = func() time.Time { return now }
		cands, err := d.Lookup(context.Background(), testQuery)
		if err != nil || len(cands) == 0 {
			t.Fatalf("year %s: candidates %v, error %v", tc.year, cands, err)
		}
		if got := cands[0].Year; got != tc.want {
			t.Errorf("year %s is read as %d, want %d", tc.year, got, tc.want)
		}
	}
}

// A frame with a format flag (compressed, encrypted, grouped, unsynchronised,
// with a data length) does not hold plain text. For the frames that are read
// and replaced that means planning did not read what is there.
func TestApplyRefusesFormatFlagsOnTheFramesItReads(t *testing.T) {
	for _, version := range []byte{3, 4} {
		for _, id := range readFrames {
			for bit := 0; bit < 8; bit++ {
				flag := byte(1) << bit
				path := filepath.Join(t.TempDir(), "t.mp3")
				content := rawFile(version, 0,
					rawFrame(version, "TALB", [2]byte{}, latin1("Album")),
					rawFrame(version, id, [2]byte{0, flag}, latin1("1999")))
				writeRaw(t, path, content)
				planned, state, _ := readState(path)
				e := Entry{Path: path, File: planned.Fields, Planned: state, New: Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}}
				t.Run(fmt.Sprintf("v2.%d %s flag %#02x", version, id, flag), func(t *testing.T) {
					wantRefused(t, e, ReasonFrameFlags, path, content)
					if got := WriteRefusal(path); !strings.HasPrefix(got, ReasonFrameFlags) {
						t.Errorf("WriteRefusal = %q, want %q", got, ReasonFrameFlags)
					}
				})
			}
		}
	}
}

// A replaced frame's status flags would go with it: read-only among them,
// which says the frame is not to be changed. Frames that stay keep theirs.
func TestApplyRefusesStatusFlagsOnTheFramesItReplaces(t *testing.T) {
	for _, version := range []byte{3, 4} {
		for _, id := range replaceableFrames {
			for bit := 0; bit < 8; bit++ {
				flag := byte(1) << bit
				path := filepath.Join(t.TempDir(), "t.mp3")
				content := rawFile(version, 0,
					rawFrame(version, frameArtist, [2]byte{}, latin1(testArtist)),
					rawFrame(version, id, [2]byte{flag, 0}, latin1("1999")))
				writeRaw(t, path, content)
				t.Run(fmt.Sprintf("v2.%d %s flag %#02x", version, id, flag), func(t *testing.T) {
					wantRefused(t, entryFor(t, path, Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}), ReasonFrameFlags, path, content)
					if got := WriteRefusal(path); !strings.HasPrefix(got, ReasonFrameFlags) {
						t.Errorf("WriteRefusal = %q, want %q", got, ReasonFrameFlags)
					}
				})
			}
		}
		// Artist and title are read, never replaced.
		kept := rawFrame(version, frameArtist, [2]byte{0xff, 0}, latin1(testArtist))
		path := filepath.Join(t.TempDir(), "t.mp3")
		writeRaw(t, path, rawFile(version, 0, kept, rawFrame(version, frameTitle, [2]byte{0xff, 0}, latin1(testTitle))))
		mustApply(t, entryFor(t, path, Fields{Genre: "Deep House"}))
		if !bytes.Contains(mustRead(t, path), kept) {
			t.Errorf("v2.%d: a kept frame with status flags is not in the file as it was", version)
		}
	}
}

// A tag whose frame sizes are written in the other version's form can, by
// chance, be walked in its own version's form too, to a different set of
// frames. Then a "frame" to replace may be bytes inside a frame to keep.
func TestApplyRefusesFrameSizesThatCanBeReadTwoWays(t *testing.T) {
	filler := func(n int) []byte { return bytes.Repeat([]byte{0x55}, n) }
	header := func(id string, sizeForm byte, n int) []byte {
		return append(append([]byte(id), rawSize(sizeForm, n)...), 0, 0)
	}
	// ID3v2.4 with plain sizes. PRIV holds 256 bytes; read as synchsafe its
	// size is 128, and byte 128 of its body starts what passes for a genre
	// frame that ends where PRIV does.
	inner := rawFrame(4, frameGenre, [2]byte{}, append(latin1(GenericGenres[0]), make([]byte, 118-1-len(GenericGenres[0]))...))
	plainInV24 := rawFile(4, 0,
		rawFrame(4, frameArtist, [2]byte{}, latin1(testArtist)),
		header("PRIV", 3, 256), filler(128), inner)
	// ID3v2.3 with synchsafe sizes. PRIV holds 256 bytes; read as plain its
	// size is 512, and it swallows the genre frame after it, which a second
	// genre frame would then be added to.
	swallowed := append(append(header(frameGenre, 4, 246), latin1(GenericGenres[0])...), make([]byte, 246-1-len(GenericGenres[0]))...)
	synchsafeInV23 := rawFile(3, 0,
		rawFrame(3, frameArtist, [2]byte{}, latin1(testArtist)),
		header("PRIV", 4, 256), filler(256), swallowed)
	for name, content := range map[string][]byte{"plain sizes in v2.4": plainInV24, "synchsafe sizes in v2.3": synchsafeInV23} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, content)
			wantRefused(t, entryFor(t, path, Fields{Genre: "Deep House"}), ReasonAmbiguousSizes, path, content)
			if got := WriteRefusal(path); !strings.HasPrefix(got, ReasonAmbiguousSizes) {
				t.Errorf("WriteRefusal = %q, want %q", got, ReasonAmbiguousSizes)
			}
		})
	}
}

func TestApplyRefusesValuesThatAreNotCleanText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	before := mustRead(t, path)
	bad := []string{
		"not \xff UTF-8", "a\x00b", "tab\there", "line\nbreak", "escape\x1b[31m", "delete\x7f", "next\u0085line", "c1\u009fend",
		" leading", "trailing ", "\u00a0no-break", "\u3000wide", "   ", "\t",
		"mark\ufeff", "\ufeffmark", "replaced\ufffd",
		"zero\u200bwidth", "join\u200der", "left\u200eto-right", "right\u200fto-left", "soft\u00adhyphen", "word\u2060joiner",
		"line\u2028separator", "paragraph\u2029separator",
	}
	for _, v := range bad {
		wantRefused(t, entryFor(t, path, Fields{Genre: v}), ReasonInvalidValue, path, before)
		wantRefused(t, entryFor(t, path, Fields{Label: v}), ReasonInvalidValue, path, before)
		wantRefused(t, entryFor(t, path, Fields{Genre: "Deep House", Label: v, Year: "2015"}), ReasonInvalidValue, path, before)
	}
	// What readers take for a reference to the ID3v1 genre list.
	for _, v := range []string{"(17)", "(RX)", "(17)Rock", "((not a reference)", "17", "0", "255", genreKeywordRemix, genreKeywordCover} {
		wantRefused(t, entryFor(t, path, Fields{Genre: v}), ReasonInvalidValue, path, before)
	}
	// The reason shows the value without its control characters.
	res := Apply([]Entry{entryFor(t, path, Fields{Label: "escape\x1b[31m"})})
	if len(res.Failures) != 1 || strings.ContainsRune(res.Failures[0].Reason, '\x1b') {
		t.Errorf("result %+v", res)
	}
	for _, v := range []string{"Drum & Bass", "R&B/Soul", "2 Step", "80s", "Hi-NRG", "Deep House (Classic)", "Motörhead Música", "日本",
		strings.ToLower(genreKeywordRemix), genreKeywordRemix + " House", "Rx"} {
		mustApply(t, entryFor(t, path, Fields{Genre: v}))
		if got := readBack(t, path).Genre; got != v {
			t.Errorf("Genre = %q, want %q", got, v)
		}
	}
	// The genre rules are the genre's alone.
	mustApply(t, entryFor(t, path, Fields{Label: "17"}))
	mustApply(t, entryFor(t, path, Fields{Label: genreKeywordRemix}))
}

// A file its owner may not write to is taken as marked "leave alone":
// replacing it needs only the folder's permission and would go through.
func TestApplyRefusesAFileItsOwnerMayNotWrite(t *testing.T) {
	for _, mode := range []os.FileMode{0o444, 0o400, 0o555} {
		path := filepath.Join(t.TempDir(), "t.mp3")
		writeMP3(t, path, testArtist, testTitle, Fields{})
		e := entryFor(t, path, Fields{Genre: "Deep House"})
		before := mustRead(t, path)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, e, ReasonReadOnly, path, before)
		if got := WriteRefusal(path); got != ReasonReadOnly {
			t.Errorf("mode %v: WriteRefusal = %q, want %q", mode, got, ReasonReadOnly)
		}
	}
}

func TestWriteRefusalIsEmptyForAFileApplyWouldWrite(t *testing.T) {
	dir := t.TempDir()
	tagged := filepath.Join(dir, "tagged.mp3")
	writeMP3(t, tagged, testArtist, testTitle, Fields{})
	untagged := filepath.Join(dir, "untagged.mp3")
	writeRaw(t, untagged, []byte(fakeMPEG))
	for _, path := range []string{tagged, untagged} {
		before := mustRead(t, path)
		if got := WriteRefusal(path); got != "" {
			t.Errorf("WriteRefusal(%s) = %q, want none", filepath.Base(path), got)
		}
		if !bytes.Equal(mustRead(t, path), before) {
			t.Errorf("WriteRefusal changed %s", filepath.Base(path))
		}
	}
	missing := WriteRefusal(filepath.Join(dir, "missing.mp3"))
	if !strings.HasPrefix(missing, ReasonUnreadable) || strings.Contains(missing, dir) {
		t.Errorf("WriteRefusal of a missing file = %q", missing)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("WriteRefusal left %d files in the folder, want the 2 that were there", len(entries))
	}
}

// The whole file, against one put together here from the ID3 specifications:
// the new frames first, in the text encoding of the tag's version, then every
// byte that was there, in order, and a tag size that counts them.
func TestApplyWritesExactlyTheExpectedFile(t *testing.T) {
	const cyrillic = "Мелодия" // not ISO-8859-1
	for _, version := range []byte{3, 4} {
		t.Run(fmt.Sprintf("v2.%d", version), func(t *testing.T) {
			title := rawFrame(version, frameTitle, [2]byte{}, utf16Text(testTitle))
			oldGenre := rawFrame(version, frameGenre, [2]byte{}, latin1(GenericGenres[0]))
			private := rawFrame(version, "PRIV", [2]byte{0x80, 0}, []byte("owner\x00\x01\x02\x03"))
			// The last frame is one whose size reads differently, and larger,
			// in the other version's form, with padding enough to end in: a
			// tag that can be walked both ways, to the same frames to replace.
			flagged := rawFrame(version, "GEOB", [2]byte{0x40, 0x4c}, bytes.Repeat([]byte{0xfe, 0x00, 0xff}, 100))
			padding := make([]byte, 300)
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, append(rawFile(version, 0, title, oldGenre, private, flagged, padding), id3v1Trailer...))

			mustApply(t, entryFor(t, path, Fields{Genre: "Deep House", Label: cyrillic, Year: "2015"}))

			label := utf16Text(cyrillic)
			if version == 4 {
				label = utf8Text(cyrillic)
			}
			want := append(rawFile(version, 0,
				rawFrame(version, frameGenre, [2]byte{}, plainText(version, "Deep House")),
				rawFrame(version, FrameLabel, [2]byte{}, label),
				rawFrame(version, ownYearFrame(version), [2]byte{}, plainText(version, "2015")),
				title, private, flagged, padding), id3v1Trailer...)
			if got := mustRead(t, path); !bytes.Equal(got, want) {
				t.Errorf("the file is\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// ISO-8859-1 ends at U+00FF. One code point further and an ID3v2.3 frame has
// to be UTF-16.
func TestApplyChoosesTheTextEncodingByTheText(t *testing.T) {
	tests := []struct {
		label string
		v23   []byte
	}{
		{"Plain", []byte{0, 'P', 'l', 'a', 'i', 'n'}},
		{"ÿ", []byte{0, 0xff}},
		{"Ā", []byte{1, 0xff, 0xfe, 0x00, 0x01}},
		{"Mÿ Ā", []byte{1, 0xff, 0xfe, 'M', 0, 0xff, 0, ' ', 0, 0x00, 0x01}},
		{"𝄞", []byte{1, 0xff, 0xfe, 0x34, 0xd8, 0x1e, 0xdd}}, // a surrogate pair
	}
	for _, tc := range tests {
		for _, version := range []byte{3, 4} {
			body := tc.v23
			if version == 4 {
				body = utf8Text(tc.label)
			}
			artist := rawFrame(version, frameArtist, [2]byte{}, latin1(testArtist))
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, rawFile(version, 0, artist))
			mustApply(t, entryFor(t, path, Fields{Label: tc.label}))
			want := rawFile(version, 0, rawFrame(version, FrameLabel, [2]byte{}, body), artist)
			if got := mustRead(t, path); !bytes.Equal(got, want) {
				t.Errorf("v2.%d %q: the file is\n%q\nwant\n%q", version, tc.label, got, want)
			}
			if got := fullTag(t, path).GetTextFrame(FrameLabel).Text; got != tc.label {
				t.Errorf("v2.%d: a full parse reads the label as %q, want %q", version, got, tc.label)
			}
		}
	}
}

// The tag's size is four bytes of seven bits. A tag that grows past what one
// byte, or two, can hold must carry into the next.
func TestApplyWritesATagSizeThatGrowsIntoTheNextByte(t *testing.T) {
	for _, version := range []byte{3, 4} {
		for _, size := range []int{1<<7 - 4, 1<<14 - 4, 1<<21 - 4} {
			artist := rawFrame(version, frameArtist, [2]byte{}, latin1(testArtist))
			padding := make([]byte, size-len(artist))
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, rawFile(version, 0, artist, padding))
			mustApply(t, entryFor(t, path, Fields{Label: "New Label"}))
			want := rawFile(version, 0, rawFrame(version, FrameLabel, [2]byte{}, plainText(version, "New Label")), artist, padding)
			if got := mustRead(t, path); !bytes.Equal(got, want) {
				t.Errorf("v2.%d, a tag of %d bytes: the file is not the one expected (%d bytes, want %d; header %q, want %q)",
					version, size, len(got), len(want), got[:tagHeaderLen], want[:tagHeaderLen])
			}
			if got := readBack(t, path); got.Label != "New Label" || got.Artist != testArtist {
				t.Errorf("v2.%d, a tag of %d bytes: read back %+v", version, size, got)
			}
		}
	}
}

// A tag header with nothing after it is a tag: it keeps its version, and the
// file is not held to start with MPEG audio, as one with no tag is.
func TestApplyFillsATagOfNoSize(t *testing.T) {
	for _, version := range []byte{3, 4} {
		path := filepath.Join(t.TempDir(), "t.mp3")
		writeRaw(t, path, rawFile(version, 0))
		mustApply(t, entryFor(t, path, Fields{Year: "2015"}))
		want := rawFile(version, 0, rawFrame(version, ownYearFrame(version), [2]byte{}, plainText(version, "2015")))
		if got := mustRead(t, path); !bytes.Equal(got, want) {
			t.Errorf("v2.%d: the file is\n%q\nwant\n%q", version, got, want)
		}
	}
}

// The original-release frames are another fact than the year being written.
func TestApplyLeavesTheOriginalReleaseYearAlone(t *testing.T) {
	const original, year = "1977", "2015"
	for _, version := range []byte{3, 4} {
		for _, id := range []string{frameOriginalTime, frameOriginalYear} {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeFrames(t, path, version, map[string]string{frameArtist: testArtist, id: original})
			mustApply(t, entryFor(t, path, Fields{Year: year}))
			tag := fullTag(t, path)
			if got := tag.GetFrames(id); len(got) != 1 || got[0].(id3v2.TextFrame).Text != original {
				t.Errorf("v2.%d: %s frames = %v, want the one holding %s", version, id, got, original)
			}
			if got := tag.GetFrames(ownYearFrame(version)); len(got) != 1 || got[0].(id3v2.TextFrame).Text != year {
				t.Errorf("v2.%d: %s frames = %v, want one holding %s", version, ownYearFrame(version), got, year)
			}
			if got := readBack(t, path).Year; got != year {
				t.Errorf("v2.%d with %s: Year = %q, want %q", version, id, got, year)
			}
		}
	}
}

// written is a source file and what a correct write of it would be: the new
// tag, and the path of a file holding that tag and the source's audio.
type written struct {
	src        *os.File
	tag        []byte
	oldTagSize int64
	oldSize    int64
	tmp        string
	want       fileTags
}

func newWritten(t *testing.T) written {
	t.Helper()
	dir := t.TempDir()
	artist := rawFrame(3, frameArtist, [2]byte{}, latin1(testArtist))
	private := rawFrame(3, "PRIV", [2]byte{}, []byte("owner\x00\x01\x02\x03"))
	old := rawFile(3, 0, artist, private)
	fresh := rawFile(3, 0, rawFrame(3, FrameLabel, [2]byte{}, latin1("New Label")), artist, private)
	w := written{
		tag:        fresh[:len(fresh)-len(fakeAudio)],
		oldTagSize: int64(len(old) - len(fakeAudio)),
		oldSize:    int64(len(old)),
		tmp:        filepath.Join(dir, "new"),
		want:       fileTags{Artist: testArtist, Fields: Fields{Label: "New Label"}},
	}
	writeRaw(t, filepath.Join(dir, "t.mp3"), old)
	writeRaw(t, w.tmp, fresh)
	src, err := os.Open(filepath.Join(dir, "t.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	w.src = src
	return w
}

func (w written) verify() error {
	return verifyWritten(w.tmp, w.tag, w.src, w.oldTagSize, w.oldSize, w.want)
}

// The new file is compared with what it should be, byte by byte, before it
// may replace the old one: reading its five values back says nothing about
// the artwork or the audio.
func TestTheNewFileIsVerifiedByteForByte(t *testing.T) {
	if err := newWritten(t).verify(); err != nil {
		t.Fatalf("a correct file is not verified: %v", err)
	}
	tests := []struct {
		name   string
		damage func(w *written, b []byte) []byte
	}{
		{"a byte of a kept frame differs", func(w *written, b []byte) []byte { b[len(w.tag)-1] ^= 1; return b }},
		{"the first byte of the audio differs", func(w *written, b []byte) []byte { b[len(w.tag)] ^= 1; return b }},
		{"the last byte of the audio differs", func(w *written, b []byte) []byte { b[len(b)-1] ^= 1; return b }},
		{"the audio is cut short", func(w *written, b []byte) []byte { return b[:len(b)-1] }},
		{"there is more after the audio", func(w *written, b []byte) []byte { return append(b, 0) }},
		{"the file is empty", func(w *written, b []byte) []byte { return nil }},
		{"the values read back are others", func(w *written, b []byte) []byte { w.want.Label = "Another Label"; return b }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newWritten(t)
			writeRaw(t, w.tmp, tc.damage(&w, mustRead(t, w.tmp)))
			err := w.verify()
			if err == nil || !strings.HasPrefix(err.Error(), ReasonNotVerified) {
				t.Errorf("verifyWritten = %v, want %q", err, ReasonNotVerified)
			}
		})
	}
}

// replaceBadly runs the write of a file with a wrong idea of what the new
// file should read back as, so the write fails after the new file was made.
func replaceBadly(t *testing.T) (dir string, err error) {
	t.Helper()
	dir = t.TempDir()
	path := filepath.Join(dir, "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	before := mustRead(t, path)
	src, openErr := os.Open(path)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer src.Close()
	info, statErr := src.Stat()
	if statErr != nil {
		t.Fatal(statErr)
	}
	tag := before[:len(before)-len(fakeAudio)]
	err = replaceFile(path, src, info, int64(len(tag)), tag, fileTags{Artist: "Somebody Else"})
	if err == nil || !strings.HasPrefix(err.Error(), ReasonNotVerified) {
		t.Fatalf("replaceFile = %v, want %q", err, ReasonNotVerified)
	}
	if !bytes.Equal(mustRead(t, path), before) {
		t.Error("the file was changed")
	}
	return dir, err
}

func TestAFileThatDoesNotVerifyIsNotPutInPlace(t *testing.T) {
	dir, _ := replaceBadly(t)
	wantOnlyFile(t, dir, "t.mp3")
}

func TestANewFileThatCannotBeRemovedIsNamedInTheReason(t *testing.T) {
	removeTemp = func(string) error { return errors.New("removal refused") }
	t.Cleanup(func() { removeTemp = os.Remove })
	dir, err := replaceBadly(t)

	entries, readErr := os.ReadDir(dir)
	if readErr != nil || len(entries) != 2 {
		t.Fatalf("the folder holds %v (%v), want the file and the one left behind", entries, readErr)
	}
	for _, e := range entries {
		if e.Name() != "t.mp3" && !strings.Contains(err.Error(), e.Name()) {
			t.Errorf("the reason does not name %s, which was left behind: %q", e.Name(), err)
		}
	}
	if strings.Contains(err.Error(), dir) {
		t.Errorf("the reason carries the folder's path: %q", err)
	}
}

// The walk in the other version's form is only as good as the tag is clean,
// and tags are not: a frame of no size, say, ends a strict walk. It must not
// end the search for a frame the first walk has swallowed.
func TestApplyRefusesTwoReadingsEvenWhenOneDoesNotReachTheEnd(t *testing.T) {
	header := func(id string, sizeForm byte, n int) []byte {
		return append(append([]byte(id), rawSize(sizeForm, n)...), 0, 0)
	}
	filler := func(n int) []byte { return bytes.Repeat([]byte{0x55}, n) }
	techno := latin1("Techno")

	// An ID3v2.3 header over frames written with synchsafe sizes. PRIV holds
	// 256 bytes, which read as a plain size is 512: to the end of the tag,
	// over a frame of no size and the real genre frame.
	realGenre := append(header(frameGenre, 4, len(techno)), techno...)
	tail := bytes.Join([][]byte{header("TXXX", 4, 0), realGenre}, nil)
	swallowed := rawFile(3, 0,
		rawFrame(3, frameArtist, [2]byte{}, latin1(testArtist)),
		header("PRIV", 4, 256), filler(256), tail, make([]byte, 256-len(tail)))

	// The same, with something that is no frame after the real genre frame.
	junk := bytes.Join([][]byte{realGenre, []byte("junk, not a frame")}, nil)
	beforeJunk := rawFile(3, 0,
		rawFrame(3, frameArtist, [2]byte{}, latin1(testArtist)),
		header("PRIV", 4, 256), filler(256), junk, make([]byte, 256-len(junk)))

	// An ID3v2.3 header again, synchsafe sizes: the genre frame itself holds
	// 200 bytes, read as plain 328, over the label frame after it. The walk
	// in the other form ends at a frame of no size after that.
	longGenre := append(append(header(frameGenre, 4, 200), techno...), make([]byte, 200-len(techno))...)
	label := rawFrame(3, FrameLabel, [2]byte{}, latin1("Old Label"))
	cutting := rawFile(3, 0,
		rawFrame(3, frameArtist, [2]byte{}, latin1(testArtist)),
		longGenre, label, header("TXXX", 4, 0), make([]byte, 128-len(label)-frameHeaderLen))

	for name, content := range map[string][]byte{
		"a genre frame swallowed, after a frame of no size": swallowed,
		"a genre frame swallowed, before junk":              beforeJunk,
		"a genre frame that reads longer, over the label":   cutting,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.mp3")
			writeRaw(t, path, content)
			planned, state, err := readState(path)
			if err != nil {
				t.Fatalf("test is broken: planning cannot read the file: %v", err)
			}
			if got := WriteRefusal(path); got != ReasonAmbiguousSizes {
				t.Errorf("WriteRefusal = %q, want %q", got, ReasonAmbiguousSizes)
			}
			e := Entry{Path: path, File: planned.Fields, Planned: state, New: Fields{Genre: "Deep House"}}
			wantRefused(t, e, ReasonAmbiguousSizes, path, content)
		})
	}
}

// The other form's walk says nothing when it finds nothing: a first frame
// whose size only reads one way is no sign of the other form.
func TestApplyWritesWhenTheOtherReadingFindsNoFrame(t *testing.T) {
	for _, version := range []byte{3, 4} {
		// 0x90 bytes: not a synchsafe size, and as a plain size in a v2.4
		// tag (two bytes, 0x01 0x10) far past the end of the tag.
		big := rawFrame(version, "PRIV", [2]byte{}, bytes.Repeat([]byte{0x55}, 0x90))
		genre := rawFrame(version, frameGenre, [2]byte{}, latin1(GenericGenres[0]))
		path := filepath.Join(t.TempDir(), "t.mp3")
		writeRaw(t, path, rawFile(version, 0, big, genre))
		mustApply(t, entryFor(t, path, Fields{Genre: "Deep House"}))
		want := rawFile(version, 0, rawFrame(version, frameGenre, [2]byte{}, plainText(version, "Deep House")), big)
		if got := mustRead(t, path); !bytes.Equal(got, want) {
			t.Errorf("v2.%d: the file is\n%q\nwant\n%q", version, got, want)
		}
	}
}

// A new frame is kept short enough that its size is the same bytes read as
// ID3v2.3 writes sizes and as ID3v2.4 does, so no reader can take it for
// another length.
func TestApplyRefusesAValueTooLongForAFrameThatReadsOneWay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	before := mustRead(t, path)
	ascii := strings.Repeat("a", maxNewFrameBody-1)        // one byte each, after the encoding byte
	cyrillic := strings.Repeat("ж", (maxNewFrameBody-3)/2) // two bytes each in UTF-16, after encoding byte and mark
	han := strings.Repeat("語", (maxNewFrameBody-1)/3)      // three bytes each in UTF-8
	for _, v := range []string{ascii + "a", cyrillic + "ж", han + "語"} {
		wantRefused(t, entryFor(t, path, Fields{Label: v}), ReasonInvalidValue, path, before)
		wantRefused(t, entryFor(t, path, Fields{Genre: v}), ReasonInvalidValue, path, before)
	}
	for _, version := range []byte{3, 4} {
		for _, v := range []string{ascii, cyrillic, han} {
			artist := rawFrame(version, frameArtist, [2]byte{}, latin1(testArtist))
			writeRaw(t, path, rawFile(version, 0, artist))
			mustApply(t, entryFor(t, path, Fields{Label: v}))
			after := mustRead(t, path)
			size := after[tagHeaderLen+frameIDLen : tagHeaderLen+frameIDLen+frameSizeLen]
			if !bytes.Equal(rawSize(3, int(size[3])), size) || !bytes.Equal(rawSize(4, int(size[3])), size) {
				t.Errorf("v2.%d: the new frame's size % x does not read the same in both forms", version, size)
			}
			if got := readBack(t, path).Label; got != v {
				t.Errorf("v2.%d: Label = %q, want %q", version, got, v)
			}
		}
	}
}

// The new file is made beside the old one under the old one's name and more.
// A name near the longest a folder takes leaves no room for that.
func TestAFileNameTooLongToWriteBesideIsRefusedBeforeTheWrite(t *testing.T) {
	const ext = ".mp3"
	dir := t.TempDir()
	fits := filepath.Join(dir, strings.Repeat("a", maxFileName-tempNameExtra-len(ext))+ext)
	long := filepath.Join(dir, strings.Repeat("b", maxFileName-tempNameExtra-len(ext)+1)+ext)
	for _, path := range []string{fits, long} {
		if err := os.WriteFile(path, []byte(fakeMPEG), 0o644); err != nil {
			t.Skipf("cannot make a file with a name of %d bytes here: %v", len(filepath.Base(path)), err)
		}
	}
	if got := WriteRefusal(fits); got != "" {
		t.Errorf("WriteRefusal of a name that leaves room = %q", got)
	}
	mustApply(t, entryFor(t, fits, Fields{Genre: "Deep House"}))

	before := mustRead(t, long)
	if got := WriteRefusal(long); got != ReasonNameTooLong {
		t.Errorf("WriteRefusal = %q, want %q", got, ReasonNameTooLong)
	}
	res := Apply([]Entry{entryFor(t, long, Fields{Genre: "Deep House"})})
	if res.Written != 0 || len(res.Failures) != 1 || res.Failures[0].Reason != ReasonNameTooLong {
		t.Errorf("result %+v", res)
	}
	if !bytes.Equal(mustRead(t, long), before) {
		t.Error("the file was changed")
	}
}
