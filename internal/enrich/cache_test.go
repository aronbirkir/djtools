package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCachedServesRepeatsFromCache(t *testing.T) {
	q := Query{Artist: "Test Artist", Title: "Test Track"}
	want := []Candidate{{Artist: "Test Artist", Styles: []string{"Techno"}, Year: 2001}}
	inner := &fakeSource{results: map[Query][]Candidate{q: want}}
	c := &Cached{Inner: inner, Cache: mustLoad(t, filepath.Join(t.TempDir(), "c.json"))}

	for i := 0; i < 2; i++ {
		got, err := c.Lookup(context.Background(), q)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("lookup %d = %v, %v", i, got, err)
		}
	}
	if inner.calls != 1 {
		t.Errorf("inner called %d times, want 1", inner.calls)
	}
}

func TestCachedKeyIgnoresCaseAndPunctuation(t *testing.T) {
	inner := &fakeSource{}
	c := &Cached{Inner: inner, Cache: mustLoad(t, filepath.Join(t.TempDir(), "c.json"))}
	c.Lookup(context.Background(), Query{Artist: "Test Artist", Title: "Test Track"})
	c.Lookup(context.Background(), Query{Artist: "TEST ARTIST!", Title: "test-track"})
	if inner.calls != 1 {
		t.Errorf("inner called %d times, want 1", inner.calls)
	}
}

func TestCachedRemembersNoMatch(t *testing.T) {
	inner := &fakeSource{}
	c := &Cached{Inner: inner, Cache: mustLoad(t, filepath.Join(t.TempDir(), "c.json"))}
	q := Query{Artist: "A", Title: "T"}
	c.Lookup(context.Background(), q)
	c.Lookup(context.Background(), q)
	if inner.calls != 1 {
		t.Errorf("a no-match result must be cached; inner called %d times", inner.calls)
	}
}

func TestCachedDoesNotCacheErrors(t *testing.T) {
	boom := errors.New("boom")
	inner := &fakeSource{err: boom}
	c := &Cached{Inner: inner, Cache: mustLoad(t, filepath.Join(t.TempDir(), "c.json"))}
	q := Query{Artist: "A", Title: "T"}
	if _, err := c.Lookup(context.Background(), q); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	inner.err = nil
	c.Lookup(context.Background(), q)
	if inner.calls != 2 {
		t.Errorf("a failed lookup must be retried; inner called %d times", inner.calls)
	}
}

func TestCacheSurvivesSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	q := Query{Artist: "Test Artist", Title: "Test Track"}
	want := []Candidate{{Artist: "Test Artist", Label: "Test Label", Year: 1999}}
	cache := mustLoad(t, path)
	c := &Cached{Inner: &fakeSource{results: map[Query][]Candidate{q: want}}, Cache: cache}
	c.Lookup(context.Background(), q)
	c.Lookup(context.Background(), Query{Artist: "B", Title: "U"}) // a no-match entry
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}

	again := &fakeSource{}
	c2 := &Cached{Inner: again, Cache: mustLoad(t, path)}
	got, _ := c2.Lookup(context.Background(), q)
	c2.Lookup(context.Background(), Query{Artist: "B", Title: "U"})
	if !reflect.DeepEqual(got, want) || again.calls != 0 {
		t.Errorf("after reload: got %v, inner calls %d", got, again.calls)
	}
}

func TestCachedSavesPeriodically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	c := &Cached{Inner: &fakeSource{}, Cache: mustLoad(t, path), SaveEvery: 2}
	c.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if _, err := os.Stat(path); err == nil {
		t.Fatal("saved before SaveEvery lookups")
	}
	c.Lookup(context.Background(), Query{Artist: "B", Title: "U"})
	if _, err := os.Stat(path); err != nil {
		t.Errorf("not saved after SaveEvery lookups: %v", err)
	}

	// The count starts again after a save: the next save is SaveEvery later.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c.Lookup(context.Background(), Query{Artist: "C", Title: "V"})
	if _, err := os.Stat(path); err == nil {
		t.Fatal("saved again one lookup after a save")
	}
	c.Lookup(context.Background(), Query{Artist: "D", Title: "W"})
	if _, err := os.Stat(path); err != nil {
		t.Errorf("not saved SaveEvery lookups after the last save: %v", err)
	}
}

