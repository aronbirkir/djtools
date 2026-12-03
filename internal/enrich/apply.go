package enrich

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Reasons Apply leaves a file alone. Those marked "detail" are followed by a
// colon and more. A file that cannot be opened or read is ReasonUnreadable.
const (
	// ReasonChanged: the file is not in the state the plan was made from
	// (Entry.Planned, Entry.File).
	ReasonChanged = "the file changed since the plan was made"
	// ReasonNoIdentity: the entry does not say what state the file was in
	// (Entry.Planned), so there is nothing to tell a change by.
	ReasonNoIdentity = "the plan does not record what the file was"
	// ReasonNothingToWrite: the entry proposes no value.
	ReasonNothingToWrite = "nothing to write"
	// ReasonInvalidValue: a value to write is not clean text, not a year, or a
	// genre that readers take for a number. Detail: the field and what is wrong.
	ReasonInvalidValue = "a value to write is not valid"
	// ReasonNotRegular: a symbolic link or anything else that is not a plain
	// file. Writing replaces the file, which would turn a link into a copy.
	ReasonNotRegular = "not a regular file"
	// ReasonReadOnly: the file's owner may not write to it.
	ReasonReadOnly = "the file is read-only"
	// ReasonLocked: the file has the immutable flag (locked in the Finder), so
	// it cannot be replaced. Only where the platform has such a flag (locked).
	ReasonLocked = "the file is locked"
	// ReasonNameTooLong: the file's name leaves no room for the name of the
	// new file that is written beside it (tempNameExtra more bytes).
	ReasonNameTooLong = "the file's name is too long to write a new file beside it"
	// ReasonNotAudio: the file has no ID3v2 tag at its start and does not start
	// with an MP3 frame either: not an MP3, empty, or with something before its tag.
	ReasonNotAudio = "the file starts with neither an ID3 tag nor MPEG audio"
	// ReasonTagVersion: not ID3v2.3 or ID3v2.4. Detail: the version.
	ReasonTagVersion = "the ID3 tag's version is not one that can be written"
	// The three header flags that change how a tag is laid out.
	ReasonUnsynchronised = "the ID3 tag uses unsynchronisation"
	ReasonExtendedHeader = "the ID3 tag has an extended header"
	ReasonFooter         = "the ID3 tag has a footer"
	// ReasonTagHeader: the tag header has a revision other than 0, the
	// experimental flag, or a flag its version does not define. Detail: which.
	ReasonTagHeader = "the ID3 tag's header is not a known one"
	// ReasonNoFrames: the tag declares a size and holds no frame.
	ReasonNoFrames = "the ID3 tag has no frames"
	// ReasonMalformed: the tag's frames do not add up to the tag. Detail: what
	// is wrong.
	ReasonMalformed = "the ID3 tag cannot be read whole"
	// ReasonAmbiguousSizes: the tag's frames add up to the tag in two ways,
	// with the frame sizes read as ID3v2.3 writes them and as ID3v2.4 does.
	ReasonAmbiguousSizes = "the ID3 tag's frame sizes can be read in two ways"
	// ReasonFrameFlags: a frame that is read or replaced is compressed,
	// encrypted or otherwise not plain text, or a frame that would be replaced
	// has status flags (read-only among them). Detail: the frame and the flags.
	ReasonFrameFlags = "a frame to read or replace has flags set"
	// ReasonTooLarge: with the new frames the tag would pass the size an ID3
	// tag can declare.
	ReasonTooLarge = "the ID3 tag would be larger than a tag can be"
	// ReasonWriteFailed: the new file could not be written or put in place.
	// Detail: the cause.
	ReasonWriteFailed = "cannot write the file"
	// ReasonNotVerified: the new file, checked before it replaced the old one,
	// was not byte for byte what it should be, or did not read back as
	// planned. Detail: what differed.
	ReasonNotVerified = "the new file is not what was planned"
)

// msgLeftBehind follows a failure's reason when the new file could not be
// removed either; the file's name comes after it.
const msgLeftBehind = "and a file was left behind"

