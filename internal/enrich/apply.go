package enrich

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf16"
)

// Reasons Apply leaves a file alone. Those marked "detail" are followed by a
// colon and more. A file that cannot be opened or read is ReasonUnreadable.
const (
	// ReasonChanged: the file's tags, or the file itself, are no longer what
	// the plan was made from.
	ReasonChanged = "tags changed since the plan was made"
	// ReasonNothingToWrite: the entry proposes no value.
	ReasonNothingToWrite = "nothing to write"
	// ReasonNotRegular: a symbolic link or anything else that is not a plain
	// file. Writing replaces the file, which would turn a link into a copy.
	ReasonNotRegular = "not a regular file"
	// ReasonTagVersion: not ID3v2.3 or ID3v2.4. Detail: the version.
	ReasonTagVersion = "the ID3 tag's version is not one that can be written"
	// The three header flags that change how a tag is laid out.
	ReasonUnsynchronised = "the ID3 tag uses unsynchronisation"
	ReasonExtendedHeader = "the ID3 tag has an extended header"
	ReasonFooter         = "the ID3 tag has a footer"
	// ReasonNoFrames: the tag declares a size and holds no frame.
	ReasonNoFrames = "the ID3 tag has no frames"
	// ReasonMalformed: the tag's frames do not add up to the tag. Detail: what
	// is wrong.
	ReasonMalformed = "the ID3 tag cannot be read whole"
	// ReasonWriteFailed: the new file could not be written or put in place.
	// Detail: the cause.
	ReasonWriteFailed = "cannot write the file"
	// ReasonNotVerified: the new file, read back before it replaced the old
	// one, did not hold what was planned.
	ReasonNotVerified = "the new tag did not read back as planned"
)

// The ID3v2 tag header: "ID3", version, revision, flags, and the size of what
// follows as four synchsafe (seven-bit) bytes.
const (
	id3Marker       = "ID3"
	tagHeaderLen    = 10
	frameHeaderLen  = 10
	frameIDLen      = 4
	versionOffset   = 3
	flagsOffset     = 5
	sizeOffset      = 6
	maxSynchsafe    = 1<<28 - 1
	newTagVersion   = 4 // for a file that has no tag
	synchsafeBit    = 0x80
	synchsafeBits   = 7
	textLatin1      = 0 // a text frame's first byte: ISO-8859-1
	textUTF16       = 1 // UTF-16 with a byte-order mark
	textUTF8        = 3 // UTF-8, ID3v2.4 only
	lastLatin1      = 0xff
	tempFilePattern = ".*.dj-enrich.tmp" // after the file's own name
)

// Flags of the tag header.
const (
	tagFlagUnsynchronised byte = 1 << 7
	tagFlagExtendedHeader byte = 1 << 6
	tagFlagFooter         byte = 1 << 4
)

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
// A tag is refused, with one of the Reason constants, when its layout is not
// certain: see checkedTag and frameSpans. The new file is written beside the
// old one, synced, read back with readFile and only then renamed over it.
func Apply(entries []Entry) *ApplyResult {
	res := &ApplyResult{}
	for _, e := range entries {
		if err := applyOne(e); err != nil {
			res.Failures = append(res.Failures, Skip{Name: e.Path, Reason: err.Error(), Path: e.Path})
			continue
		}
		res.Written++
	}
	return res
}

// refusal is an error made of a reason and, optionally, its detail.
func refusal(reason string, detail ...any) error {
	if len(detail) == 0 {
		return errors.New(reason)
	}
	return errors.New(reason + ": " + fmt.Sprint(detail...))
}