func TestSourcesSharingACacheKeepSeparateEntries(t *testing.T) {
	cache := mustLoad(t, filepath.Join(t.TempDir(), "c.json"))
	q := Query{Artist: "Test Artist", Title: "Test Track"}
	one := &fakeSource{name: "one", results: map[Query][]Candidate{q: {{Artist: "From One"}}}}
	two := &fakeSource{name: "two", results: map[Query][]Candidate{q: {{Artist: "From Two"}}}}
	for _, inner := range []*fakeSource{one, two, one, two} {
		got, err := (&Cached{Inner: inner, Cache: cache}).Lookup(context.Background(), q)
		if err != nil || !reflect.DeepEqual(got, inner.results[q]) {
			t.Errorf("source %s: got %v, %v", inner.Name(), got, err)
		}
	}
	if one.calls != 1 || two.calls != 1 {
		t.Errorf("each source should be asked once; got %d and %d", one.calls, two.calls)
	}
}

func TestLoadCacheDiscardsOtherVersions(t *testing.T) {
	q := Query{Artist: "Test Artist", Title: "Test Track"}
	entries, err := json.Marshal(map[string][]Candidate{cacheKey(&fakeSource{}, q): {{Artist: "Stale"}}})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a newer version":  fmt.Sprintf(`{"version":%d,"entries":%s}`, cacheVersion+1, entries),
		"no version field": fmt.Sprintf(`{"entries":%s}`, entries),
	}
	for name, content := range files {
		path := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		cache, err := LoadCache(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		inner := &fakeSource{}
		c := &Cached{Inner: inner, Cache: cache}
		if got, _ := c.Lookup(context.Background(), q); len(got) != 0 || inner.calls != 1 {
			t.Errorf("%s: stale entries were served: got %v, inner calls %d", name, got, inner.calls)
		}
		// What it saves is readable by this version.
		if err := cache.Save(); err != nil {
			t.Fatal(err)
		}
		again := &fakeSource{}
		(&Cached{Inner: again, Cache: mustLoad(t, path)}).Lookup(context.Background(), q)
		if again.calls != 0 {
			t.Errorf("%s: the rewritten cache was discarded on the next load", name)
		}
	}
}

func TestCachedReportsAFailedSaveAsErrCacheWrite(t *testing.T) {
	// The folder does not exist, so the save cannot succeed.
	path := filepath.Join(t.TempDir(), "missing", "c.json")
	c := &Cached{Inner: &fakeSource{}, Cache: mustLoad(t, path), SaveEvery: 1}
	_, err := c.Lookup(context.Background(), Query{Artist: "A", Title: "T"})
	if !errors.Is(err, ErrCacheWrite) {
		t.Errorf("err = %v, want ErrCacheWrite", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want it to wrap the underlying error", err)
	}
}

func TestCachedKeyKeepsNamesWithoutLettersApart(t *testing.T) {
	got := lookupCount(t,
		Query{Artist: "!!!", Title: "T"},
		Query{Artist: "+/-", Title: "T"},
		Query{Artist: " !!! ", Title: "t"})
	if got != 2 {
		t.Errorf("!!! and +/- must not share a cache entry (and padding must not split one); inner called %d times, want 2", got)
	}
	// A name made of the key separator must not pass for another field.
	got = lookupCount(t,
		Query{Artist: "|", Title: ""},
		Query{Artist: "", Title: "|"})
	if got != 2 {
		t.Errorf("a separator in a name forged another key; inner called %d times, want 2", got)
	}
}

func TestLoadCacheRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte("not json"), 0o644)
	if _, err := LoadCache(path); err == nil {
		t.Error("want an error for a corrupt cache file")
	}
}

