package enrich

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectFromReadsTheLibraryAndCountsIt(t *testing.T) {
	c, _ := newCollection(t)
	sel, err := SelectFrom(c.xml, c.music, "", AllFields())
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Tracks) != 2 || sel.InLibrary != 3 || sel.UnderMusic != 3 || sel.NoneUnderMusic() {
		t.Errorf("selection = %d tracks, %d in the library, %d under music, none under music: %v",
			len(sel.Tracks), sel.InLibrary, sel.UnderMusic, sel.NoneUnderMusic())
	}
	if sel.MusicDir != c.music {
		t.Errorf("MusicDir = %q, want %q", sel.MusicDir, c.music)
	}
}

func TestSelectFromSaysWhenNoTrackIsUnderTheMusicFolder(t *testing.T) {
	c, _ := newCollection(t)
	sel, err := SelectFrom(c.xml, t.TempDir(), "", AllFields())
	if err != nil {
		t.Fatal(err)
	}
	if !sel.NoneUnderMusic() || len(sel.Tracks) != 0 {
		t.Errorf("another folder: none under music %v, %d tracks", sel.NoneUnderMusic(), len(sel.Tracks))
	}
}

func TestSelectFromFailsOnAMissingExport(t *testing.T) {
	if _, err := SelectFrom(filepath.Join(t.TempDir(), "none.xml"), t.TempDir(), "", AllFields()); err == nil {
		t.Error("a missing export gave no error")
	}
}

func TestSelectionPlanListsTheFilesTheWriteStepRefuses(t *testing.T) {
	c, src := newCollection(t)
	if err := os.Chmod(c.strong, 0o444); err != nil {
		t.Fatal(err)
	}
	sel, err := SelectFrom(c.xml, c.music, "", AllFields())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := sel.Plan(context.Background(), src, AllFields(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(plan.Entries))
	}
	if len(plan.Refused) != 1 || plan.Refused[0].Path != c.strong || !strings.HasPrefix(plan.Refused[0].Reason, ReasonReadOnly) {
		t.Errorf("refused = %+v, want the read-only file with %q", plan.Refused, ReasonReadOnly)
	}
}

func TestLookupWithGivesThePlanAndTheCounts(t *testing.T) {
	c, src := newCollection(t)
	sel, err := SelectFrom(c.xml, c.music, "", AllFields())
	if err != nil {
		t.Fatal(err)
	}
	var seen int
	res, err := lookupWith(context.Background(), sel, LookupOptions{Fields: AllFields()}, src, nil, func(Progress) { seen++ })
	if err != nil {
		t.Fatal(err)
	}
	if res.Selected != 2 || res.Plan == nil || len(res.Plan.Entries) != 2 || res.MusicDir != c.music || res.NoneUnderMusic {
		t.Errorf("result = %+v", res)
	}
	if seen != 2 {
		t.Errorf("progress was called %d times, want 2", seen)
	}
}

func TestLookupWithPassesOnARejectedToken(t *testing.T) {
	c, _ := newCollection(t)
	sel, err := SelectFrom(c.xml, c.music, "", AllFields())
	if err != nil {
		t.Fatal(err)
	}
	res, err := lookupWith(context.Background(), sel, LookupOptions{Fields: AllFields()}, &fakeSource{err: ErrUnauthorized}, nil, nil)
	if !errors.Is(err, ErrUnauthorized) || res == nil || res.Plan != nil {
		t.Errorf("a rejected token gave %+v, %v", res, err)
	}
}

func TestAStoppedLookupStillSavesItsCache(t *testing.T) {
	c, src := newCollection(t)
	sel, err := SelectFrom(c.xml, c.music, "", AllFields())
	if err != nil {
		t.Fatal(err)
	}
	path := cachePath("", c.xml)
	cache, err := LoadCache(path)
	if err != nil {
		t.Fatal(err)
	}
	// Stopped during the first lookup, which is answered and so cached; the
	// second track is never asked for.
	ctx, cancel := context.WithCancel(context.Background())
	src.before = func(Query) { cancel() }
	cached := &Cached{Inner: src, Cache: cache, SaveEvery: saveEvery}
	res, err := lookupWith(ctx, sel, LookupOptions{Fields: AllFields()}, cached, cache, nil)
	if !errors.Is(err, context.Canceled) || res == nil || res.Plan == nil || res.CacheErr != nil {
		t.Fatalf("a stopped lookup gave %+v, %v", res, err)
	}
	if src.calls != 1 {
		t.Fatalf("%d lookups before the stop, want 1", src.calls)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the cache was not saved: %v", err)
	}
}

func TestLookupNeedsATokenAndAnExport(t *testing.T) {
	c, _ := newCollection(t)
	if _, err := Lookup(context.Background(), LookupOptions{XMLPath: c.xml, MusicDir: c.music, Fields: AllFields(), Token: "  "}, nil); !errors.Is(err, ErrNoToken) {
		t.Errorf("no token: %v, want %v", err, ErrNoToken)
	}
	missing := filepath.Join(t.TempDir(), "none.xml")
	if _, err := Lookup(context.Background(), LookupOptions{XMLPath: missing, MusicDir: c.music, Fields: AllFields(), Token: testToken}, nil); err == nil {
		t.Error("a missing export gave no error")
	}
	if _, err := os.Stat(cachePath("", missing)); !os.IsNotExist(err) {
		t.Errorf("a cache file was made beside a missing export: %v", err)
	}
}

func TestPrintableCleansWhatIsShown(t *testing.T) {
	in := "a\x1bb"
	if got := Printable(in); got != cell(in) || got == in {
		t.Errorf("Printable(%q) = %q", in, got)
	}
}