// The ID3v2 tag header: "ID3", version, revision, flags, and the size of what
// follows as four synchsafe (seven-bit) bytes.
const (
	id3Marker      = "ID3"
	tagHeaderLen   = 10
	frameHeaderLen = 10
	frameIDLen     = 4
	frameSizeLen   = 4
	versionOffset  = 3
	revisionOffset = 4
	flagsOffset    = 5
	sizeOffset     = 6
	maxSynchsafe   = 1<<28 - 1
	newTagVersion  = 4 // for a file that has no tag
	synchsafeBit   = 0x80
	synchsafeBits  = 7
	textLatin1     = 0 // a text frame's first byte: ISO-8859-1
	textUTF16      = 1 // UTF-16 with a byte-order mark
	textUTF8       = 3 // UTF-8, ID3v2.4 only
	lastLatin1     = 0xff
	yearDigits     = 4
	byteOrderMark  = '\ufeff'
	ownerWrite     = 0o200
	compareBuffer  = 128 * 1024

	// maxNewFrameBody is the most bytes the body of a frame written here may
	// have: the largest size that is the same four bytes as ID3v2.3 writes a
	// size and as ID3v2.4 does, so that no reader takes a new frame for
	// another length, whichever way it reads sizes.
	maxNewFrameBody = synchsafeBit - 1

	// The new file's name is the old file's and then "." with a number of up
	// to tempRandomDigits digits (os.CreateTemp's) and tempFileSuffix.
	tempFileSuffix   = ".dj-enrich.tmp"
	tempFilePattern  = ".*" + tempFileSuffix
	tempRandomDigits = 10
	tempNameExtra    = 1 + tempRandomDigits + len(tempFileSuffix)
	// maxFileName is the longest name a folder takes, in bytes, on the file
	// systems a music library sits on (APFS, ext4; 255 UTF-16 units on
	// HFS+, exFAT and NTFS, which is no fewer bytes).
	maxFileName = 255
)

// The two genres ID3v2.4 defines as keywords, which a reader shows as
// "Remix" and "Cover": "You may also use any of the following keywords:
// RX Remix, CR Cover" (ID3v2.4.0 frames, TCON). In capitals, as given there.
const (
	genreKeywordRemix = "RX"
	genreKeywordCover = "CR"
)

// replaceableFrames are the frames a write may take out of a tag.
var replaceableFrames = []string{frameGenre, FrameLabel, frameYear, frameRecordingTime}

// Flags of the tag header. ID3v2.3 defines the first three, ID3v2.4 the
// footer too; every other bit is undefined.
const (
	tagFlagUnsynchronised byte = 1 << 7
	tagFlagExtendedHeader byte = 1 << 6
	tagFlagExperimental   byte = 1 << 5
	tagFlagFooter         byte = 1 << 4
)

// A frame header's two flag bytes. The first holds status flags (what to do
// with the frame when the tag or the file is altered, read-only), which say
// nothing about how the body is stored; they matter only on a frame that
// would be taken out, since they would go with it. The second holds the format flags:
// in ID3v2.3 compression (0x80), encryption (0x40) and grouping (0x20); in
// ID3v2.4 grouping (0x40), compression (0x08), encryption (0x04),
// unsynchronisation (0x02) and a data length indicator (0x01). Every other
// bit of it is undefined, and a set one makes the body just as uncertain.
const (
	frameStatusOffset = frameIDLen + frameSizeLen
	frameFormatOffset = frameStatusOffset + 1
)

// removeTemp removes the new file of a write that failed. It is a variable so
// that a test can make the removal fail.
var removeTemp = os.Remove

// ApplyResult is what Apply did. A failed entry leaves its file as it was.
type ApplyResult struct {
	Written  int
	Failures []Skip // Name and Path are both the file's whole path
}

// Apply writes each entry's proposed fields (Entry.New) to its file. One
// failure does not stop the rest, and a failed entry's file is not touched.
//
// It does not write through the id3v2 library. That library re-encodes every
// frame it saves: text in UTF-16 comes out in another byte order with a stray
// byte, which shifts the text of a comment after its description; frame flags
// are cleared; and its Save neither syncs the new file nor checks that closing
// it worked. Here the tag is taken apart only as far as its frame headers.
// Frames of the fields being written are left out, new ones are put first, and
// everything else, padding included, is copied as the bytes it was.
//
// For one entry, in this order: the values must be fit to write (checkValues);
// the file and its tag must be ones whose layout is certain (inspect, which
// WriteRefusal runs alone); the file must be in the state it was planned from
// (Entry.Planned and Entry.File); and the new file, written beside the old
// one and synced, must be byte for byte what it should be and read back as
// planned (verifyWritten) before it is renamed over the old one. Whenever one
// of these does not hold the entry fails with one of the Reason constants. A
// refusal costs a file its enrichment; a wrong write costs the file.
func Apply(entries []Entry) *ApplyResult {
	res, _ := ApplyContext(context.Background(), entries, nil)
	return res
}

// ApplyContext is Apply that can be stopped, and that tells of each file as
// it goes. ctx is looked at before each file and never during one: a file that
// has been started is finished, so cancelling leaves every file either as it
// was or wholly written. When ctx ends before the last entry, what was done so
// far is returned together with the context's error; the entries not reached
// are in neither count.
//
// each, when not nil, is called after every entry that was tried: done counts
// it, and reason is why it failed, or "" when it was written.
func ApplyContext(ctx context.Context, entries []Entry, each func(done int, e Entry, reason string)) (*ApplyResult, error) {
	res := &ApplyResult{}
	for i, e := range entries {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		reason := ""
		if err := applyOne(e); err != nil {
			reason = err.Error()
			res.Failures = append(res.Failures, Skip{Name: e.Path, Reason: reason, Path: e.Path})
		} else {
			res.Written++
		}
		if each != nil {
			each(i+1, e, reason)
		}
	}
	return res, nil
}