func mustLoad(t *testing.T, path string) *Cache {
	t.Helper()
	c, err := LoadCache(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func lookupCount(t *testing.T, qs ...Query) int {
	t.Helper()
	inner := &fakeSource{}
	c := &Cached{Inner: inner, Cache: mustLoad(t, filepath.Join(t.TempDir(), "c.json"))}
	for _, q := range qs {
		if _, err := c.Lookup(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	return inner.calls
}

func TestCachedKeyKeepsBracketedWords(t *testing.T) {
	got := lookupCount(t,
		Query{Artist: "Test Artist", Title: "Track (Original Mix)"},
		Query{Artist: "Test Artist", Title: "Track (Foo Remix)"})
	if got != 2 {
		t.Errorf("different remixes share a cache entry; inner called %d times, want 2", got)
	}
}

func TestCachedKeyKeepsBracketOnlyTitles(t *testing.T) {
	got := lookupCount(t,
		Query{Artist: "Test Artist", Title: "(Intro)"},
		Query{Artist: "Test Artist", Title: "(Outro)"})
	if got != 2 {
		t.Errorf("bracket-only titles share a cache entry; inner called %d times, want 2", got)
	}
}

func TestCachedKeyFoldsDiacritics(t *testing.T) {
	got := lookupCount(t,
		Query{Artist: "Björk", Title: "T"},
		Query{Artist: "Bjork", Title: "T"})
	if got != 1 {
		t.Errorf("Björk and Bjork should share an entry; inner called %d times, want 1", got)
	}
}

// versionedSource is a fakeSource that declares a cache version of its own.
type versionedSource struct {
	*fakeSource
	version int
}

func (v *versionedSource) CacheVersion() int { return v.version }

// Changing how one source asks or parses must not throw away what the others
// answered: only that source's entries are looked up again.
func TestBumpingASourcesVersionOrphansOnlyThatSourcesEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	fromA, fromB := []Candidate{{Artist: "From A"}}, []Candidate{{Artist: "From B"}}
	a := &versionedSource{fakeSource: &fakeSource{name: "a", results: map[Query][]Candidate{testQuery: fromA}}, version: 7}
	b := &fakeSource{name: "b", results: map[Query][]Candidate{testQuery: fromB}}
	lookupBoth := func(when string) {
		t.Helper()
		cache := mustLoad(t, path)
		for _, tc := range []struct {
			src  Source
			want []Candidate
		}{{a, fromA}, {b, fromB}} {
			got, err := (&Cached{Inner: tc.src, Cache: cache}).Lookup(context.Background(), testQuery)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s, source %s: got %v, %v", when, tc.src.Name(), got, err)
			}
		}
		if err := cache.Save(); err != nil {
			t.Fatal(err)
		}
	}
	lookupBoth("first run")
	lookupBoth("same versions")
	if a.calls != 1 || b.calls != 1 {
		t.Fatalf("asked %d and %d times; want once each, the rerun being served from the cache", a.calls, b.calls)
	}
	a.version++
	lookupBoth("a's version raised")
	if a.calls != 2 {
		t.Errorf("source a was asked %d times; want 2: its entries from the older version must not be served", a.calls)
	}
	if b.calls != 1 {
		t.Errorf("source b was asked %d times; want 1: its entries must outlive a's version change", b.calls)
	}
}

// Each real source declares its own version, and it is what the key carries.
func TestTheRealSourcesAreCachedUnderTheirOwnVersions(t *testing.T) {
	for _, tc := range []struct {
		src     Source
		version int
	}{
		{NewDiscogs(testToken, ""), discogsCacheVersion},
		{NewMusicBrainz(""), mbCacheVersion},
	} {
		if got := sourceVersion(tc.src); got != tc.version {
			t.Errorf("%s: cache version %d, want %d", tc.src.Name(), got, tc.version)
		}
		same := &versionedSource{fakeSource: &fakeSource{name: tc.src.Name()}, version: tc.version}
		if got, want := cacheKey(tc.src, testQuery), cacheKey(same, testQuery); got != want {
			t.Errorf("%s: key %q, want %q", tc.src.Name(), got, want)
		}
		same.version++
		if key := cacheKey(tc.src, testQuery); key == cacheKey(same, testQuery) {
			t.Errorf("%s: key %q is the same after a version change", tc.src.Name(), key)
		}
		if strings.Contains(cacheKey(tc.src, testQuery), testToken) {
			t.Errorf("%s: the key carries the token", tc.src.Name())
		}
	}
	// A source that declares no version has the default one.
	plain := &fakeSource{}
	if got := sourceVersion(plain); got != defaultSourceVersion {
		t.Errorf("unversioned source: version %d, want %d", got, defaultSourceVersion)
	}
	declared := &versionedSource{fakeSource: plain, version: defaultSourceVersion}
	if cacheKey(plain, testQuery) != cacheKey(declared, testQuery) {
		t.Error("declaring the default version changed the key")
	}
}