func applyOne(e Entry) error {
	if e.New == (Fields{}) {
		return refusal(ReasonNothingToWrite)
	}
	info, err := os.Lstat(e.Path)
	if err != nil {
		return refusal(ReasonUnreadable, readCause(err))
	}
	if !info.Mode().IsRegular() {
		return refusal(ReasonNotRegular)
	}
	src, err := os.Open(e.Path)
	if err != nil {
		return refusal(ReasonUnreadable, readCause(err))
	}
	defer src.Close()
	opened, err := src.Stat()
	if err != nil {
		return refusal(ReasonUnreadable, readCause(err))
	}

	old, err := checkedTag(src, opened.Size())
	if err != nil {
		return err
	}
	frames, err := frameSpans(old.body, old.version)
	if err != nil {
		return err
	}
	if len(old.body) > 0 && len(frames) == 0 {
		return refusal(ReasonNoFrames)
	}

	// The plan may be minutes or hours old, and rekordbox may have written the
	// file in between. This is the reading the plan was made from (readFile),
	// compared with what the file held then, never with Entry.Old, which may
	// be the library's value.
	before, err := readFile(e.Path)
	if err != nil {
		return refusal(ReasonUnreadable, readCause(err))
	}
	if before.Fields != e.File {
		return refusal(ReasonChanged)
	}
	want := before
	want.Fields = overlay(before.Fields, e.New)

	tag, err := rebuilt(old, frames, e.New)
	if err != nil {
		return err
	}
	return replaceFile(e.Path, src, opened, old.size, tag, want)
}

// overlay is old with every value of add that is not empty put over it.
func overlay(old, add Fields) Fields {
	return Fields{
		Genre: firstNonEmpty(add.Genre, old.Genre),
		Label: firstNonEmpty(add.Label, old.Label),
		Year:  firstNonEmpty(add.Year, old.Year),
	}
}

// rawTag is a file's ID3v2 tag as bytes.
type rawTag struct {
	version byte
	header  []byte // the tag header; nil for a file with no tag
	body    []byte // everything after the header: frames, then padding
	size    int64  // how much of the file the tag takes: 0 with no tag
}

// checkedTag reads the tag at the start of f, a file of fileSize bytes. A file
// that does not start with a tag has none: it gets a new one. It refuses the
// tags whose bytes are not laid out as plain frames one after another:
// versions other than 2.3 and 2.4, and the unsynchronisation, extended-header
// and footer flags.
func checkedTag(f *os.File, fileSize int64) (rawTag, error) {
	header := make([]byte, tagHeaderLen)
	if _, err := io.ReadFull(f, header); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return rawTag{version: newTagVersion}, nil
		}
		return rawTag{}, refusal(ReasonUnreadable, readCause(err))
	}
	if !bytes.HasPrefix(header, []byte(id3Marker)) {
		return rawTag{version: newTagVersion}, nil
	}
	version := header[versionOffset]
	if version != 3 && version != 4 {
		return rawTag{}, refusal(ReasonTagVersion, "ID3v2.", version)
	}
	switch flags := header[flagsOffset]; {
	case flags&tagFlagUnsynchronised != 0:
		return rawTag{}, refusal(ReasonUnsynchronised)
	case flags&tagFlagExtendedHeader != 0:
		return rawTag{}, refusal(ReasonExtendedHeader)
	case flags&tagFlagFooter != 0:
		return rawTag{}, refusal(ReasonFooter)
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
		return rawTag{}, refusal(ReasonUnreadable, readCause(err))
	}
	return rawTag{version: version, header: header, body: body, size: int64(tagHeaderLen + size)}, nil
}