// WriteRefusal is the reason Apply would refuse to write to the file at path
// whatever the entry, or "" when there is none: the checks of the file and of
// its tag's layout that Apply makes before it writes (inspect). It reads the
// file's tag and writes nothing. It does not say that a write would succeed:
// what Apply checks against an entry (its values, and that the file is still
// the one planned) and the write itself come after.
func WriteRefusal(path string) string {
	in, err := inspect(path)
	if err != nil {
		return err.Error()
	}
	in.src.Close()
	return ""
}

// EntryRefusal is the reason Apply would refuse e before it wrote anything,
// or "" when there is none: WriteRefusal's checks of the file, and before and
// after them the checks Apply makes of the entry itself, that its values are
// fit to write and that the file is still in the state the entry was planned
// from. It reads the file and writes nothing. Like WriteRefusal it does not
// say that the write would succeed, and Apply makes every check again.
func EntryRefusal(e Entry) string {
	in, _, err := checkedEntry(e)
	if err != nil {
		return err.Error()
	}
	in.src.Close()
	return ""
}

// refusal is an error made of a reason and, optionally, its detail.
func refusal(reason string, detail ...any) error {
	if len(detail) == 0 {
		return errors.New(reason)
	}
	return errors.New(reason + ": " + fmt.Sprint(detail...))
}

// checkedEntry makes every check that comes before a write: the values, the
// file and its tag (inspect), and the state the file is in. It returns the
// file, open, for the caller to close, and the tags it holds now.
func checkedEntry(e Entry) (*inspected, fileTags, error) {
	if e.New == (Fields{}) {
		return nil, fileTags{}, refusal(ReasonNothingToWrite)
	}
	if err := checkValues(e.New); err != nil {
		return nil, fileTags{}, err
	}
	in, err := inspect(e.Path)
	if err != nil {
		return nil, fileTags{}, err
	}

	// The plan may be minutes or hours old, and rekordbox, or the owner, may
	// have written the file or put another in its place since. The file must
	// be what planning read: the same size and modification time, the same
	// artist and title in its own tag, and the same three fields, all read
	// here the way planning read them (readOpen) from the file that is open.
	// Entry.Old, Entry.Artist and Entry.Title are not asked: they may hold
	// the library's values. An entry that records no state is not taken to
	// match a file by having nothing to compare.
	if !e.Planned.known() {
		in.src.Close()
		return nil, fileTags{}, refusal(ReasonNoIdentity)
	}
	before, state, err := readOpen(in.src)
	if err != nil {
		in.src.Close()
		return nil, fileTags{}, refusal(ReasonUnreadable, cause(err))
	}
	if !state.same(e.Planned) || before.Fields != e.File {
		in.src.Close()
		return nil, fileTags{}, refusal(ReasonChanged)
	}
	return in, before, nil
}

func applyOne(e Entry) error {
	in, before, err := checkedEntry(e)
	if err != nil {
		return err
	}
	defer in.src.Close()
	want := before
	want.Fields = overlay(before.Fields, e.New)

	tag, err := rebuilt(in.tag, in.frames, e.New)
	if err != nil {
		return err
	}
	return replaceFile(e.Path, in.src, in.info, in.tag.size, tag, want)
}

// overlay is old with every value of add that is not empty put over it.
func overlay(old, add Fields) Fields {
	return Fields{
		Genre: firstNonEmpty(add.Genre, old.Genre),
		Label: firstNonEmpty(add.Label, old.Label),
		Year:  firstNonEmpty(add.Year, old.Year),
	}
}

// checkValues refuses (ReasonInvalidValue) values that must not go into a
// tag. Every value has to be clean text (see uncleanText). A year has to be
// exactly yearDigits ASCII digits and not all zeros, which is what both year
// frames hold and what reads back as a year. A genre must not start with "("
// or be all digits: readers take "(17)" and "17" for a place in the ID3v1
// genre list and show another genre; nor be one of the two keywords
// (genreKeywordRemix, genreKeywordCover). And no value may make a frame body
// of more than maxNewFrameBody bytes in either version's encoding.
func checkValues(add Fields) error {
	for _, f := range []struct{ name, value string }{
		{fieldGenre, add.Genre}, {fieldLabel, add.Label}, {fieldYear, add.Year},
	} {
		if f.value == "" {
			continue
		}
		if why := uncleanText(f.value); why != "" {
			return refusal(ReasonInvalidValue, fmt.Sprintf("%s %q %s", f.name, f.value, why))
		}
		if n := max(len(textBody(f.value, 3)), len(textBody(f.value, 4))); n > maxNewFrameBody {
			return refusal(ReasonInvalidValue, fmt.Sprintf("%s %q is too long: %d bytes in a frame, where %d are the most", f.name, f.value, n, maxNewFrameBody))
		}
	}
	if y := add.Year; y != "" && (len(y) != yearDigits || !allDigits(y) || strings.Trim(y, "0") == "") {
		return refusal(ReasonInvalidValue, fmt.Sprintf("%s %q is not a year of %d digits", fieldYear, y, yearDigits))
	}
	if g := add.Genre; g != "" && (strings.HasPrefix(g, "(") || allDigits(g)) {
		return refusal(ReasonInvalidValue, fmt.Sprintf("%s %q would be read as a number of the ID3v1 genre list", fieldGenre, g))
	}
	if g := add.Genre; g == genreKeywordRemix || g == genreKeywordCover {
		return refusal(ReasonInvalidValue, fmt.Sprintf("%s %q would be read as a keyword, not as a genre", fieldGenre, g))
	}
	return nil
}

