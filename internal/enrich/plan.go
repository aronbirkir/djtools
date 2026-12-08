package enrich

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Skip is a track left alone, and why.
type Skip struct {
	// Name is the track as it is shown: its path from the music folder down
	// (Track.Rel), or the whole path when it is not under that folder.
	Name   string
	Reason string
	// Path is the file's whole path, for the steps that open the file.
	Path string
}

// Reasons a track is skipped or fails. Callers append detail after a colon.
const (
	ReasonUnreadable   = "cannot read tags"
	ReasonNoQuery      = "no artist or title to search for"
	ReasonNoResults    = "the source found nothing"
	ReasonWeakMatch    = "best match too weak" // detail: the score, then the candidate's artist and source
	ReasonNothingToAdd = "the match has nothing to add"
	ReasonLookupFailed = "lookup failed"
	// ReasonOtherVersion: the track is a remix or another version and only the
	// original was found. Its detail is otherVersionDetail.
	ReasonOtherVersion = "a different version"
)

// otherVersionDetail follows ReasonOtherVersion. It takes the best original
// found (its release, quoted) and the version brackets of the tag's title:
// `only "Hymn For The Weekend" found for (Seeb Remix)`.
const otherVersionDetail = "only %q found for %s"

// noteAlbumFormat is the note of an entry whose match is not the track's own
// release but an album or a compilation the track is on; it takes that
// release's title: `from "Version"`.
const noteAlbumFormat = "from %q"

// noteBorrowedFormat is the note of an entry whose genre is not the matched
// release's, which has no style to give, but that of the next candidate as
// good (see lender); it takes that candidate's release:
// `genre from "Peace Is The Mission"`.
const noteBorrowedFormat = "genre from %q"

// noteSeparator joins the notes of an entry that has more than one:
// `from "Essentials"; genre from "Peace Is The Mission"`.
const noteSeparator = "; "

// maxConsecutiveFailures is how many lookups may fail one after another before
// Build gives up: by then the source is down or refusing, and carrying on only
// spends the rate limit on more failures.
const maxConsecutiveFailures = 5

// ErrTooManyFailures means Build stopped after maxConsecutiveFailures lookups
// failed in a row.
var ErrTooManyFailures = errors.New("too many lookups failed in a row")

// StatusComplete is the status of a track that needs nothing.
const StatusComplete = "already complete"

// trackSeparator sits between the artist and the title where a track is named.
const trackSeparator = " - "

// Progress is one track that Build has dealt with.
type Progress struct {
	Done, Total int // Done counts this track
	// Track names it: "Artist - Title" as searched for, or the file's name
	// when there is nothing to search for.
	Track string
	// Status says what came of it: the band and source of a match
	// ("strong (discogs)"), StatusComplete, or the reason it was skipped or
	// failed, as the plan records it.
	Status string
	// LookedUp is false for a track that was dealt with without asking a
	// source: complete, unreadable, or with nothing to search for.
	LookedUp bool
}

// Entry is one file's proposed change.
type Entry struct {
	Path, Artist, Title string
	Old                 Fields // the effective current values (see current): the file's or the library's
	File                Fields // what the file itself holds, as readFile returned it
	// Planned is the state the file was in when it was read for the plan: its
	// own artist and title (Artist and Title above may be the library's), its
	// size and its modification time. Apply refuses a file in any other
	// state, and an entry that has none.
	Planned FileState
	New     Fields // only the values to write; "" leaves the field alone
	Band    Band
	Score   float64
	Source  string
	Matched string // the matched candidate's artist, to judge the score by
	// Note says why the entry needs a look before it is applied: the match is
	// an album the track is on, not the track's own release (noteAlbumFormat),
	// or the genre was taken from another candidate (noteBorrowedFormat); both,
	// joined by noteSeparator, when both hold. An entry with a note is never
	// strong.
	Note string
	// OtherStyles is what else the release New.Genre came from offered: its
	// specific styles after the one proposed, in the source's order. Nil when
	// no genre is proposed or it is not a style. For a borrowed genre they are
	// the lender's.
	OtherStyles []string
}

// Styles is the genre proposed for e followed by the other styles its release
// offered: what the genre may be changed to. Nil when no genre is proposed.
func (e Entry) Styles() []string {
	if e.New.Genre == "" {
		return nil
	}
	return append([]string{e.New.Genre}, e.OtherStyles...)
}

