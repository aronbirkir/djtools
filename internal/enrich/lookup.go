package enrich

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/aronbirkir/djtools/internal/rekordbox"
)

// Selection is the tracks of a rekordbox export that a run would look up,
// and what was counted on the way.
type Selection struct {
	Tracks []Track
	// MusicDir is the music folder as a whole path.
	MusicDir string
	// InLibrary counts the export's tracks, UnderMusic those of them whose
	// file is under MusicDir.
	InLibrary, UnderMusic int
}

// SelectFrom reads the export at xmlPath and picks the tracks under musicDir
// that need work in fields; folder, when not empty, narrows them to that
// folder. It reads the export and writes nothing.
func SelectFrom(xmlPath, musicDir, folder string, fields FieldSet) (*Selection, error) {
	f, err := os.Open(xmlPath)
	if err != nil {
		return nil, err
	}
	coll, err := rekordbox.Parse(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	if musicDir, err = filepath.Abs(musicDir); err != nil {
		return nil, err
	}
	if folder != "" {
		if folder, err = filepath.Abs(folder); err != nil {
			return nil, err
		}
	}
	host := rekordbox.CurrentHost()
	return &Selection{
		Tracks:     Select(coll, musicDir, host, folder, fields),
		MusicDir:   musicDir,
		InLibrary:  len(coll.Tracks),
		UnderMusic: len(libraryTracks(coll, musicDir, host)),
	}, nil
}

// NoneUnderMusic reports that the library has tracks and none of them is
// under the music folder: the folder is most likely reached another way than
// rekordbox reaches it, through a link say.
func (s *Selection) NoneUnderMusic() bool {
	return s.InLibrary > 0 && s.UnderMusic == 0
}

// Plan looks the selected tracks up (BuildUpTo) and records in Plan.Refused
// the entries whose file the write step would refuse. The plan and the error
// are BuildUpTo's.
func (s *Selection) Plan(ctx context.Context, src Source, fields FieldSet, limit int, progress func(Progress)) (*Plan, error) {
	plan, err := BuildUpTo(ctx, s.Tracks, src, fields, limit, progress)
	if plan != nil {
		plan.Refused = refusals(plan.Entries, s.MusicDir)
	}
	return plan, err
}

// ErrNoToken means a lookup was asked for without a Discogs token.
var ErrNoToken = errors.New("no Discogs token")

// LookupOptions says what Lookup works on.
type LookupOptions struct {
	XMLPath, MusicDir string
	Folder            string // only tracks under it; "" is the whole music folder
	Fields            FieldSet
	Limit             int // stop once this many tracks have an update proposed; 0 is no limit
	Token             string
}

// LookupResult is what Lookup found.
type LookupResult struct {
	// Plan is nil only when the source rejected the token.
	Plan     *Plan
	Selected int    // tracks picked for a lookup
	MusicDir string // the music folder as a whole path
	// NoneUnderMusic says the library has tracks and none is under MusicDir;
	// MusicResolved is then where MusicDir really is when it is a link.
	NoneUnderMusic bool
	MusicResolved  string
	// CacheErr is why the lookups could not be saved, when they could not.
	CacheErr error
}

// Lookup does what `dj enrich --dry-run` does, without printing: it reads the
// export, picks the tracks, looks them up at Discogs through the cache beside
// the export, and plans what would change. It writes no tag; it does write
// the cache.
//
// A run that stops early (ctx cancelled, ErrThrottled, ErrTooManyFailures,
// ErrCacheWrite) returns what it has together with that error. A rejected
// token returns a result with no plan and ErrUnauthorized. The token is not
// put in any error.
func Lookup(ctx context.Context, opts LookupOptions, progress func(Progress)) (*LookupResult, error) {
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		return nil, ErrNoToken
	}
	sel, err := SelectFrom(opts.XMLPath, opts.MusicDir, opts.Folder, opts.Fields)
	if err != nil {
		return nil, err
	}
	cache, err := LoadCache(cachePath("", opts.XMLPath))
	if err != nil {
		return nil, err
	}
	if err := cache.CheckWritable(); err != nil {
		return nil, err
	}
	return lookupWith(ctx, sel, opts, realSources(token, cache, false), cache, progress)
}

// lookupWith is Lookup after the export is read and the source made: tests
// give it a fake source. A nil cache is not saved.
func lookupWith(ctx context.Context, sel *Selection, opts LookupOptions, src Source, cache *Cache, progress func(Progress)) (*LookupResult, error) {
	res := &LookupResult{Selected: len(sel.Tracks), MusicDir: sel.MusicDir, NoneUnderMusic: sel.NoneUnderMusic()}
	if res.NoneUnderMusic {
		res.MusicResolved = musicResolved(sel.MusicDir)
	}
	var err error
	res.Plan, err = sel.Plan(ctx, src, opts.Fields, opts.Limit, progress)
	if cache != nil {
		res.CacheErr = cache.Save()
	}
	return res, err
}

// Printable is s made fit to show: control characters become spaces, and
// invisible and direction-changing characters become a visible mark. It is
// what the command applies to everything it prints that comes from a tag, a
// source or a file name.
func Printable(s string) string { return cell(s) }