// uncleanText says what is wrong with s as a value to write, or "" when
// nothing is: it must be valid UTF-8, hold no control character (C0, DEL, C1;
// a NUL would split it into two values), no byte-order mark, no replacement
// character (the trace of a decoding that went wrong) and no other character
// that cannot be seen (format characters such as the zero-width space and
// joiner and the direction marks, and the line and paragraph separators: two
// values that look the same would differ), and have no white space at either
// end, which leaves out a value of white space only.
func uncleanText(s string) string {
	if !utf8.ValidString(s) {
		return "is not valid UTF-8"
	}
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			return "holds a control character"
		case r == byteOrderMark:
			return "holds a byte-order mark"
		case r == utf8.RuneError:
			return "holds a replacement character"
		case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			return "holds a character that cannot be seen"
		}
	}
	if strings.TrimSpace(s) != s {
		return "starts or ends with white space"
	}
	return ""
}

// allDigits reports whether s is ASCII digits and nothing else.
func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// inspected is a file found fit to write to: open, with its tag read.
type inspected struct {
	src    *os.File    // open for reading; the caller closes it
	info   os.FileInfo // of src, as it was opened
	tag    rawTag
	frames []span
}

// inspect opens the file at path and makes every check that does not depend
// on an entry: the file is a regular one its owner may write, it is not
// locked and its name leaves room for the new file's, and its tag, if it has
// one, is laid out in a way that is certain (checkedTag, checkedFrames). The
// lock and the name would stop the write anyway, without harm; they are
// checked here so that WriteRefusal can say so beforehand.
// It writes nothing. On an error, a refusal, nothing is left open.
func inspect(path string) (*inspected, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, refusal(ReasonUnreadable, cause(err))
	}
	if !info.Mode().IsRegular() {
		return nil, refusal(ReasonNotRegular)
	}
	// Replacing a file takes the folder's permission, not the file's, so a
	// read-only file would be replaced like any other. Read-only is how a
	// file is marked "leave alone".
	if info.Mode().Perm()&ownerWrite == 0 {
		return nil, refusal(ReasonReadOnly)
	}
	if locked(info) {
		return nil, refusal(ReasonLocked)
	}
	if len(filepath.Base(path))+tempNameExtra > maxFileName {
		return nil, refusal(ReasonNameTooLong)
	}
	src, err := os.Open(path)
	if err != nil {
		return nil, refusal(ReasonUnreadable, cause(err))
	}
	in, err := inspectOpen(src)
	if err != nil {
		src.Close()
		return nil, err
	}
	return in, nil
}

func inspectOpen(src *os.File) (*inspected, error) {
	info, err := src.Stat()
	if err != nil {
		return nil, refusal(ReasonUnreadable, cause(err))
	}
	tag, err := checkedTag(src, info.Size())
	if err != nil {
		return nil, err
	}
	frames, err := checkedFrames(tag)
	if err != nil {
		return nil, err
	}
	return &inspected{src: src, info: info, tag: tag, frames: frames}, nil
}

// rawTag is a file's ID3v2 tag as bytes.
type rawTag struct {
	version byte
	header  []byte // the tag header; nil for a file with no tag
	body    []byte // everything after the header: frames, then padding
	size    int64  // how much of the file the tag takes: 0 with no tag
}

