package enrich

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// entryFor is an entry proposing add for the file at path, planned just now:
// File is what readFile finds there.
func entryFor(t *testing.T, path string, add Fields) Entry {
	t.Helper()
	file := readBack(t, path).Fields
	return Entry{Path: path, Old: file, File: file, New: add}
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
// no terminator.
func latin1(text string) []byte { return append([]byte{0}, text...) }

func TestApplyWritesOnlyTheProposedFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	old := Fields{Genre: GenericGenres[0], Label: "Kept Label"}
	writeMP3(t, path, testArtist, testTitle, old)

	res := Apply([]Entry{{Path: path, Old: old, File: old, New: Fields{Genre: "Deep House", Year: "2015"}}})
	if res.Written != 1 || len(res.Failures) != 0 {
		t.Fatalf("result %+v", res)
	}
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
	planned := Fields{Genre: GenericGenres[0]} // what the plan saw; the file has since changed
	before := mustRead(t, path)

	res := Apply([]Entry{{Path: path, Old: planned, File: planned, New: Fields{Genre: "Deep House"}}})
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

	mustApply(t, Entry{Path: path, Old: old, File: file, New: Fields{Genre: "Deep House"}})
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
		{Path: good, New: Fields{Genre: "Deep House"}},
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
	writeRaw(t, path, []byte(fakeAudio))
	add := Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}
	mustApply(t, entryFor(t, path, add))

	if got := readBack(t, path).Fields; got != add {
		t.Errorf("tags = %+v, want %+v", got, add)
	}
	after := mustRead(t, path)
	if !bytes.HasPrefix(after, []byte(id3Marker)) || !bytes.HasSuffix(after, []byte(fakeAudio)) {
		t.Errorf("the file is not a tag followed by what it held before: %q", after)
	}
	tag := fullTag(t, path)
	if len(tag.GetFrames(frameRecordingTime)) != 1 || len(tag.GetFrames(frameYear)) != 0 {
		t.Errorf("the new ID3v2.%d tag does not hold its year in %s alone", tag.Version(), frameRecordingTime)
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
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "t.mp3")
			writeRaw(t, path, tc.content)
			// What planning read, when it could read the file at all.
			planned, _ := readFile(path)

			res := Apply([]Entry{{Path: path, File: planned.Fields, New: Fields{Genre: "Deep House", Label: "New Label", Year: "2015"}}})
			if res.Written != 0 || len(res.Failures) != 1 {
				t.Fatalf("result %+v", res)
			}
			if !strings.HasPrefix(res.Failures[0].Reason, tc.reason) {
				t.Errorf("reason %q, want %q", res.Failures[0].Reason, tc.reason)
			}
			if !bytes.Equal(mustRead(t, path), tc.content) {
				t.Error("the file was changed")
			}
			wantOnlyFile(t, dir, "t.mp3")
		})
	}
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
