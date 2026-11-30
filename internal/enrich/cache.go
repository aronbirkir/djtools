package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode"
)

// Cache keeps lookup results on disk so a rerun makes no API calls.
type Cache struct {
	path    string
	dirty   int
	Entries map[string][]Candidate `json:"entries"`
}

// LoadCache reads the cache at path. A missing file is an empty cache.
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
	if c.Entries == nil {
		c.Entries = map[string][]Candidate{}
	}
	return c, nil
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
// remembered; errors are not, so a rerun retries only the failures.
type Cached struct {
	Inner     Source
	Cache     *Cache
	SaveEvery int // save after this many new results; 0 means only on Save
}

func (s *Cached) Name() string { return s.Inner.Name() }

func (s *Cached) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	key := cacheKey(s.Inner.Name(), q)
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
			return nil, err
		}
	}
	return cands, nil
}

// cacheKey identifies a lookup. Unlike the matcher's tokens it keeps every
// word, brackets included, because the source is sent the full title: "Track
// (Original Mix)" and "Track (Foo Remix)" are different lookups.
func cacheKey(source string, q Query) string {
	return source + "|" + keyText(q.Artist) + "|" + keyText(q.Title)
}

// keyText folds diacritics and case, turns everything that is not a letter or
// digit into a space, and collapses whitespace.
func keyText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, foldDiacritics(s))
	return strings.Join(strings.Fields(s), " ")
}