// checkedTag reads the tag at the start of f, a file of fileSize bytes.
//
// A file that does not start with a tag gets a new one, but only when it
// starts as an MP3 does (startsWithMPEGAudio); otherwise it is refused
// (ReasonNotAudio). That keeps a tag off a WAV or MP4 file with an .mp3 name,
// off an empty file, and off a file whose tag comes after some junk, which
// would end up with two.
//
// A tag is refused when its header says its bytes are not plain frames one
// after another, or says something this code does not know the meaning of:
// a version other than 2.3 and 2.4, a revision other than 0, and every flag,
// since even the experimental one means the layout may be another.
func checkedTag(f *os.File, fileSize int64) (rawTag, error) {
	header := make([]byte, tagHeaderLen)
	n, err := io.ReadFull(f, header)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return rawTag{}, refusal(ReasonUnreadable, cause(err))
	}
	header = header[:n]
	if n < tagHeaderLen || !bytes.HasPrefix(header, []byte(id3Marker)) {
		if !startsWithMPEGAudio(header) {
			return rawTag{}, refusal(ReasonNotAudio)
		}
		return rawTag{version: newTagVersion}, nil
	}
	version := header[versionOffset]
	if version != 3 && version != 4 {
		return rawTag{}, refusal(ReasonTagVersion, "ID3v2.", version)
	}
	known := tagFlagUnsynchronised | tagFlagExtendedHeader | tagFlagExperimental
	if version == 4 {
		known |= tagFlagFooter
	}
	switch flags := header[flagsOffset]; {
	case header[revisionOffset] != 0:
		return rawTag{}, refusal(ReasonTagHeader, "revision ", header[revisionOffset])
	case flags&^known != 0:
		return rawTag{}, refusal(ReasonTagHeader, fmt.Sprintf("flags %#02x", flags))
	case flags&tagFlagUnsynchronised != 0:
		return rawTag{}, refusal(ReasonUnsynchronised)
	case flags&tagFlagExtendedHeader != 0:
		return rawTag{}, refusal(ReasonExtendedHeader)
	case flags&tagFlagFooter != 0:
		return rawTag{}, refusal(ReasonFooter)
	case flags&tagFlagExperimental != 0:
		return rawTag{}, refusal(ReasonTagHeader, "the experimental flag")
	}
	size, ok := synchsafe(header[sizeOffset:])
	if !ok {
		return rawTag{}, refusal(ReasonMalformed, "the tag's size is not valid")
	}
	if int64(tagHeaderLen+size) > fileSize {
		return rawTag{}, refusal(ReasonMalformed, "the tag is longer than the file")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(f, body); err != nil {
		return rawTag{}, refusal(ReasonUnreadable, cause(err))
	}
	return rawTag{version: version, header: header, body: body, size: int64(tagHeaderLen + size)}, nil
}

// startsWithMPEGAudio reports whether b starts with the header of an MP3
// frame, as an MP3 with no tag does: eleven sync bits, a version that is not
// the reserved one, layer III, and a bitrate and a sample rate that are real
// ones. Layers I and II are MPEG audio too, but not MP3, and with them text in
// UTF-16 (FF FE, then a letter) would pass. The "free" bitrate (0) is not
// accepted either: no MP3 in practice has it.
func startsWithMPEGAudio(b []byte) bool {
	const (
		headerLen       = 4
		syncBits        = 0xe0 // the top three bits of the second byte
		reservedVersion = 1
		layerIII        = 1
		freeBitrate     = 0
		badBitrate      = 0xf
		reservedRate    = 3
	)
	if len(b) < headerLen || b[0] != 0xff || b[1]&syncBits != syncBits {
		return false
	}
	version, layer := b[1]>>3&3, b[1]>>1&3
	bitrate, rate := b[2]>>4, b[2]>>2&3
	return version != reservedVersion && layer == layerIII &&
		bitrate != freeBitrate && bitrate != badBitrate && rate != reservedRate
}

// synchsafe reads four seven-bit bytes; ok is false when one has its top bit set.
func synchsafe(b []byte) (n int, ok bool) {
	for _, x := range b[:frameSizeLen] {
		if x&synchsafeBit != 0 {
			return 0, false
		}
		n = n<<synchsafeBits | int(x)
	}
	return n, true
}

func putSynchsafe(n int) []byte {
	return []byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
}

// span is one frame's place in a tag's body, header included, and its two
// flag bytes (see frameStatusOffset).
type span struct {
	id             string
	start, end     int
	status, format byte
}

// checkedFrames finds the frames of a tag and refuses the tag unless they are
// certain:
//
//   - they account for the whole tag (frameSpans), or ReasonMalformed;
//   - read with the frame sizes in the other version's form, they are not
//     other frames to read or replace (twoReadings), or ReasonAmbiguousSizes;
//   - a tag that declares a size holds at least one, or ReasonNoFrames;
//   - none of the frames that are read and replaced (readFrames) has a format
//     flag, or ReasonFrameFlags: such a frame is compressed, encrypted or
//     carries extra bytes before its text, so planning did not read what it
//     holds. Other frames may have any flags: they are copied, not read;
//   - none of the frames a write may take out (replaceableFrames) has a
//     status flag, or ReasonFrameFlags: the flags would go with the frame,
//     and one of them says the frame is read-only. This is asked of all four
//     whatever an entry would write, so that WriteRefusal can say it.
func checkedFrames(tag rawTag) ([]span, error) {
	frames, err := frameSpans(tag.body, tag.version == 4, false)
	if err != nil {
		return nil, err
	}
	// Whether this second walk reaches the end does not matter: see twoReadings.
	other, _ := frameSpans(tag.body, tag.version != 4, true)
	if twoReadings(frames, other) {
		return nil, refusal(ReasonAmbiguousSizes)
	}
	if len(tag.body) > 0 && len(frames) == 0 {
		return nil, refusal(ReasonNoFrames)
	}
	for _, f := range frames {
		if f.format != 0 && slices.Contains(readFrames, f.id) {
			return nil, refusal(ReasonFrameFlags, fmt.Sprintf("%s has format flags %#02x", f.id, f.format))
		}
		if f.status != 0 && slices.Contains(replaceableFrames, f.id) {
			return nil, refusal(ReasonFrameFlags, fmt.Sprintf("%s has status flags %#02x", f.id, f.status))
		}
	}
	return frames, nil
}