// WithStyle is e with style as its proposed genre, when style is one of
// Styles; otherwise e as it is and false. The offer stays whole: it is turned
// so that style comes first, so choosing OtherStyles[0] again and again goes
// through every style and back to the first. e itself is not changed.
func (e Entry) WithStyle(style string) (Entry, bool) {
	styles := e.Styles()
	for i, s := range styles {
		if s != style {
			continue
		}
		turned := append(append([]string{}, styles[i:]...), styles[:i]...)
		e.New.Genre = turned[0]
		e.OtherStyles = nil
		if len(turned) > 1 {
			e.OtherStyles = turned[1:]
		}
		return e, true
	}
	return e, false
}

// Plan is everything one run would do, worked out before any file is touched.
type Plan struct {
	Entries   []Entry // sorted by Path
	Skipped   []Skip  // sorted by Name
	Failed    []Skip  // lookups that errored; retried on the next run
	Unchanged int     // files that turned out to need nothing
	// Refused is the entries whose file the write step would refuse, with the
	// reason. Build does not set it: the command does (refusals), once the
	// plan is made, so that the table can say so before anything is asked.
	Refused []Skip
	// Fields is what the run worked on. Summary shows the columns of these
	// fields only; a plan with none set (one made by hand) shows them all.
	Fields FieldSet
}

// The names of the fields a run can work on, as --fields takes them.
const (
	fieldGenre = "genre"
	fieldLabel = "label"
	fieldYear  = "year"
)

// fieldNames is every field name, in the order they are listed and shown.
var fieldNames = []string{fieldGenre, fieldLabel, fieldYear}

// FieldSet is the choice of fields a run works on. It decides both which
// tracks need work (only a chosen field that is generic or missing counts) and
// what is proposed (only values for chosen fields).
type FieldSet struct{ Genre, Label, Year bool }

// AllFields is every field: what a run works on unless told otherwise.
func AllFields() FieldSet { return FieldSet{Genre: true, Label: true, Year: true} }

// field is the place in s of the field called name, or nil when name is not
// one of fieldNames.
func (s *FieldSet) field(name string) *bool {
	switch name {
	case fieldGenre:
		return &s.Genre
	case fieldLabel:
		return &s.Label
	case fieldYear:
		return &s.Year
	}
	return nil
}

