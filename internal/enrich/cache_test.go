package enrich

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