// twoReadings reports whether a tag's frames, as its version reads sizes, and
// the frames found reading sizes in the other version's form (other) are two
// different answers to what would be read and replaced.
//
// Old iTunes versions wrote plain sizes into ID3v2.4 tags, and other writers
// synchsafe sizes into ID3v2.3 tags. Such a tag nearly always fails the first
// walk, since a size read wrongly ends a frame in the middle of the next. But
// the bytes there may happen to read as a frame, or as padding, and then a
// "frame" to replace could be bytes inside a frame to keep, or a real genre
// frame could go unseen inside another and get a second one beside it.
//
// The other walk is not asked to account for the whole tag, as the first is:
// if the tag really is in the other form, it may still have a frame of no
// size in it, or junk after its frames, and a walk that gave up there would
// hide exactly the frames that matter. So that walk steps over empty frames
// and goes as far as frames go, and what it found up to there counts. The
// rule:
//
//   - every readFrames frame the other walk found must be one the first walk
//     found, at the same place with the same length and flags; and
//   - every readFrames frame of the first walk that starts before the point
//     the other walk got to must be one the other walk found too.
//
// A walk that found no frame got nowhere and says nothing: with a first frame
// that only reads one way, the other form has nothing for it. Frames of under
// 128 bytes read the same both ways, so the two walks agree up to the first
// larger frame, and tags of small frames always pass.
//
// Where the two differ over other frames only, it does not matter which is
// right: those bytes are copied as they are, however they divide into frames.
// That is common and harmless: a last frame of 128 bytes or more, read in the
// other form, is larger and ends in the padding.
//
// What this costs: a sound tag is refused when a frame of 128 bytes or more
// that is not too large (its other reading must still end inside the tag) is
// followed closely by one of the readFrames frames. What it cannot see: a tag
// in the other form whose other walk stops, on something that is no frame,
// before the frames that matter.
func twoReadings(frames, other []span) bool {
	read, otherRead := readSpans(frames), readSpans(other)
	for _, f := range otherRead {
		if !slices.Contains(read, f) {
			return true
		}
	}
	reached := 0
	if len(other) > 0 {
		reached = other[len(other)-1].end
	}
	for _, f := range read {
		if f.start < reached && !slices.Contains(otherRead, f) {
			return true
		}
	}
	return false
}

// readSpans is the frames among spans that are read or replaced (readFrames).
func readSpans(spans []span) []span {
	var read []span
	for _, f := range spans {
		if slices.Contains(readFrames, f.id) {
			read = append(read, f)
		}
	}
	return read
}

// frameSpans finds every frame of a tag's body by its header, reading the
// sizes as synchsafe (ID3v2.4) or plain (ID3v2.3) numbers, and refuses the
// body (ReasonMalformed) unless the frames account for all of it: each has an
// ID of capitals and digits and a size above zero, each ends inside the tag,
// and what follows the last is padding of zero bytes and nothing else. With
// the error it returns the frames it found up to there. With skipEmpty a
// frame of no size is stepped over instead of refused.
//
// The id3v2 library stops reading at a frame of no size and at a size that is
// not valid, without an error, so in both cases planning has not seen the
// whole tag.
func frameSpans(body []byte, synchsafeSizes, skipEmpty bool) ([]span, error) {
	var spans []span
	pos := 0
	for len(body)-pos >= frameHeaderLen && body[pos] != 0 {
		id := body[pos : pos+frameIDLen]
		if !isFrameID(id) {
			return spans, refusal(ReasonMalformed, fmt.Sprintf("no frame where one should start, at byte %d of the tag", tagHeaderLen+pos))
		}
		size, ok := frameSize(body[pos+frameIDLen:], synchsafeSizes)
		if !ok {
			return spans, refusal(ReasonMalformed, fmt.Sprintf("the size of frame %s is not valid", id))
		}
		if size == 0 && skipEmpty {
			pos += frameHeaderLen
			continue
		}
		if size == 0 {
			return spans, refusal(ReasonMalformed, fmt.Sprintf("frame %s has no size", id))
		}
		end := pos + frameHeaderLen + size
		if end > len(body) {
			return spans, refusal(ReasonMalformed, fmt.Sprintf("frame %s runs past the end of the tag", id))
		}
		spans = append(spans, span{id: string(id), start: pos, end: end, status: body[pos+frameStatusOffset], format: body[pos+frameFormatOffset]})
		pos = end
	}
	if len(bytes.Trim(body[pos:], "\x00")) > 0 {
		return spans, refusal(ReasonMalformed, fmt.Sprintf("no frame where one should start, at byte %d of the tag", tagHeaderLen+pos))
	}
	return spans, nil
}

