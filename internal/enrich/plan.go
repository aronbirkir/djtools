package enrich

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// Skip is a track left alone, and why. Name is the file path.
type Skip struct{ Name, Reason string }

// Reasons a track is skipped or fails. Callers append detail after a colon.
const (
	ReasonUnreadable   = "cannot read tags"
	ReasonNoQuery      = "no artist or title to search for"
	ReasonNoMatch      = "no confident match"
	ReasonNothingToAdd = "the match has nothing to add"
	ReasonLookupFailed = "lookup failed"
)

// progressEvery is how many tracks pass between progress callbacks.
const progressEvery = 50

// Entry is one file's proposed change.
type Entry struct {
	Path, Artist, Title string
	Old                 Fields // the current values: the file's, or the library's where the file has none
	New                 Fields // only the values to write; "" leaves the field alone
	Band                Band
	Score               float64
	Source              string
}

// Plan is everything one run would do, worked out before any file is touched.
type Plan struct {
	Entries   []Entry // sorted by Path
	Skipped   []Skip  // sorted by Name
	Failed    []Skip  // lookups that errored; retried on the next run
	Unchanged int     // files that turned out to need nothing
}

// Build looks every track up and works out what would change. It never writes.
// progress, when non-nil, is called every progressEvery tracks.
//
// It stops with an error only when the run cannot continue: the source rejected
// the credentials, or ctx was cancelled. Any other lookup error is recorded in
// Failed and the run moves on.
func Build(ctx context.Context, tracks []Track, src Source, progress func(done, total int)) (*Plan, error) {
	p := &Plan{}
	for i, t := range tracks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if progress != nil && i > 0 && i%progressEvery == 0 {
			progress(i, len(tracks))
		}
		tags, err := readFile(t.Path)
		if err != nil {
			p.Skipped = append(p.Skipped, Skip{t.Path, ReasonUnreadable + ": " + err.Error()})
			continue
		}
		cur := current(tags.Fields, t)
		if !needsWork(cur) {
			p.Unchanged++
			continue
		}
		q := Query{
			Artist: firstNonEmpty(tags.Artist, clean(t.Artist, false)),
			Title:  firstNonEmpty(tags.Title, clean(t.Title, false)),
		}
		if q.Artist == "" || q.Title == "" {
			p.Skipped = append(p.Skipped, Skip{t.Path, ReasonNoQuery})
			continue
		}
		cands, err := src.Lookup(ctx, q)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) || ctx.Err() != nil {
				return nil, err
			}
			p.Failed = append(p.Failed, Skip{t.Path, ReasonLookupFailed + ": " + err.Error()})
			continue
		}
		m, ok := Rank(q, cands)
		if !ok || m.Band == BandWeak {
			p.Skipped = append(p.Skipped, Skip{t.Path, ReasonNoMatch})
			continue
		}
		add := propose(cur, m.Candidate)
		if add == (Fields{}) {
			p.Skipped = append(p.Skipped, Skip{t.Path, ReasonNothingToAdd})
			continue
		}
		p.Entries = append(p.Entries, Entry{
			Path: t.Path, Artist: q.Artist, Title: q.Title,
			Old: cur, New: add,
			Band: m.Band, Score: m.Score, Source: m.Candidate.Source,
		})
	}
	sort.Slice(p.Entries, func(i, j int) bool { return p.Entries[i].Path < p.Entries[j].Path })
	sort.Slice(p.Skipped, func(i, j int) bool { return p.Skipped[i].Name < p.Skipped[j].Name })
	sort.Slice(p.Failed, func(i, j int) bool { return p.Failed[i].Name < p.Failed[j].Name })
	return p, nil
}

// current is each field's effective value: the file's own when it has one,
// otherwise the library's. A file with only an ID3v1 tag reads as empty, and
// proposing to "fill" what the library already shows would be wrong.
func current(file Fields, t Track) Fields {
	year := ""
	if t.Year > 0 {
		year = strconv.Itoa(t.Year)
	}
	return Fields{
		Genre: firstNonEmpty(file.Genre, clean(t.Genre, true)),
		Label: firstNonEmpty(file.Label, clean(t.Label, true)),
		Year:  firstNonEmpty(file.Year, year),
	}
}

func needsWork(f Fields) bool {
	return IsGeneric(f.Genre) || strings.TrimSpace(f.Label) == "" || strings.TrimSpace(f.Year) == ""
}

// propose applies the write rules: a generic genre is replaced by the first
// style that is not itself generic (or, when there are no styles and the genre
// is empty, the first broad genre); label and
// year are filled only when empty. Nothing else is ever changed.
func propose(old Fields, c Candidate) Fields {
	var add Fields
	if IsGeneric(old.Genre) {
		g := ""
		switch {
		case len(c.Styles) > 0:
			for _, style := range c.Styles {
				if style = strings.TrimSpace(style); !IsGeneric(style) {
					g = style
					break
				}
			}
		case strings.TrimSpace(old.Genre) == "" && len(c.Genres) > 0:
			g = strings.TrimSpace(c.Genres[0])
		}
		if g != "" && !IsGeneric(g) {
			add.Genre = g
		}
	}
	if strings.TrimSpace(old.Label) == "" {
		add.Label = strings.TrimSpace(c.Label)
	}
	if strings.TrimSpace(old.Year) == "" && c.Year > 0 {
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