// String lists the chosen fields in fieldNames order: "genre, label, year".
func (s FieldSet) String() string {
	var names []string
	for _, name := range fieldNames {
		if *s.field(name) {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

// parseFields reads a comma-separated list of field names. Case and the spaces
// around a name do not matter, and a name given twice counts once. An empty or
// unknown name is an error, which says what the names are.
func parseFields(list string) (FieldSet, error) {
	var set FieldSet
	for _, part := range strings.Split(list, ",") {
		chosen := set.field(strings.ToLower(strings.TrimSpace(part)))
		if chosen == nil {
			return FieldSet{}, fmt.Errorf("%q is not a field; choose from %s", strings.TrimSpace(part), AllFields())
		}
		*chosen = true
	}
	return set, nil
}

// needsWork reports whether one of the chosen fields is generic (genre) or
// missing in f.
func (s FieldSet) needsWork(f Fields) bool {
	return s.Genre && IsGeneric(f.Genre) ||
		s.Label && strings.TrimSpace(f.Label) == "" ||
		s.Year && strings.TrimSpace(f.Year) == ""
}

// Build looks every track up and works out what would change in fields, the
// fields the run works on: a track complete in those is left alone without a
// lookup, and nothing is proposed for any other field. It never writes.
//
// What a match gives depends on what it is a match of (see Rank). A remix or
// other version for which only the original was found is skipped
// (ReasonOtherVersion). A match that is an album the track is on, and one
// whose genre had to be taken from another candidate (see lender), are capped
// at BandMedium and say so in Entry.Note.
// progress, when non-nil, is called once for each track as soon as it has been
// dealt with, in order. A track the run stops on is reported only when it went
// into the plan.
//
// Most lookup errors are recorded in Failed and the run moves on. It stops
// early, returning the plan so far together with the error, when carrying on is
// pointless: ctx was cancelled (the context's error), the cache cannot be
// written (ErrCacheWrite), a source went on throttling through every retry
// (ErrThrottled; that track is in Failed), or maxConsecutiveFailures lookups in
// a row failed (ErrTooManyFailures). A cache hit is a success and ends such a
// row. When the
// source rejects the credentials it returns ErrUnauthorized and no plan.
func Build(ctx context.Context, tracks []Track, src Source, fields FieldSet, progress func(Progress)) (*Plan, error) {
	return BuildUpTo(ctx, tracks, src, fields, 0, progress)
}

// BuildUpTo is Build that stops once limit tracks have been proposed an
// update; 0 means no limit. Only a track that ends up in Entries counts: one
// that is already complete, or was skipped or failed, does not, so a track
// the library still calls generic after its file was written, and one that
// never matches, cannot use the limit up run after run. The tracks after the
// last one counted are not read and not reported to progress.
func BuildUpTo(ctx context.Context, tracks []Track, src Source, fields FieldSet, limit int, progress func(Progress)) (*Plan, error) {
	p := &Plan{Fields: fields}
	defer p.sort() // on every way out, so a partial plan is ordered too
	failedInARow := 0
	for i, t := range tracks {
		if limit > 0 && len(p.Entries) >= limit {
			break
		}
		if err := ctx.Err(); err != nil {
			return p, err
		}
		// The file's name, until there is a query to name the track by.
		name, lookedUp := filepath.Base(t.Path), false
		report := func(status string) {
			if progress != nil {
				progress(Progress{Done: i + 1, Total: len(tracks), Track: name, Status: status, LookedUp: lookedUp})
			}
		}
		shown := firstNonEmpty(t.Rel, t.Path)
		skip := func(reason string) {
			p.Skipped = append(p.Skipped, Skip{Name: shown, Reason: reason, Path: t.Path})
			report(reason)
		}
		tags, state, err := readState(t.Path)
		if err != nil {
			skip(ReasonUnreadable + ": " + readCause(err))
			continue
		}
		q := Query{
			Artist: firstNonEmpty(tags.Artist, clean(t.Artist, false)),
			Title:  firstNonEmpty(tags.Title, clean(t.Title, false)),
		}
		if q.Artist != "" && q.Title != "" {
			name = q.Artist + trackSeparator + q.Title
		}
		cur := current(tags.Fields, t)
		if !fields.needsWork(cur) {
			p.Unchanged++
			report(StatusComplete)
			continue
		}
		if q.Artist == "" || q.Title == "" {
			skip(ReasonNoQuery)
			continue
		}
		lookedUp = true
		cands, err := src.Lookup(ctx, q)
		if err != nil {
			switch {
			case ctx.Err() != nil:
				return p, ctx.Err()
			case errors.Is(err, ErrUnauthorized):
				return nil, err
			case errors.Is(err, ErrCacheWrite):
				return p, err
			}
			failed := Skip{Name: shown, Reason: ReasonLookupFailed + ": " + err.Error(), Path: t.Path}
			p.Failed = append(p.Failed, failed)
			report(failed.Reason)
			if errors.Is(err, ErrThrottled) {
				return p, err
			}
			if failedInARow++; failedInARow >= maxConsecutiveFailures {
				return p, fmt.Errorf("%w (%d); the last error: %v", ErrTooManyFailures, failedInARow, err)
			}
			continue
		}
		failedInARow = 0
		m, ok := Rank(q, cands)
		if !ok {
			skip(ReasonNoResults)
			continue
		}
		if m.Band == BandWeak {
			skip(fmt.Sprintf("%s: %.2f (%s)", ReasonWeakMatch, m.Score, whose(m.Candidate)))
			continue
		}
		if m.OtherVersion {
			skip(ReasonOtherVersion + ": " + fmt.Sprintf(otherVersionDetail,
				releaseName(m.Candidate), strings.Join(versionBrackets(trackTitle(q)), " ")))
			continue
		}
		var notes []string
		if onAnotherRelease(q, m.Candidate) {
			notes = append(notes, fmt.Sprintf(noteAlbumFormat, m.Candidate.Release))
		}
		add := propose(cur, m.Candidate, fields)
		// styles is where add.Genre comes from, when it is a style: add.Genre
		// is the first of them.
		var styles []string
		if fields.Genre && IsGeneric(cur.Genre) {
			styles = specificStyles(m.Candidate.Styles)
			if len(styles) == 0 {
				if from, ok := lender(m.Rest); ok {
					styles = specificStyles(from.Styles)
					add.Genre = styles[0]
					notes = append(notes, fmt.Sprintf(noteBorrowedFormat, releaseName(from)))
				}
			}
		}
		var others []string
		if len(styles) > 1 {
			others = styles[1:]
		}
		if len(notes) > 0 {
			m.Band = min(m.Band, BandMedium)
		}
		if add == (Fields{}) {
			skip(ReasonNothingToAdd)
			continue
		}
		p.Entries = append(p.Entries, Entry{
			Path: t.Path, Artist: q.Artist, Title: q.Title,
			Old: cur, File: tags.Fields, Planned: state, New: add,
			Band: m.Band, Score: m.Score, Source: m.Candidate.Source, Matched: m.Candidate.Artist,
			Note: strings.Join(notes, noteSeparator), OtherStyles: others,
		})
		report(matchStatus(m))
	}
	return p, nil
}

// onAnotherRelease reports whether c, the match for q, names a release that is
// not the track itself (isTrack): the track was found only on an album or a
// compilation, whose styles describe all of it. Such a match is never strong,
// however well it scores. A candidate with no release title (MusicBrainz's)
// stands for the recording and is not held to this.
func onAnotherRelease(q Query, c Candidate) bool {
	return c.Release != "" && !isTrack(q, c)
}

// lender is the candidate a genre may be borrowed from when the chosen one has
// no specific style: the first of rest (Match.Rest: as good a match, and a
// release of the track too when the chosen one is) that has one. Only the
// genre is ever borrowed; label and year are the chosen candidate's. A
// borrowed genre goes to review with a note, never straight into a file.
func lender(rest []Candidate) (Candidate, bool) {
	for _, c := range rest {
		if len(specificStyles(c.Styles)) > 0 {
			return c, true
		}
	}
	return Candidate{}, false
}

// specificStyles is the styles that may become a genre: trimmed, without the
// generic ones, and each once, where it first comes.
func specificStyles(styles []string) []string {
	var specific []string
	seen := map[string]bool{}
	for _, style := range styles {
		if style = strings.TrimSpace(style); !IsGeneric(style) && !seen[style] {
			seen[style] = true
			specific = append(specific, style)
		}
	}
	return specific
}

// releaseName names a candidate by its release, or by what else it has when
// it has none: the recording's title, then the artist.
func releaseName(c Candidate) string {
	return firstNonEmpty(c.Release, firstNonEmpty(c.Title, c.Artist))
}

// readCause is why a file could not be read, without the file's path: the
// line it goes on names the file already.
func readCause(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return err.Error()
}

// matchStatus is the progress status of a match that is used: its band and,
// when the candidate has one, the source it came from.
func matchStatus(m Match) string {
	if m.Candidate.Source == "" {
		return m.Band.String()
	}
	return fmt.Sprintf("%s (%s)", m.Band, m.Candidate.Source)
}

// whose names a candidate for a skip line: its artist and, when it has one,
// the source it came from. A Fallback pools the candidates of several sources,
// so the artist alone does not say whose answer was the best.
func whose(c Candidate) string {
	if c.Source == "" {
		return c.Artist
	}
	return c.Artist + ", " + c.Source
}

func (p *Plan) sort() {
	sort.Slice(p.Entries, func(i, j int) bool { return p.Entries[i].Path < p.Entries[j].Path })
	sort.Slice(p.Skipped, func(i, j int) bool { return p.Skipped[i].Name < p.Skipped[j].Name })
	sort.Slice(p.Failed, func(i, j int) bool { return p.Failed[i].Name < p.Failed[j].Name })
}

// current is each field's effective value: the file's own when it has one,
// otherwise the library's. A file with only an ID3v1 tag reads as empty, and
// proposing to "fill" what the library already shows would be wrong. Genre has
// its own rule, effectiveGenre.
func current(file Fields, t Track) Fields {
	year := ""
	if t.Year > 0 {
		year = strconv.Itoa(t.Year)
	}
	return Fields{
		Genre: effectiveGenre(file.Genre, clean(t.Genre, true)),
		Label: firstNonEmpty(file.Label, clean(t.Label, true)),
		Year:  firstNonEmpty(file.Year, year),
	}
}

// effectiveGenre is the genre a track counts as having: the file's when that
// says something, otherwise the library's when that does. A generic genre in
// the file must not hide a specific one the owner chose in rekordbox. When both
// are generic it is the file's, or the library's if the file has none.
func effectiveGenre(file, library string) string {
	switch {
	case !IsGeneric(file):
		return file
	case !IsGeneric(library):
		return library
	}
	return firstNonEmpty(file, library)
}

// propose applies the write rules to the chosen fields: a generic genre is
// replaced by the first style that is not itself generic (or, when there are
// no styles and the genre is empty, the first broad genre); label and year are
// filled only when empty. Nothing else is ever changed, and nothing is
// proposed for a field that is not chosen, empty or not.
func propose(old Fields, c Candidate, fields FieldSet) Fields {
	var add Fields
	if fields.Genre && IsGeneric(old.Genre) {
		g := ""
		switch {
		case len(c.Styles) > 0:
			if specific := specificStyles(c.Styles); len(specific) > 0 {
				g = specific[0]
			}
		case strings.TrimSpace(old.Genre) == "" && len(c.Genres) > 0:
			g = strings.TrimSpace(c.Genres[0])
		}
		if g != "" && !IsGeneric(g) {
			add.Genre = g
		}
	}
	if fields.Label && strings.TrimSpace(old.Label) == "" {
		add.Label = strings.TrimSpace(c.Label)
	}
	if fields.Year && strings.TrimSpace(old.Year) == "" && c.Year > 0 {
		add.Year = strconv.Itoa(c.Year)
	}
	return add
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