func isFrameID(id []byte) bool {
	for _, c := range id {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// frameSize reads a frame's size: synchsafe as ID3v2.4 writes it, or a plain
// 32-bit number as ID3v2.3 does.
func frameSize(b []byte, synchsafeSizes bool) (int, bool) {
	if synchsafeSizes {
		return synchsafe(b)
	}
	return int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3]), true
}

// yearFrame is where a tag of the given version keeps the year.
func yearFrame(version byte) string {
	if version == 3 {
		return frameYear
	}
	return frameRecordingTime
}

// rebuilt is the whole new tag, header included: a frame for each value of
// add, then the old body without the frames those replace. A field's old
// frames all go, however many there are, so no field ends up with two; for
// the year that is both the v2.3 and the v2.4 frame, and the new one is the
// version's own (yearFrame). The original-release frames are not the year
// being written and stay. Everything else stays where it was, byte for byte,
// padding included.
//
// That goes for frames flagged "discard this frame when the tag is altered"
// too. The flag is for frames that describe the rest of the tag; the frames
// that carry it in practice are ones a player wrote for itself, and losing
// them without a word is worse than keeping one that may be stale.
func rebuilt(old rawTag, frames []span, add Fields) ([]byte, error) {
	var fresh []byte
	tooLong := false
	replaced := map[string]bool{}
	put := func(id, text string, replaces ...string) {
		if text == "" {
			return
		}
		if len(textBody(text, old.version)) > maxNewFrameBody {
			tooLong = true
		}
		fresh = append(fresh, textFrame(id, text, old.version)...)
		for _, r := range replaces {
			replaced[r] = true
		}
	}
	put(frameGenre, add.Genre, frameGenre)
	put(FrameLabel, add.Label, FrameLabel)
	put(yearFrame(old.version), add.Year, frameYear, frameRecordingTime)
	if tooLong { // checkValues refuses these with the detail; this is the last line
		return nil, refusal(ReasonInvalidValue, "a value is too long for its frame")
	}

	// The old body with the replaced frames cut out of it.
	body := fresh
	kept := 0
	for _, f := range frames {
		if replaced[f.id] {
			body = append(body, old.body[kept:f.start]...)
			kept = f.end
		}
	}
	body = append(body, old.body[kept:]...)
	if len(body) > maxSynchsafe {
		return nil, refusal(ReasonTooLarge)
	}

	// The same worked out the other way round, frame by frame: every frame
	// that stays, then what follows the last frame. The two must agree, or
	// something here cut where no frame ends.
	var check []byte
	end := 0
	for _, f := range frames {
		if !replaced[f.id] {
			check = append(check, old.body[f.start:f.end]...)
		}
		end = f.end
	}
	check = append(check, old.body[end:]...)
	if !bytes.Equal(body[len(fresh):], check) {
		return nil, refusal(ReasonNotVerified, "the frames kept are not the old frames less the ones replaced")
	}

	// The old header is kept but for its size. checkedTag let through only a
	// revision of 0 and no flags, which is what a new tag's header has too.
	header := []byte{id3Marker[0], id3Marker[1], id3Marker[2], old.version, 0, 0}
	if old.header != nil {
		header = append([]byte(nil), old.header[:sizeOffset]...)
	}
	header = append(header, putSynchsafe(len(body))...)
	return append(header, body...), nil
}