// synchsafe reads four seven-bit bytes; ok is false when one has its top bit set.
func synchsafe(b []byte) (n int, ok bool) {
	for _, x := range b[:4] {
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

// span is one frame's place in a tag's body, header included.
type span struct {
	id         string
	start, end int
}

// frameSpans finds every frame of a tag's body by its header, and refuses the
// body (ReasonMalformed) unless the frames account for all of it: each has an
// ID of capitals and digits and a size above zero, each ends inside the tag,
// and what follows the last is padding of zero bytes and nothing else.
//
// That is what tells a tag apart from one whose sizes are written in the other
// version's form (a v2.4 tag with plain sizes, as old iTunes versions wrote):
// read wrongly, a frame ends in the middle of the next, where there is neither
// a frame ID nor padding. The id3v2 library stops at such a place without an
// error, and a frame of no size ends its reading too, so in both cases
// planning has not seen the whole tag.
func frameSpans(body []byte, version byte) ([]span, error) {
	var spans []span
	pos := 0
	for len(body)-pos >= frameHeaderLen && body[pos] != 0 {
		id := body[pos : pos+frameIDLen]
		if !isFrameID(id) {
			return nil, refusal(ReasonMalformed, fmt.Sprintf("no frame where one should start, at byte %d of the tag", tagHeaderLen+pos))
		}
		size, ok := frameSize(body[pos+frameIDLen:], version)
		if !ok {
			return nil, refusal(ReasonMalformed, fmt.Sprintf("the size of frame %s is not valid", id))
		}
		if size == 0 {
			return nil, refusal(ReasonMalformed, fmt.Sprintf("frame %s has no size", id))
		}
		end := pos + frameHeaderLen + size
		if end > len(body) {
			return nil, refusal(ReasonMalformed, fmt.Sprintf("frame %s runs past the end of the tag", id))
		}
		spans = append(spans, span{id: string(id), start: pos, end: end})
		pos = end
	}
	if len(bytes.Trim(body[pos:], "\x00")) > 0 {
		return nil, refusal(ReasonMalformed, fmt.Sprintf("no frame where one should start, at byte %d of the tag", tagHeaderLen+pos))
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

// frameSize reads a frame's size: synchsafe in ID3v2.4, a plain 32-bit number
// in ID3v2.3.
func frameSize(b []byte, version byte) (int, bool) {
	if version == 4 {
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
func rebuilt(old rawTag, frames []span, add Fields) ([]byte, error) {
	var fresh []byte
	replaced := map[string]bool{}
	put := func(id, text string, replaces ...string) {
		if text == "" {
			return
		}
		fresh = append(fresh, textFrame(id, text, old.version)...)
		for _, r := range replaces {
			replaced[r] = true
		}
	}
	put(frameGenre, add.Genre, frameGenre)
	put(FrameLabel, add.Label, FrameLabel)
	put(yearFrame(old.version), add.Year, frameYear, frameRecordingTime)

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
		return nil, refusal(ReasonWriteFailed, "the tag would be larger than ID3 allows")
	}

	// The old header's revision and remaining flags are kept; only the size
	// is new.
	header := []byte{id3Marker[0], id3Marker[1], id3Marker[2], old.version, 0, 0}
	if old.header != nil {
		header = append([]byte(nil), old.header[:sizeOffset]...)
	}
	header = append(header, putSynchsafe(len(body))...)
	return append(header, body...), nil
}

// textFrame is a text frame holding text, with no flags. ID3v2.4 text is
// UTF-8. ID3v2.3 has no UTF-8: text that fits ISO-8859-1 is written so, and
// any other as UTF-16, little-endian with a byte-order mark.
func textFrame(id, text string, version byte) []byte {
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

func isLatin1(s string) bool {
	for _, r := range s {
		if r > lastLatin1 {
			return false
		}
	}
	return true
}

// replaceFile puts tag in place of the first oldTagSize bytes of the file at
// path, which is open as src and was opened in the state opened. The new file
// is made beside the old one under a name of its own, synced and closed with
// every error checked, and read back: it must hold want. Only then is it
// renamed over the old file, and only if that is still the file that was
// opened, unchanged. Until the rename the old file is not written to at all,
// and on any failure the new one is removed.
//
// What it does not keep: the file's owner, extended attributes (Finder tags
// among them) and modification time are the new file's. A hard link to the old
// file keeps the old content.
func replaceFile(path string, src *os.File, opened os.FileInfo, oldTagSize int64, tag []byte, want fileTags) (err error) {
	failed := func(err error) error { return refusal(ReasonWriteFailed, readCause(err)) }

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+tempFilePattern)
	if err != nil {
		return failed(err)
	}
	closed := false
	defer func() {
		if !closed {
			tmp.Close()
		}
		if err != nil {
			os.Remove(tmp.Name())
		}
	}()

	if _, err := tmp.Write(tag); err != nil {
		return failed(err)
	}
	if _, err := src.Seek(oldTagSize, io.SeekStart); err != nil {
		return failed(err)
	}
	audio, err := io.Copy(tmp, src)
	if err != nil {
		return failed(err)
	}
	if audio != opened.Size()-oldTagSize {
		return refusal(ReasonChanged)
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

	got, err := readFile(tmp.Name())
	if err != nil {
		return refusal(ReasonNotVerified, readCause(err))
	}
	if got != want {
		return refusal(ReasonNotVerified, fmt.Sprintf("read %+v, planned %+v", got.Fields, want.Fields))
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
