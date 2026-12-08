package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// cacheVersion is the format of the cache file: its shape and the layout of
// its keys. Raising it discards every entry of every source, so raise it only
// when the file itself changes. A change to how one source asks or reads its
// answers belongs in that source's own version (see Versioned), which orphans
// only that source's entries.
const cacheVersion = 2

// Versioned is implemented by a source whose cached answers depend on how it
// builds its query and parses the response. CacheVersion is part of the cache
// key, so raising it makes that source's older entries unreachable (they are
// looked up again) and leaves every other source's entries in use.
type Versioned interface {
	CacheVersion() int
}

// defaultSourceVersion is the cache version of a source that declares none.
const defaultSourceVersion = 1

// sourceVersion is s's cache version.
func sourceVersion(s Source) int {
	if v, ok := s.(Versioned); ok {
		return v.CacheVersion()
	}
	return defaultSourceVersion
}

// ErrCacheWrite means the cache file could not be written. It wraps the
// underlying error. The lookup that triggered the save did succeed, but a run
// that cannot save is paying for lookups it will have to repeat.
var ErrCacheWrite = errors.New("cannot write the lookup cache")

// Cache keeps lookup results on disk so a rerun makes no API calls.
type Cache struct {
	path    string
	dirty   int
	Version int                    `json:"version"`
	Entries map[string][]Candidate `json:"entries"`
}

// LoadCache reads the cache at path. A missing file is an empty cache, and so
// is one written in another format version (or before versions existed): its
// entries are dropped and looked up again.
func LoadCache(path string) (*Cache, error) {
	c := &Cache{path: path}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("read cache %s: %w", path, err)
		}
	}
	if c.Version != cacheVersion {
		c.Entries = nil
	}
	c.Version = cacheVersion
	if c.Entries == nil {
		c.Entries = map[string][]Candidate{}
	}
	return c, nil
}

// CheckWritable reports, as ErrCacheWrite naming the cache file, whether a
// later Save could not succeed. Save writes a new file in the cache's folder
// and renames it into place, so this creates and removes a file of its own
// there; the cache file itself is not opened, let alone truncated.
func (c *Cache) CheckWritable() error {
	probe, err := os.CreateTemp(filepath.Dir(c.path), filepath.Base(c.path)+".probe-*")
	if err != nil {
		// The probe's random name would only confuse; the cause is enough.
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return fmt.Errorf("%w at %s: %w", ErrCacheWrite, c.path, err)
	}
	probe.Close()
	if err := os.Remove(probe.Name()); err != nil {
		return fmt.Errorf("%w at %s: %w", ErrCacheWrite, c.path, err)
	}
	return nil
}

// Save writes the cache if anything changed since the last save. The write goes
// to a temporary file first, so an interrupted save cannot corrupt the cache.
func (c *Cache) Save() error {
	if c.dirty == 0 {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return err
	}
	c.dirty = 0
	return nil
}

// Cached wraps a Source with a Cache. Results, including "no match", are
// remembered; errors are not, so a rerun retries only the failures. A failed
// periodic save is returned as ErrCacheWrite.
type Cached struct {
	Inner     Source
	Cache     *Cache
	SaveEvery int // save after this many new results; 0 means only on Save
}

func (s *Cached) Name() string { return s.Inner.Name() }

// Pacing is the wrapped source's: only what the cache does not hold is asked
// for, and that is paced as the source paces it.
func (s *Cached) Pacing() []Pacing {
	if p, ok := s.Inner.(paced); ok {
		return p.Pacing()
	}
	return nil
}

func (s *Cached) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	key := cacheKey(s.Inner, q)
	if cands, ok := s.Cache.Entries[key]; ok {
		return cands, nil
	}
	cands, err := s.Inner.Lookup(ctx, q)
	if err != nil {
		return nil, err
	}
	s.Cache.Entries[key] = cands
	s.Cache.dirty++
	if s.SaveEvery > 0 && s.Cache.dirty >= s.SaveEvery {
		if err := s.Cache.Save(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrCacheWrite, err)
		}
	}
	return cands, nil
}

// cacheKey identifies a lookup: the source, its cache version, and the query.
// Unlike the matcher's tokens it keeps every word, brackets included: "Track
// (Original Mix)" and "Track (Foo Remix)" are different lookups, with different
// answers (the second is a remix, which the original does not answer; see
// Match.OtherVersion). A source may make several requests for one query (see
// artistVariants and titleVariants); the one answer it settles on is what is
// stored, under the query as tagged.
func cacheKey(s Source, q Query) string {
	return s.Name() + keyVersionMark + strconv.Itoa(sourceVersion(s)) +
		keySeparator + keyText(q.Artist) + keySeparator + keyText(q.Title)
}

const (
	// keySeparator joins the parts of a cache key.
	keySeparator = "|"
	// keyVersionMark sits between a source's name and its cache version.
	keyVersionMark = "@v"
)

// keyText folds diacritics and case, turns everything that is not a letter or
// digit into a space, and collapses whitespace. A name with no letters or
// digits ("!!!", "+/-") would fold to nothing and collide with every other such
// name, so it is kept as written: lower-cased, trimmed, and without the key
// separator.
func keyText(raw string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, foldDiacritics(raw))
	if s = strings.Join(strings.Fields(s), " "); s != "" {
		return s
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), keySeparator, "\u00a6")
}