// textFrame is a text frame holding text, with no flags.
func textFrame(id, text string, version byte) []byte {
	body := textBody(text, version)
	frame := []byte(id)
	if version == 4 {
		frame = append(frame, putSynchsafe(len(body))...)
	} else {
		n := len(body)
		frame = append(frame, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	frame = append(frame, 0, 0) // flags
	return append(frame, body...)
}

// textBody is the body of a text frame holding text: the encoding's byte,
// then the text, with no terminator. ID3v2.4 text is UTF-8. ID3v2.3 has no
// UTF-8: text that fits ISO-8859-1 is written so, and any other as UTF-16,
// little-endian with a byte-order mark.
func textBody(text string, version byte) []byte {
	var body []byte
	switch {
	case version == 4:
		body = append([]byte{textUTF8}, text...)
	case isLatin1(text):
		body = []byte{textLatin1}
		for _, r := range text {
			body = append(body, byte(r))
		}
	default:
		body = []byte{textUTF16, 0xff, 0xfe}
		for _, u := range utf16.Encode([]rune(text)) {
			body = append(body, byte(u), byte(u>>8))
		}
	}
	return body
}

func isLatin1(s string) bool {
	for _, r := range s {
		if r > lastLatin1 {
			return false
		}
	}
	return true
}

// cause is an error's text without the paths that file errors carry: the
// failure is listed under the file's name already.
func cause(err error) string {
	var link *os.LinkError
	if errors.As(err, &link) {
		return link.Err.Error()
	}
	return readCause(err)
}

// replaceFile puts tag in place of the first oldTagSize bytes of the file at
// path, which is open as src and was opened in the state opened. The new file
// is made beside the old one under a name of its own, synced and closed with
// every error checked, and verified (verifyWritten). Only then is it renamed
// over the old file, and only if that is still the file that was opened,
// unchanged. Until the rename the old file is not written to at all. On any
// failure the new file is removed; when that fails too, the reason says so
// and names the file left behind.
//
// What it does not keep: the file's owner, creation time, access control list
// and extended attributes (Finder tags among them) are the new file's, and so
// is the modification time. A hard link to the old file keeps the old content.
func replaceFile(path string, src *os.File, opened os.FileInfo, oldTagSize int64, tag []byte, want fileTags) (err error) {
	failed := func(err error) error { return refusal(ReasonWriteFailed, cause(err)) }

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+tempFilePattern)
	if err != nil {
		return failed(err)
	}
	closed := false
	defer func() {
		if !closed {
			tmp.Close()
		}
		if err == nil {
			return
		}
		if rmErr := removeTemp(tmp.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = fmt.Errorf("%v; %s: %s", err, msgLeftBehind, filepath.Base(tmp.Name()))
		}
	}()

	if _, err := tmp.Write(tag); err != nil {
		return failed(err)
	}
	if _, err := src.Seek(oldTagSize, io.SeekStart); err != nil {
		return failed(err)
	}
	if _, err := io.Copy(tmp, src); err != nil {
		return failed(err)
	}
	if err := tmp.Chmod(opened.Mode().Perm()); err != nil {
		return failed(err)
	}
	if err := tmp.Sync(); err != nil {
		return failed(err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return failed(err)
	}
	if err := verifyWritten(tmp.Name(), tag, src, oldTagSize, opened.Size(), want); err != nil {
		return err
	}

	now, err := os.Lstat(path)
	if err != nil {
		return failed(err)
	}
	if !os.SameFile(opened, now) || now.Size() != opened.Size() || !now.ModTime().Equal(opened.ModTime()) {
		return refusal(ReasonChanged)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return failed(err)
	}
	return nil
}

// verifyWritten checks the new file at tmp before it may replace the old one,
// which is open as src and was oldSize bytes with a tag of oldTagSize. The
// new file must be exactly tag followed by the old file's bytes after its
// tag: the same length, and every byte the same, read from the new file and
// compared with tag and with src. Then its tags, read the way planning reads
// them, must be want. Any difference is ReasonNotVerified.
//
// The second check alone would pass a file with damaged artwork or audio; the
// first alone would pass a tag that readers do not read as intended.
func verifyWritten(tmp string, tag []byte, src *os.File, oldTagSize, oldSize int64, want fileTags) error {
	differs := func(what string) error { return refusal(ReasonNotVerified, what) }

	f, err := os.Open(tmp)
	if err != nil {
		return differs(cause(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return differs(cause(err))
	}
	if wantSize := int64(len(tag)) + oldSize - oldTagSize; info.Size() != wantSize {
		return differs(fmt.Sprintf("it is %d bytes, not %d", info.Size(), wantSize))
	}
	if same, err := sameBytes(f, bytes.NewReader(tag), int64(len(tag))); err != nil {
		return differs(cause(err))
	} else if !same {
		return differs("its tag is not the one that was written")
	}
	if _, err := src.Seek(oldTagSize, io.SeekStart); err != nil {
		return differs(cause(err))
	}
	if same, err := sameBytes(f, src, oldSize-oldTagSize); err != nil {
		return differs(cause(err))
	} else if !same {
		return differs("what follows its tag is not what followed the old tag")
	}

	got, _, err := readOpen(f)
	if err != nil {
		return differs(cause(err))
	}
	if got != want {
		return differs(fmt.Sprintf("it reads back as %q, not %q", fmt.Sprint(got), fmt.Sprint(want)))
	}
	return nil
}

// sameBytes reports whether the next n bytes of a and of b are the same. A
// reader that ends before n bytes is an error.
func sameBytes(a, b io.Reader, n int64) (bool, error) {
	bufA, bufB := make([]byte, compareBuffer), make([]byte, compareBuffer)
	for n > 0 {
		chunk := int(min(n, compareBuffer))
		if _, err := io.ReadFull(a, bufA[:chunk]); err != nil {
			return false, err
		}
		if _, err := io.ReadFull(b, bufB[:chunk]); err != nil {
			return false, err
		}
		if !bytes.Equal(bufA[:chunk], bufB[:chunk]) {
			return false, nil
		}
		n -= int64(chunk)
	}
	return true, nil
}
