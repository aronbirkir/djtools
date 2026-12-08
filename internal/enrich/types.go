// Package enrich fills missing genre, label and year in MP3 tags from online
// music databases.
package enrich

import (
	"context"
	"errors"
)

// UserAgent identifies this tool to the services it calls; both Discogs and
// MusicBrainz require one. The form is the one MusicBrainz documents:
// name/version ( contact-url ).
const UserAgent = "djtools/0.1 ( https://github.com/aronbirkir/djtools )"

// Source names, used in candidates, cache keys and reports.
const (
	SourceDiscogs     = "discogs"
	SourceMusicBrainz = "musicbrainz"
)

// ErrUnauthorized means a source rejected the credentials. It stops the run:
// every later lookup would fail the same way.
var ErrUnauthorized = errors.New("source rejected the credentials")

// Query identifies the track to look up.
type Query struct{ Artist, Title string }

// Candidate is one possible match from a source.
type Candidate struct {
	Source string
	Artist string
	// Title is the track title when the source reports one. Discogs search
	// results carry only a release title, so it is empty for Discogs.
	Title string
	// Release is the title of the release the candidate stands for: for
	// Discogs the part of the result's title after the " - ", which is the
	// track's own title for a single and something else for an album. Empty
	// for MusicBrainz.
	Release string
	Genres  []string // broad genres, for example "Electronic"
	Styles  []string // specific styles, for example "Deep House"
	Label   string
	Year    int // 0 when unknown
	// Popularity is how many Discogs users own the release (community.have);
	// 0 when unknown, as it always is for MusicBrainz.
	Popularity int
}

// Source looks a track up. No match is a nil slice and a nil error.
type Source interface {
	Name() string
	Lookup(ctx context.Context, q Query) ([]Candidate, error)
}
