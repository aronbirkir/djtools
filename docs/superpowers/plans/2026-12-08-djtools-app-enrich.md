# djtools app: Enrich screen — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add an Enrich screen to the djtools desktop app that looks tracks up, lists strong and medium matches with a tick and a style choice per track, and writes the ticked ones.

**Architecture:** The steps `dj enrich` runs before it prints (load the library, select, plan, check each file) move into exported functions in `internal/enrich` that the command and the app both call. The app gets a third screen built like MP3 Rename: a state file with no widgets, a view file with widgets and background work, a layout file. The Discogs token comes from `DISCOGS_TOKEN` or the macOS Keychain, reached through cgo and the Security framework.

**Tech Stack:** Go 1.27, Gio v0.10.2 (`gioui.org`), `internal/enrich`, cgo with the macOS Security framework (darwin only).

**Spec:** `docs/superpowers/specs/2026-12-08-djtools-app-enrich-design.md`

## Rules for every task

- Commit messages must not mention Claude, Claude Code or Happy: no `Co-Authored-By` trailer and no "Generated with" line.
- No local home-directory paths and no personal folder names in any committed file.
- Tests use the package's constants (`enrich.BandStrong`, `enrich.ReasonReadOnly`, `enrich.TokenEnv`), never a repeated literal.
- No test calls the real Discogs, reads the real Keychain or touches a real music file. Tests use `t.TempDir()`.
- The Discogs token is never logged, printed, put in an error or written to the config file.
- After each task: `gofmt -l .` prints nothing, `go vet ./...` is clean, `go test ./...` passes.
- Gio API names in this plan are from v0.10.2 as the existing screens use them. Where a call does not compile, check it with `go doc gioui.org/widget.<Name>` and keep the behaviour described.

## File structure

| File | Responsibility |
| --- | --- |
| `internal/enrich/lookup.go` (new) | `Selection`, `SelectFrom`, `Selection.Plan`, `LookupOptions`, `LookupResult`, `Lookup`, `Printable` |
| `internal/enrich/lookup_test.go` (new) | Tests for the above |
| `internal/enrich/plan.go` | `Entry.Styles`, `Entry.WithStyle` |
| `internal/enrich/command.go` | `lookupRun` uses `SelectFrom` and `Selection.Plan` |
| `cmd/djtools-app/enrich_state.go` (new) | The screen without widgets: phases, rows, ticks, styles, counts |
| `cmd/djtools-app/enrich_state_test.go` (new) | Tests of the state |
| `cmd/djtools-app/enrich_view.go` (new) | Widgets, events, background lookups and writes |
| `cmd/djtools-app/enrich_layout.go` (new) | Drawing |
| `cmd/djtools-app/token.go` (new) | `tokenStore` interface, `discogsToken` |
| `cmd/djtools-app/token_darwin.go` (new) | Keychain store |
| `cmd/djtools-app/token_other.go` (new) | No store |
| `cmd/djtools-app/token_test.go` (new) | Tests with an in-memory store |
| `cmd/djtools-app/config.go`, `main.go`, `prune_view.go` | Settings, sidebar entry, `paths()` |

---

### Task 1: Selection — the library steps the command and the app share

**Files:**
- Create: `internal/enrich/lookup.go`, `internal/enrich/lookup_test.go`
- Modify: `internal/enrich/command.go` (`lookupRun`, `noteNoneUnderMusic`)

- [ ] **Step 1: Write the failing tests**

Create `internal/enrich/lookup_test.go`. `newCollection`, `collection` and `fakeSource` are in `command_test.go` and `helpers_test.go` of the same package: three tracks, of which two need work.

```go
package enrich

import (
	"context"
	"os"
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
	if _, err := SelectFrom(t.TempDir()+"/none.xml", t.TempDir(), "", AllFields()); err == nil {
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
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/enrich/ -run 'TestSelectFrom|TestSelectionPlan'`
Expected: build failure, `undefined: SelectFrom`.

- [ ] **Step 3: Write `internal/enrich/lookup.go`**

```go
package enrich

import (
	"context"
	"os"
	"path/filepath"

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
```

- [ ] **Step 4: Run the new tests**

Run: `go test ./internal/enrich/ -run 'TestSelectFrom|TestSelectionPlan'`
Expected: PASS.

- [ ] **Step 5: Make `lookupRun` use them**

In `internal/enrich/command.go`, split `noteNoneUnderMusic` so the message can be printed from counts. Replace the function body, keeping its comment, with:

```go
func noteNoneUnderMusic(stderr io.Writer, coll *rekordbox.Collection, musicDir string) {
	if len(coll.Tracks) == 0 || len(libraryTracks(coll, musicDir, rekordbox.CurrentHost())) > 0 {
		return
	}
	noteNoneUnder(stderr, len(coll.Tracks), musicDir)
}

// noteNoneUnder prints that none of the library's inLibrary tracks is under
// musicDir, and where musicDir really is when it is a link.
func noteNoneUnder(stderr io.Writer, inLibrary int, musicDir string) {
	hint := ""
	if resolved := musicResolved(musicDir); resolved != "" {
		hint = fmt.Sprintf(msgMusicResolves, cell(resolved))
	}
	fmt.Fprintf(stderr, errPrefix+msgNoneUnderMusic+"%s\n", inLibrary, cell(musicDir), hint)
}

// musicResolved is where musicDir really is when it is reached through a
// link, and "" when it is where it says or cannot be resolved.
func musicResolved(musicDir string) string {
	if resolved, err := filepath.EvalSymlinks(musicDir); err == nil && resolved != musicDir {
		return resolved
	}
	return ""
}
```

Run `grep -n 'noteNoneUnderMusic' internal/enrich/*.go`. If `lookupRun` is its only caller, delete `noteNoneUnderMusic` after the next edit; if `reviewRun` calls it too, keep it.

In `lookupRun`, replace everything from `coll, musicDir, err := library(cfg)` down to and including the line `tracks := Select(coll, musicDir, rekordbox.CurrentHost(), folder, cfg.fields)` with:

```go
	sel, err := SelectFrom(cfg.xmlPath, cfg.musicDir, cfg.folder, cfg.fields)
	if err != nil {
		return fail(err)
	}
	musicDir, tracks := sel.MusicDir, sel.Tracks
	if sel.NoneUnderMusic() {
		noteNoneUnder(stderr, sel.InLibrary, musicDir)
	}
```

and replace

```go
	plan, err := BuildUpTo(ctx, tracks, src, cfg.fields, cfg.limit, printer.track)
	printer.finish()
	if plan != nil {
		plan.Refused = refusals(plan.Entries, musicDir)
	}
```

with

```go
	plan, err := sel.Plan(ctx, src, cfg.fields, cfg.limit, printer.track)
	printer.finish()
```

- [ ] **Step 6: Run everything**

Run: `gofmt -l . ; go vet ./... && go test ./...`
Expected: no output from gofmt, vet clean, every package `ok`. The existing command tests pass without being edited. If one fails, the refactor changed behaviour: fix the code, not the test.

- [ ] **Step 7: Commit**

```bash
git add internal/enrich/lookup.go internal/enrich/lookup_test.go internal/enrich/command.go
git commit -m "Share the library and planning steps of dj enrich as SelectFrom and Selection.Plan"
```

---

### Task 2: Lookup — one call for the app, and Printable

**Files:**
- Modify: `internal/enrich/lookup.go`, `internal/enrich/lookup_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/enrich/lookup_test.go` (add `"errors"` and `"path/filepath"` to its imports):

```go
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

func TestLookupNeedsATokenAndAnExport(t *testing.T) {
	c, _ := newCollection(t)
	if _, err := Lookup(context.Background(), LookupOptions{XMLPath: c.xml, MusicDir: c.music, Fields: AllFields(), Token: "  "}, nil); !errors.Is(err, ErrNoToken) {
		t.Errorf("no token: %v, want %v", err, ErrNoToken)
	}
	dir := t.TempDir()
	missing := filepath.Join(dir, "none.xml")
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
```

`testToken` is an existing test constant (see `discogs_test.go`). The second `Lookup` call fails at the missing export, before any request is made.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/enrich/ -run 'TestLookup|TestPrintable'`
Expected: build failure, `undefined: lookupWith`.

- [ ] **Step 3: Add to `internal/enrich/lookup.go`**

Add `"errors"` and `"strings"` to the imports.

```go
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
```

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/enrich/`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add internal/enrich/lookup.go internal/enrich/lookup_test.go
git commit -m "Add enrich.Lookup, the lookup run without output, for the app"
```

---

### Task 3: Style choice

**Files:**
- Modify: `internal/enrich/plan.go`, `internal/enrich/plan_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/enrich/plan_test.go`:

```go
func TestStylesListsTheProposedStyleFirst(t *testing.T) {
	e := Entry{New: Fields{Genre: "House"}, OtherStyles: []string{"Deep House", "Tech House"}}
	if got, want := e.Styles(), []string{"House", "Deep House", "Tech House"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Styles() = %v, want %v", got, want)
	}
	if got := (Entry{New: Fields{Label: "L"}}).Styles(); got != nil {
		t.Errorf("an entry with no genre has styles %v", got)
	}
}

func TestWithStyleTakesOnlyAnOfferedStyle(t *testing.T) {
	e := Entry{New: Fields{Genre: "House", Year: "2015"}, OtherStyles: []string{"Deep House", "Tech House"}}
	got, ok := e.WithStyle("Deep House")
	if !ok || got.New.Genre != "Deep House" || got.New.Year != e.New.Year {
		t.Fatalf("WithStyle = %+v, %v", got.New, ok)
	}
	// The offer stays whole, turned so the one chosen is first.
	if want := []string{"Deep House", "Tech House", "House"}; !reflect.DeepEqual(got.Styles(), want) {
		t.Errorf("after the choice Styles() = %v, want %v", got.Styles(), want)
	}
	if e.New.Genre != "House" || len(e.OtherStyles) != 2 || e.OtherStyles[0] != "Deep House" {
		t.Errorf("WithStyle changed the entry it was called on: %+v %v", e.New, e.OtherStyles)
	}
	if _, ok := e.WithStyle("Polka"); ok {
		t.Error("a style that was not offered was taken")
	}
	if same, ok := e.WithStyle("House"); !ok || !reflect.DeepEqual(same.Styles(), e.Styles()) {
		t.Errorf("choosing the proposed style changed the offer: %v", same.Styles())
	}
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/enrich/ -run 'TestStyles|TestWithStyle'`
Expected: build failure, `e.Styles undefined`.

- [ ] **Step 3: Add to `internal/enrich/plan.go`, after the `Entry` type**

```go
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
```

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/enrich/`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add internal/enrich/plan.go internal/enrich/plan_test.go
git commit -m "Let an entry take another of the styles its release offered"
```

---

### Task 4: The screen's state

**Files:**
- Create: `cmd/djtools-app/enrich_state.go`, `cmd/djtools-app/enrich_state_test.go`

- [ ] **Step 1: Write the failing tests**

Create `cmd/djtools-app/enrich_state_test.go`:

```go
package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aronbirkir/djtools/internal/enrich"
)

const (
	pathStrong  = "/m/strong.mp3"
	pathMedium  = "/m/medium.mp3"
	pathRefused = "/m/refused.mp3"
)

func lookedResult() *enrich.LookupResult {
	return &enrich.LookupResult{
		Selected: 5,
		Plan: &enrich.Plan{
			Entries: []enrich.Entry{
				{Path: pathStrong, Band: enrich.BandStrong, New: enrich.Fields{Genre: "House"}, OtherStyles: []string{"Deep House"}},
				{Path: pathMedium, Band: enrich.BandMedium, New: enrich.Fields{Genre: "Techno"}},
				{Path: pathRefused, Band: enrich.BandStrong, New: enrich.Fields{Genre: "Electro"}},
			},
			Refused:   []enrich.Skip{{Path: pathRefused, Reason: enrich.ReasonReadOnly}},
			Skipped:   []enrich.Skip{{Name: "s.mp3", Reason: enrich.ReasonNoResults}},
			Unchanged: 1,
		},
	}
}

func looked(t *testing.T) *enrichState {
	t.Helper()
	s := &enrichState{}
	if !s.startLookup() {
		t.Fatal("a fresh screen cannot start a lookup")
	}
	s.lookupDone(lookedResult(), nil)
	if s.phase != enrichLooked {
		t.Fatalf("phase = %v after a lookup", s.phase)
	}
	return s
}

func TestStrongRowsStartTickedMediumAndRefusedDoNot(t *testing.T) {
	s := looked(t)
	if !s.rows[0].ticked || s.rows[1].ticked || s.rows[2].ticked {
		t.Errorf("ticks = %v %v %v, want strong only", s.rows[0].ticked, s.rows[1].ticked, s.rows[2].ticked)
	}
	if s.rows[2].blocked != enrich.ReasonReadOnly {
		t.Errorf("the refused row's reason = %q", s.rows[2].blocked)
	}
	strong, medium, blocked := s.counts()
	if strong != 2 || medium != 1 || blocked != 1 {
		t.Errorf("counts = %d strong, %d medium, %d blocked", strong, medium, blocked)
	}
}

func TestTickingARowAndABlockedRow(t *testing.T) {
	s := looked(t)
	s.setTicked(1, true)
	s.setTicked(2, true)
	if !s.rows[1].ticked || s.rows[2].ticked {
		t.Errorf("after ticking: medium %v, blocked %v", s.rows[1].ticked, s.rows[2].ticked)
	}
	entries := s.ticked()
	if len(entries) != 2 || entries[0].Path != pathStrong || entries[1].Path != pathMedium || s.mediumTicked() != 1 {
		t.Errorf("ticked = %+v, medium among them %d", entries, s.mediumTicked())
	}
	s.setTicked(0, false)
	s.setTicked(1, false)
	if s.canWrite() {
		t.Error("nothing is ticked and the screen would write")
	}
}

func TestNextStyleGoesRoundTheOffer(t *testing.T) {
	s := looked(t)
	first := s.rows[0].entry.New.Genre
	s.nextStyle(0)
	second := s.rows[0].entry.New.Genre
	if second == first || second != lookedResult().Plan.Entries[0].OtherStyles[0] {
		t.Errorf("after one click the genre is %q", second)
	}
	s.nextStyle(0)
	if got := s.rows[0].entry.New.Genre; got != first {
		t.Errorf("after two clicks the genre is %q, want %q again", got, first)
	}
	only := s.rows[1].entry.New.Genre
	s.nextStyle(1)
	if s.rows[1].entry.New.Genre != only {
		t.Error("a row with one style changed")
	}
}

func TestWriteGoesThroughAConfirmation(t *testing.T) {
	s := looked(t)
	if _, ok := s.startWrite(); ok {
		t.Fatal("a write started without a confirmation")
	}
	s.askConfirm()
	if s.phase != enrichConfirming {
		t.Fatalf("phase = %v after asking", s.phase)
	}
	s.cancelConfirm()
	if s.phase != enrichLooked {
		t.Fatalf("phase = %v after cancelling", s.phase)
	}
	s.askConfirm()
	entries, ok := s.startWrite()
	if !ok || len(entries) != 1 || entries[0].Path != pathStrong || !s.busy() {
		t.Fatalf("startWrite = %+v, %v, busy %v", entries, ok, s.busy())
	}
}

func TestWrittenRowsLeaveAndFailedRowsStayBlocked(t *testing.T) {
	s := looked(t)
	s.setTicked(1, true)
	s.askConfirm()
	if _, ok := s.startWrite(); !ok {
		t.Fatal("no write")
	}
	res := &enrich.ApplyResult{Written: 1, Failures: []enrich.Skip{{Path: pathMedium, Reason: enrich.ReasonChanged}}}
	s.writeDone(res, map[string]bool{pathStrong: true}, false)
	if s.phase != enrichLooked || s.lastWrite != res {
		t.Fatalf("phase = %v, lastWrite = %v", s.phase, s.lastWrite)
	}
	if len(s.rows) != 2 || s.rows[0].entry.Path != pathMedium {
		t.Fatalf("rows after the write = %+v", s.rows)
	}
	if s.rows[0].ticked || s.rows[0].blocked != enrich.ReasonChanged {
		t.Errorf("the failed row = %+v", s.rows[0])
	}
}

func TestARejectedTokenIsAnErrorThatSaysSo(t *testing.T) {
	s := &enrichState{}
	s.startLookup()
	s.lookupDone(&enrich.LookupResult{}, enrich.ErrUnauthorized)
	if s.phase != enrichError || !s.tokenRejected {
		t.Errorf("phase = %v, tokenRejected = %v", s.phase, s.tokenRejected)
	}
}

func TestAStoppedLookupShowsWhatItFoundAndWhy(t *testing.T) {
	for _, stop := range []error{context.Canceled, enrich.ErrThrottled, enrich.ErrTooManyFailures} {
		s := &enrichState{}
		s.startLookup()
		s.lookupDone(lookedResult(), stop)
		if s.phase != enrichLooked || len(s.rows) != 3 || s.note == "" {
			t.Errorf("%v: phase %v, %d rows, note %q", stop, s.phase, len(s.rows), s.note)
		}
	}
	s := &enrichState{}
	s.startLookup()
	res := lookedResult()
	res.CacheErr = errors.New("disk full")
	res.NoneUnderMusic, res.MusicDir = true, "/m"
	s.lookupDone(res, nil)
	if !strings.Contains(s.note, res.CacheErr.Error()) || !strings.Contains(s.note, res.MusicDir) {
		t.Errorf("note = %q, want the cache error and the music folder", s.note)
	}
}

func TestChangingAnInputDiscardsTheList(t *testing.T) {
	s := looked(t)
	s.inputsChanged()
	if s.phase != enrichIdle || s.rows != nil || s.plan != nil {
		t.Errorf("after a change: phase %v, %d rows, plan %v", s.phase, len(s.rows), s.plan)
	}
	s.startLookup()
	s.inputsChanged()
	if s.phase != enrichLooking {
		t.Error("a change while looking up ended the lookup phase")
	}
}

func TestCanLookupNeedsATokenAndAField(t *testing.T) {
	s := &enrichState{}
	if s.canLookup(false, true) || s.canLookup(true, false) || !s.canLookup(true, true) {
		t.Error("canLookup does not need both a token and a field")
	}
}

func TestEnrichLimit(t *testing.T) {
	for text, want := range map[string]int{"": 0, " 50 ": 50, "0": 0} {
		if got, err := enrichLimit(text); err != nil || got != want {
			t.Errorf("enrichLimit(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"-1", "many", "1.5"} {
		if _, err := enrichLimit(text); err == nil {
			t.Errorf("enrichLimit(%q) gave no error", text)
		}
	}
}

func TestChangeTextNamesEachNewValue(t *testing.T) {
	e := enrich.Entry{
		Old: enrich.Fields{Genre: "Dance"},
		New: enrich.Fields{Genre: "House", Label: "Defected", Year: "2015"},
	}
	genre, rest := changeText(e)
	if !strings.Contains(genre, e.Old.Genre) || !strings.Contains(genre, e.New.Genre) {
		t.Errorf("genre text = %q", genre)
	}
	if !strings.Contains(rest, e.New.Label) || !strings.Contains(rest, e.New.Year) {
		t.Errorf("rest = %q", rest)
	}
	if g, r := changeText(enrich.Entry{New: enrich.Fields{Year: "2015"}}); g != "" || !strings.Contains(r, "2015") {
		t.Errorf("a year alone gave %q, %q", g, r)
	}
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./cmd/djtools-app/`
Expected: build failure, `undefined: enrichState`.

- [ ] **Step 3: Write `cmd/djtools-app/enrich_state.go`**

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aronbirkir/djtools/internal/enrich"
)

type enrichPhase int

const (
	enrichIdle enrichPhase = iota
	enrichLooking
	enrichLooked
	enrichConfirming
	enrichWriting
	enrichError
)

// enrichRow is one proposed change on the screen.
type enrichRow struct {
	entry  enrich.Entry
	ticked bool
	// blocked is why this row cannot be written: the write step would refuse
	// its file, or a write of it failed. Such a row has no tick box.
	blocked string
}

// enrichState is the Enrich screen minus its widgets. What may be proposed
// and written is decided in internal/enrich; this decides only what the
// screen lets the user ask for.
type enrichState struct {
	phase enrichPhase
	rows  []enrichRow
	plan  *enrich.Plan
	// note says what the user should know about the last lookups besides the
	// list: why they stopped early, that the cache was not saved, that no
	// track is under the music folder.
	note          string
	err           error
	tokenRejected bool
	lastWrite     *enrich.ApplyResult
	writeStopped  bool
}

func (s *enrichState) busy() bool {
	return s.phase == enrichLooking || s.phase == enrichWriting
}

// inputsChanged discards the list: it was made for other inputs.
func (s *enrichState) inputsChanged() {
	if s.busy() {
		return
	}
	*s = enrichState{}
}

func (s *enrichState) fail(err error) {
	if s.busy() {
		return
	}
	*s = enrichState{phase: enrichError, err: err}
}

func (s *enrichState) canLookup(hasToken, anyField bool) bool {
	return !s.busy() && s.phase != enrichConfirming && hasToken && anyField
}

func (s *enrichState) startLookup() bool {
	if s.busy() || s.phase == enrichConfirming {
		return false
	}
	*s = enrichState{phase: enrichLooking}
	return true
}

// lookupDone takes what enrich.Lookup returned. A run that stopped early
// still has a plan, which is shown with the reason beside it.
func (s *enrichState) lookupDone(res *enrich.LookupResult, err error) {
	if res == nil || res.Plan == nil {
		if err == nil {
			err = errors.New("the lookups returned nothing")
		}
		*s = enrichState{phase: enrichError, err: err, tokenRejected: errors.Is(err, enrich.ErrUnauthorized)}
		return
	}
	refused := map[string]string{}
	for _, r := range res.Plan.Refused {
		refused[r.Path] = r.Reason
	}
	rows := make([]enrichRow, 0, len(res.Plan.Entries))
	for _, e := range res.Plan.Entries {
		reason := refused[e.Path]
		rows = append(rows, enrichRow{entry: e, blocked: reason, ticked: reason == "" && e.Band == enrich.BandStrong})
	}
	*s = enrichState{phase: enrichLooked, rows: rows, plan: res.Plan, note: lookupNote(res, err)}
}

// lookupNote puts into words what came with the plan.
func lookupNote(res *enrich.LookupResult, err error) string {
	var notes []string
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		notes = append(notes, "Stopped. The lookups so far are saved.")
	case errors.Is(err, enrich.ErrThrottled):
		notes = append(notes, "Discogs is rate-limiting. Try again later; the lookups so far are saved.")
	default:
		notes = append(notes, fmt.Sprintf("Stopped: %v.", err))
	}
	if res.CacheErr != nil {
		notes = append(notes, fmt.Sprintf("The lookups could not be saved: %v.", res.CacheErr))
	}
	if res.NoneUnderMusic {
		n := fmt.Sprintf("None of the library's tracks is under %s.", enrich.Printable(res.MusicDir))
		if res.MusicResolved != "" {
			n += fmt.Sprintf(" That folder is really %s.", enrich.Printable(res.MusicResolved))
		}
		notes = append(notes, n)
	}
	return strings.Join(notes, " ")
}

func (s *enrichState) setTicked(i int, on bool) {
	if s.phase != enrichLooked || i < 0 || i >= len(s.rows) || s.rows[i].blocked != "" {
		return
	}
	s.rows[i].ticked = on
}

// nextStyle moves row i to the next style its release offered, and round.
func (s *enrichState) nextStyle(i int) {
	if s.phase != enrichLooked || i < 0 || i >= len(s.rows) {
		return
	}
	e := s.rows[i].entry
	if len(e.OtherStyles) == 0 {
		return
	}
	if next, ok := e.WithStyle(e.OtherStyles[0]); ok {
		s.rows[i].entry = next
	}
}

// ticked is the entries to write, in the list's order.
func (s *enrichState) ticked() []enrich.Entry {
	var out []enrich.Entry
	for _, r := range s.rows {
		if r.ticked && r.blocked == "" {
			out = append(out, r.entry)
		}
	}
	return out
}

func (s *enrichState) mediumTicked() int {
	n := 0
	for _, e := range s.ticked() {
		if e.Band != enrich.BandStrong {
			n++
		}
	}
	return n
}

// counts is the rows by band, and how many of them cannot be written.
func (s *enrichState) counts() (strong, medium, blocked int) {
	for _, r := range s.rows {
		if r.entry.Band == enrich.BandStrong {
			strong++
		} else {
			medium++
		}
		if r.blocked != "" {
			blocked++
		}
	}
	return strong, medium, blocked
}

func (s *enrichState) canWrite() bool {
	return s.phase == enrichLooked && len(s.ticked()) > 0
}

func (s *enrichState) askConfirm() {
	if s.canWrite() {
		s.phase = enrichConfirming
	}
}

func (s *enrichState) cancelConfirm() {
	if s.phase == enrichConfirming {
		s.phase = enrichLooked
	}
}

func (s *enrichState) startWrite() ([]enrich.Entry, bool) {
	if s.phase != enrichConfirming {
		return nil, false
	}
	entries := s.ticked()
	if len(entries) == 0 {
		s.phase = enrichLooked
		return nil, false
	}
	s.phase = enrichWriting
	return entries, true
}

// writeDone records a write. written holds the paths that were written; they
// leave the list. A row whose write failed stays, with the reason, and can no
// longer be ticked. stopped says the run was stopped before its last file.
func (s *enrichState) writeDone(res *enrich.ApplyResult, written map[string]bool, stopped bool) {
	failed := map[string]string{}
	for _, f := range res.Failures {
		failed[f.Path] = f.Reason
	}
	var rows []enrichRow
	for _, r := range s.rows {
		if written[r.entry.Path] {
			continue
		}
		if reason := failed[r.entry.Path]; reason != "" {
			r.blocked, r.ticked = reason, false
		}
		rows = append(rows, r)
	}
	s.rows, s.lastWrite, s.writeStopped = rows, res, stopped
	s.phase = enrichLooked
}

// writePanicked records that the write step itself broke down, as opposed to
// single files failing. The list no longer says what is true of the files.
func (s *enrichState) writePanicked(err error) {
	*s = enrichState{phase: enrichError, err: fmt.Errorf("Writing stopped part way: %w. Look up again to see what is left.", err)}
}

// enrichLimit reads the limit field: empty and 0 mean no limit.
func enrichLimit(text string) (int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("the limit must be a whole number, 0 or more: %q", text)
	}
	return n, nil
}

// changeText is what a row says would change: the genre apart, since it can
// be clicked, and the label and year after it.
func changeText(e enrich.Entry) (genre, rest string) {
	if e.New.Genre != "" {
		old := e.Old.Genre
		if old == "" {
			old = "(none)"
		}
		genre = enrich.Printable(old + " → " + e.New.Genre)
	}
	var parts []string
	if e.New.Label != "" {
		parts = append(parts, "label: "+e.New.Label)
	}
	if e.New.Year != "" {
		parts = append(parts, "year: "+e.New.Year)
	}
	return genre, enrich.Printable(strings.Join(parts, "  ·  "))
}
```

- [ ] **Step 4: Run the tests**

Run: `go test ./cmd/djtools-app/`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add cmd/djtools-app/enrich_state.go cmd/djtools-app/enrich_state_test.go
git commit -m "Add the state of the app's Enrich screen: rows, ticks, style choice and the write gate"
```

---

### Task 5: The screen — inputs, lookups and the list

The token comes from `DISCOGS_TOKEN` only in this task; Task 7 adds the Keychain.

**Files:**
- Create: `cmd/djtools-app/enrich_view.go`, `cmd/djtools-app/enrich_layout.go`
- Modify: `cmd/djtools-app/config.go`, `cmd/djtools-app/config_test.go`, `cmd/djtools-app/main.go`, `cmd/djtools-app/prune_view.go`

- [ ] **Step 1: Settings — write the failing test**

Append to `cmd/djtools-app/config_test.go` (it already imports what it needs for `loadConfigFrom`; add `"os"` and `"path/filepath"` if missing):

```go
func TestEnrichSettingsDefaultToGenreAndFifty(t *testing.T) {
	d := defaultConfig()
	if !d.EnrichGenre || d.EnrichLabel || d.EnrichYear || d.EnrichLimit != defaultEnrichLimit {
		t.Errorf("defaults = genre %v, label %v, year %v, limit %q", d.EnrichGenre, d.EnrichLabel, d.EnrichYear, d.EnrichLimit)
	}
	// A config file from before the Enrich screen keeps those defaults.
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"tool":"`+toolRename+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := loadConfigFrom(path, d)
	if !got.EnrichGenre || got.EnrichLimit != defaultEnrichLimit || got.Tool != toolRename {
		t.Errorf("an older file gave genre %v, limit %q, tool %q", got.EnrichGenre, got.EnrichLimit, got.Tool)
	}
}
```

Run: `go test ./cmd/djtools-app/ -run TestEnrichSettings`
Expected: build failure, `d.EnrichGenre undefined`.

- [ ] **Step 2: Settings — implement**

In `cmd/djtools-app/config.go` add to `Config`, after `RenamePattern`:

```go
	EnrichFolder string `json:"enrichFolder"`
	EnrichGenre  bool   `json:"enrichGenre"`
	EnrichLabel  bool   `json:"enrichLabel"`
	EnrichYear   bool   `json:"enrichYear"`
	EnrichLimit  string `json:"enrichLimit"`
```

Extend the tool constants and add the default:

```go
const (
	toolPrune  = "prune"
	toolRename = "rename"
	toolEnrich = "enrich"
)

// defaultEnrichLimit is the Enrich screen's limit until it is changed: a
// first run small enough to read through.
const defaultEnrichLimit = "50"
```

In `defaultConfig` add `EnrichGenre: true,` and `EnrichLimit: defaultEnrichLimit,`.

Run: `go test ./cmd/djtools-app/ -run TestEnrichSettings`
Expected: PASS.

- [ ] **Step 3: Let the Enrich screen read the Prune screen's paths**

In `cmd/djtools-app/prune_view.go`, after `inputs()`:

```go
// paths is the rekordbox export and the music folder as typed here. The
// Enrich screen works on the same two and reads them from this screen.
func (v *pruneView) paths() (xml, music string) {
	return strings.TrimSpace(v.xml.Text()), strings.TrimSpace(v.music.Text())
}
```

- [ ] **Step 4: Write `cmd/djtools-app/enrich_view.go`**

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"gioui.org/app"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"
	"github.com/ncruces/zenity"

	"github.com/aronbirkir/djtools/internal/enrich"
)

const (
	tabMatches = iota
	tabNotMatched
)

// enrichView is the Enrich screen: its widgets, plus the enrichState that
// decides what they may do.
type enrichView struct {
	window *app.Window
	home   string
	save   func()
	// paths gives the rekordbox export and the music folder, which are set
	// on the Prune screen.
	paths func() (xml, music string)
	state enrichState

	folder, limit                      widget.Editor
	fieldGenre, fieldLabel, fieldYear  widget.Bool
	browseBtn, lookBtn, writeBtn       widget.Clickable
	confirmBtn, cancelBtn, scrim, sink widget.Clickable
	tabs                               [2]widget.Clickable
	tab                                int
	list                               widget.List
	// ticks and styleBtns are the widgets of state.rows, one each, in order.
	ticks     []widget.Bool
	styleBtns []widget.Clickable

	// token is the Discogs token in use. It is never shown, logged or saved
	// in the config file.
	token        string
	tokenFromEnv bool

	// usedXML and usedMusic are the paths the list was made for.
	usedXML, usedMusic string

	// progress is the latest track the lookups reported, and written how many
	// files the write step has dealt with: both are set by the worker.
	progress   atomic.Pointer[enrich.Progress]
	written    atomic.Int64
	writeTotal int
	// cancel stops the lookups or the writing in hand; nil when idle.
	cancel context.CancelFunc

	done        chan func()
	browsing    bool
	focusCancel bool
	// wg counts lookups and writes in progress, so closing the window waits
	// for the cache to be saved and for the file in hand to be finished.
	wg sync.WaitGroup
}

func newEnrichView(w *app.Window, cfg Config, home string, save func(), paths func() (string, string)) *enrichView {
	v := &enrichView{
		window: w,
		home:   home,
		save:   save,
		paths:  paths,
		folder: widget.Editor{SingleLine: true, Submit: true},
		limit:  widget.Editor{SingleLine: true, Submit: true},
		list:   widget.List{List: layout.List{Axis: layout.Vertical}},
		done:   make(chan func(), 4),
	}
	v.folder.SetText(cfg.EnrichFolder)
	v.limit.SetText(cfg.EnrichLimit)
	v.fieldGenre.Value, v.fieldLabel.Value, v.fieldYear.Value = cfg.EnrichGenre, cfg.EnrichLabel, cfg.EnrichYear
	v.token = strings.TrimSpace(os.Getenv(enrich.TokenEnv))
	v.tokenFromEnv = v.token != ""
	return v
}

func (v *enrichView) fillConfig(cfg *Config) {
	cfg.EnrichFolder = strings.TrimSpace(v.folder.Text())
	cfg.EnrichLimit = strings.TrimSpace(v.limit.Text())
	cfg.EnrichGenre, cfg.EnrichLabel, cfg.EnrichYear = v.fieldGenre.Value, v.fieldLabel.Value, v.fieldYear.Value
}

func (v *enrichView) fieldSet() enrich.FieldSet {
	return enrich.FieldSet{Genre: v.fieldGenre.Value, Label: v.fieldLabel.Value, Year: v.fieldYear.Value}
}

func (v *enrichView) canLookup() bool {
	return v.state.canLookup(v.token != "", v.fieldSet() != (enrich.FieldSet{}))
}

// drain runs results that worker goroutines sent back; see drainFuncs.
func (v *enrichView) drain() {
	drainFuncs(v.done)
}

// stop asks the lookups or the writing in hand to stop. Lookups stop after
// the request in hand; writing stops before the next file.
func (v *enrichView) stop() {
	if v.cancel != nil {
		v.cancel()
	}
}

// resetRows makes the row widgets match state.rows again.
func (v *enrichView) resetRows() {
	v.ticks = make([]widget.Bool, len(v.state.rows))
	v.styleBtns = make([]widget.Clickable, len(v.state.rows))
	for i, r := range v.state.rows {
		v.ticks[i].Value = r.ticked
	}
	v.list.Position = layout.Position{}
}

func (v *enrichView) changed() {
	v.state.inputsChanged()
	v.resetRows()
	v.save()
}

func (v *enrichView) update(gtx C) {
	v.drain()

	// The list was made for the paths the Prune screen had then.
	if xml, music := v.paths(); v.state.plan != nil && !v.state.busy() && (xml != v.usedXML || music != v.usedMusic) {
		v.state.inputsChanged()
		v.resetRows()
	}

	// As in the other screens: inputs are not read at all while busy.
	if !v.state.busy() {
		for _, ed := range []*widget.Editor{&v.folder, &v.limit} {
			for {
				ev, ok := ed.Update(gtx)
				if !ok {
					break
				}
				switch ev.(type) {
				case widget.ChangeEvent:
					v.changed()
				case widget.SubmitEvent:
					v.lookup()
				}
			}
		}
		for _, b := range []*widget.Bool{&v.fieldGenre, &v.fieldLabel, &v.fieldYear} {
			if b.Update(gtx) {
				v.changed()
			}
		}
		if v.browseBtn.Clicked(gtx) && !v.browsing {
			v.browse()
		}
	}
	if v.lookBtn.Clicked(gtx) {
		if v.state.phase == enrichLooking {
			v.stop()
		} else {
			v.lookup()
		}
	}
	for i := range v.tabs {
		if v.tabs[i].Clicked(gtx) && v.tab != i {
			v.tab = i
			v.list.Position = layout.Position{}
		}
	}
	if v.state.phase == enrichLooked && len(v.ticks) == len(v.state.rows) {
		for i := range v.ticks {
			if v.ticks[i].Update(gtx) {
				v.state.setTicked(i, v.ticks[i].Value)
				v.ticks[i].Value = v.state.rows[i].ticked
			}
			if v.styleBtns[i].Clicked(gtx) {
				v.state.nextStyle(i)
			}
		}
	}
}

func (v *enrichView) lookup() {
	if !v.canLookup() {
		return
	}
	limit, err := enrichLimit(v.limit.Text())
	if err != nil {
		v.state.fail(err)
		v.resetRows()
		return
	}
	xml, music := v.paths()
	opts := enrich.LookupOptions{
		XMLPath:  expandHome(xml, v.home),
		MusicDir: expandHome(music, v.home),
		Folder:   expandHome(v.folder.Text(), v.home),
		Fields:   v.fieldSet(),
		Limit:    limit,
		Token:    v.token,
	}
	if opts.XMLPath == "" || opts.MusicDir == "" {
		v.state.fail(errors.New("Set the rekordbox XML and the music folder on the Rekordbox Prune screen first."))
		v.resetRows()
		return
	}
	if !v.state.startLookup() {
		return
	}
	v.resetRows()
	v.usedXML, v.usedMusic = xml, music
	v.save()
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.progress.Store(nil)
	v.wg.Add(1)
	go func() {
		res, err := safely(func() (*enrich.LookupResult, error) {
			return enrich.Lookup(ctx, opts, func(p enrich.Progress) {
				v.progress.Store(&p)
				v.window.Invalidate()
			})
		})
		cancel()
		v.wg.Done()
		v.done <- func() {
			v.cancel = nil
			v.state.lookupDone(res, err)
			v.resetRows()
			v.tab = tabMatches
		}
		v.window.Invalidate()
	}()
}

func (v *enrichView) browse() {
	v.browsing = true
	start := expandHome(v.folder.Text(), v.home)
	if start == "" {
		_, music := v.paths()
		start = expandHome(music, v.home)
	}
	go func() {
		opts := []zenity.Option{zenity.Directory(), zenity.Title("Choose a folder inside the music folder")}
		if start != "" {
			opts = append(opts, zenity.Filename(start+string(filepath.Separator)))
		}
		dir, err := zenity.SelectFile(opts...)
		if err != nil && !errors.Is(err, zenity.ErrCanceled) {
			log.Printf("folder dialog: %v", err)
		}
		v.done <- func() {
			v.browsing = false
			if dir != "" && !v.state.busy() {
				v.folder.SetText(dir)
				v.changed()
			}
		}
		v.window.Invalidate()
	}()
}

func (v *enrichView) status() (string, color.NRGBA) {
	s := &v.state
	switch s.phase {
	case enrichLooking:
		if p := v.progress.Load(); p != nil {
			return fmt.Sprintf("Looking up %d of %d: %s", p.Done, p.Total, enrich.Printable(p.Track)), pal.Muted
		}
		return "Reading the library…", pal.Muted
	case enrichWriting:
		return fmt.Sprintf("Writing tags: %d of %d…", v.written.Load(), v.writeTotal), pal.Muted
	case enrichError:
		if s.tokenRejected {
			return "Discogs rejected the token.", pal.Error
		}
		return enrich.Printable(s.err.Error()), pal.Error
	}
	if v.token == "" {
		return "A Discogs token is needed: set " + enrich.TokenEnv + " and start the app again.", pal.Muted
	}
	p := s.plan
	if p == nil {
		return "", pal.Muted
	}
	strong, medium, blocked := s.counts()
	msg := fmt.Sprintf("%d strong, %d medium, %d skipped, %d failed, %d already complete.",
		strong, medium, len(p.Skipped), len(p.Failed), p.Unchanged)
	if blocked > 0 {
		msg += fmt.Sprintf(" %d cannot be written.", blocked)
	}
	if s.note != "" {
		msg += " " + s.note
	}
	return msg, pal.Muted
}
```

- [ ] **Step 5: Write `cmd/djtools-app/enrich_layout.go`**

```go
package main

import (
	"fmt"
	"image"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget/material"

	"github.com/aronbirkir/djtools/internal/enrich"
)

func (v *enrichView) Layout(gtx C, th *material.Theme) D {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					l := material.H5(th, "Enrich")
					l.Font.Weight = font.Bold
					return l.Layout(gtx)
				}),
				vspace(2),
				layout.Rigid(label(th, "Fill in a missing or generic genre, label and year from Discogs. Tags are written to the MP3 files, never to rekordbox.", pal.Muted)),
			)
		}),
		vspace(18),
		layout.Rigid(func(gtx C) D { return v.layoutInputs(gtx, th) }),
		vspace(16),
		layout.Flexed(1, func(gtx C) D { return v.layoutResults(gtx, th) }),
		layout.Rigid(func(gtx C) D {
			msg, c := v.status()
			if msg == "" {
				return D{}
			}
			return layout.Inset{Top: 10}.Layout(gtx, func(gtx C) D {
				l := material.Body2(th, msg)
				l.Color = c
				l.MaxLines = 3
				return l.Layout(gtx)
			})
		}),
	)
}

func (v *enrichView) layoutInputs(gtx C, th *material.Theme) D {
	busy := v.state.busy()
	return card(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				xml, music := v.paths()
				l := material.Caption(th, fmt.Sprintf("Library: %s   ·   Music: %s   ·   set on the Rekordbox Prune screen",
					enrich.Printable(xml), enrich.Printable(music)))
				l.Color = pal.Muted
				l.MaxLines = 2
				return l.Layout(gtx)
			}),
			vspace(12),
			layout.Rigid(fieldLabel(th, "Only this folder (optional)")),
			vspace(6),
			layout.Rigid(func(gtx C) D {
				// The Look up button stays live while looking up: it is Stop then.
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						if busy {
							gtx = gtx.Disabled()
						}
						return input(gtx, th, &v.folder, "the whole music folder")
					}),
					hspace(8),
					layout.Rigid(func(gtx C) D {
						if busy || v.browsing {
							gtx = gtx.Disabled()
						}
						return button(th, &v.browseBtn, "Browse…", false)(gtx)
					}),
					hspace(8),
					layout.Rigid(func(gtx C) D {
						text := "Look up"
						switch {
						case v.state.phase == enrichLooking:
							text = "Stop"
						case !v.canLookup():
							gtx = gtx.Disabled()
						}
						return button(th, &v.lookBtn, text, true)(gtx)
					}),
				)
			}),
			vspace(12),
			layout.Rigid(func(gtx C) D {
				if busy {
					gtx = gtx.Disabled()
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(material.CheckBox(th, &v.fieldGenre, "Genre").Layout),
					hspace(14),
					layout.Rigid(material.CheckBox(th, &v.fieldLabel, "Label").Layout),
					hspace(14),
					layout.Rigid(material.CheckBox(th, &v.fieldYear, "Year").Layout),
					hspace(24),
					layout.Rigid(label(th, "Stop at", pal.Muted)),
					hspace(8),
					layout.Rigid(func(gtx C) D {
						w := gtx.Dp(unit.Dp(90))
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = w, w
						return input(gtx, th, &v.limit, "no limit")
					}),
					hspace(8),
					layout.Rigid(label(th, "updates", pal.Muted)),
				)
			}),
		)
	})
}

func (v *enrichView) layoutResults(gtx C, th *material.Theme) D {
	gtx.Constraints.Min = gtx.Constraints.Max
	return card(gtx, func(gtx C) D {
		gtx.Constraints.Min = gtx.Constraints.Max
		p := v.state.plan
		if p == nil {
			msg := "Press Look up to see what Discogs has for the tracks with a generic or missing genre.\nNothing is written until you confirm."
			if v.state.phase == enrichLooking {
				msg = "Looking tracks up…"
			}
			return centered(gtx, th, msg)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						labels := []string{
							fmt.Sprintf("Matches (%d)", len(v.state.rows)),
							fmt.Sprintf("Not matched (%d)", len(p.Skipped)+len(p.Failed)),
						}
						return segmented(gtx, th, v.tabs[:], labels, v.tab)
					}),
					layout.Flexed(1, layout.Spacer{}.Layout),
					layout.Rigid(func(gtx C) D { return v.layoutWriteButton(gtx, th) }),
				)
			}),
			vspace(12),
			layout.Rigid(divider),
			layout.Flexed(1, func(gtx C) D { return v.layoutList(gtx, th, p) }),
		)
	})
}

// layoutWriteButton is replaced in Task 6 by the button that writes.
func (v *enrichView) layoutWriteButton(gtx C, th *material.Theme) D {
	return D{}
}

func (v *enrichView) layoutList(gtx C, th *material.Theme, p *enrich.Plan) D {
	if v.tab == tabNotMatched {
		rest := append(append([]enrich.Skip{}, p.Skipped...), p.Failed...)
		if len(rest) == 0 {
			return centered(gtx, th, "Every track looked up had a match.")
		}
		return material.List(th, &v.list).Layout(gtx, len(rest), func(gtx C, i int) D {
			s := rest[i]
			return stripedRow(gtx, i, func(gtx C) D {
				return columnsRow(gtx, th, cell(th, enrich.Printable(s.Name), pal.Fg), cell(th, enrich.Printable(s.Reason), pal.Muted), false)
			})
		})
	}
	if len(v.state.rows) == 0 || len(v.ticks) != len(v.state.rows) {
		return centered(gtx, th, "Nothing to update.")
	}
	return material.List(th, &v.list).Layout(gtx, len(v.state.rows), func(gtx C, i int) D {
		return v.layoutRow(gtx, th, i)
	})
}

// layoutRow is one proposed change: a tick box, the track, what would change
// and the band; under it, the note or the reason it cannot be written.
func (v *enrichView) layoutRow(gtx C, th *material.Theme, i int) D {
	r := v.state.rows[i]
	e := r.entry
	genre, rest := changeText(e)
	under, underColor := enrich.Printable(e.Note), pal.Muted
	if r.blocked != "" {
		under, underColor = "Cannot be written: "+enrich.Printable(r.blocked), pal.Error
	}
	tickWidth := gtx.Dp(unit.Dp(40))
	return stripedRow(gtx, i, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = tickWidth, tickWidth
						if r.blocked != "" || v.state.phase != enrichLooked {
							return D{Size: image.Pt(tickWidth, 0)}
						}
						return material.CheckBox(th, &v.ticks[i], "").Layout(gtx)
					}),
					layout.Flexed(4, cell(th, enrich.Printable(e.Artist+" - "+e.Title), pal.Fg)),
					hspace(12),
					layout.Flexed(4, func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								if genre == "" {
									return D{}
								}
								if len(e.OtherStyles) == 0 || r.blocked != "" || v.state.phase != enrichLooked {
									return cell(th, genre, pal.Fg)(gtx)
								}
								// More than one style: the genre is a button that moves to the next.
								return material.Clickable(gtx, &v.styleBtns[i], func(gtx C) D {
									return cell(th, genre+"  ▾", pal.Accent)(gtx)
								})
							}),
							hspace(10),
							layout.Flexed(1, cell(th, rest, pal.Muted)),
						)
					}),
					hspace(12),
					layout.Rigid(func(gtx C) D {
						w := gtx.Dp(unit.Dp(70))
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = w, w
						c := pal.Muted
						if e.Band == enrich.BandStrong {
							c = pal.Success
						}
						return cell(th, e.Band.String(), c)(gtx)
					}),
				)
			}),
			layout.Rigid(func(gtx C) D {
				if under == "" {
					return D{}
				}
				return layout.Inset{Left: unit.Dp(40), Top: 2}.Layout(gtx, func(gtx C) D {
					l := material.Caption(th, under)
					l.Color = underColor
					l.MaxLines = 2
					return l.Layout(gtx)
				})
			}),
		)
	})
}

// layoutModal is replaced in Task 6 by the confirmation dialog.
func (v *enrichView) layoutModal(gtx C, th *material.Theme) D {
	return D{}
}
```

- [ ] **Step 6: Wire the screen into `cmd/djtools-app/main.go`**

In `appUI`: add `enrich *enrichView` after `rename`, and change `navButtons [2]widget.Clickable` to `navButtons [3]widget.Clickable`.

In `run`, after `ui.rename = newRenameView(...)`:

```go
	ui.enrich = newEnrichView(window, ui.cfg, home, ui.saveConfig, ui.prune.paths)
```

and replace

```go
	if ui.tool != toolRename {
		ui.tool = toolPrune
	}
```

with

```go
	if ui.tool != toolRename && ui.tool != toolEnrich {
		ui.tool = toolPrune
	}
```

In the `app.DestroyEvent` case, before `ui.prune.wg.Wait()`:

```go
			// Lookups stop after the request in hand and save their cache;
			// writing stops before the next file.
			ui.enrich.stop()
```

and after `ui.rename.wg.Wait()`:

```go
			ui.enrich.wg.Wait()
```

In `saveConfig`, after `ui.rename.fillConfig(&ui.cfg)`:

```go
	ui.enrich.fillConfig(&ui.cfg)
```

Replace the tool loop and the dispatch in `update` with:

```go
	for i, tool := range []string{toolPrune, toolRename, toolEnrich} {
		if ui.navButtons[i].Clicked(gtx) && ui.tool != tool {
			ui.tool = tool
			// No dialog belongs to a screen that is no longer showing.
			ui.rename.state.cancelConfirm()
			ui.prune.state.cancelConfirm()
			ui.enrich.state.cancelConfirm()
			ui.saveConfig()
		}
	}
	// Only the showing tool reads input (all listen for Esc, for one thing),
	// but the hidden ones still drain their workers' results.
	switch ui.tool {
	case toolRename:
		ui.prune.drain()
		ui.enrich.drain()
		ui.rename.update(gtx)
	case toolEnrich:
		ui.prune.drain()
		ui.rename.drain()
		ui.enrich.update(gtx)
	default:
		ui.rename.drain()
		ui.enrich.drain()
		ui.prune.update(gtx)
	}
```

In `Layout`, replace the two `if ui.tool == toolRename` blocks with:

```go
			return layout.UniformInset(unit.Dp(24)).Layout(gtx, func(gtx C) D {
				switch ui.tool {
				case toolRename:
					return ui.rename.Layout(gtx, th)
				case toolEnrich:
					return ui.enrich.Layout(gtx, th)
				}
				return ui.prune.Layout(gtx, th)
			})
```

and

```go
	switch ui.tool {
	case toolRename:
		ui.rename.layoutModal(gtx, th)
	case toolEnrich:
		ui.enrich.layoutModal(gtx, th)
	default:
		ui.prune.layoutModal(gtx, th)
	}
```

In `layoutSidebar`, after the MP3 Rename `navItem`:

```go
				vspace(4),
				layout.Rigid(func(gtx C) D {
					return navItem(gtx, th, &ui.navButtons[2], "Enrich", ui.tool == toolEnrich)
				}),
```

- [ ] **Step 7: Build and test**

Run: `gofmt -l . ; go vet ./... && go test ./... && go build -o dist/djtools-app ./cmd/djtools-app`
Expected: no gofmt output, vet clean, tests `ok`, binary built. The `key` import in `enrich_view.go` is used from Task 6 on; if the build says it is unused, remove it now and add it back in Task 6.

- [ ] **Step 8: Look at it**

Run the app (`make run`) in a terminal where `DISCOGS_TOKEN` is not set. Check, and report what you saw:
- The sidebar has "Enrich"; choosing it shows the screen; quitting and starting again comes back to it.
- The paths line shows the Prune screen's two paths.
- With no token the Look up button is disabled and the status line says a token is needed.
- Genre is ticked; the limit field says 50.

Do **not** press Look up with a real token and the real library in this task. Lookups against the real library are the user's to run.

- [ ] **Step 9: Commit**

```bash
git add cmd/djtools-app
git commit -m "Add the Enrich screen to the app: inputs, lookups with progress, and the list with ticks and styles"
```

---

### Task 6: Writing — the button, the confirmation and the result

**Files:**
- Modify: `cmd/djtools-app/enrich_view.go`, `cmd/djtools-app/enrich_layout.go`, `cmd/djtools-app/enrich_state.go`, `cmd/djtools-app/enrich_state_test.go`

- [ ] **Step 1: Write the failing test for the result line**

Append to `cmd/djtools-app/enrich_state_test.go`:

```go
func TestWriteSummarySaysWhatWasWrittenAndWhatFailed(t *testing.T) {
	res := &enrich.ApplyResult{Written: 3, Failures: []enrich.Skip{{Path: pathMedium, Reason: enrich.ReasonChanged}}}
	msg, ok := writeSummary(res, true)
	if ok {
		t.Error("a run with a failure is reported as a success")
	}
	for _, want := range []string{"3", enrich.ReasonChanged, "rekordbox", "Stopped"} {
		if !strings.Contains(msg, want) {
			t.Errorf("summary %q lacks %q", msg, want)
		}
	}
	msg, ok = writeSummary(&enrich.ApplyResult{Written: 2}, false)
	if !ok || strings.Contains(msg, "Stopped") || strings.Contains(msg, "failed") {
		t.Errorf("a clean run gave %q, %v", msg, ok)
	}
}
```

Run: `go test ./cmd/djtools-app/ -run TestWriteSummary`
Expected: build failure, `undefined: writeSummary`.

- [ ] **Step 2: Add `writeSummary` to `cmd/djtools-app/enrich_state.go`**

```go
// writeSummary puts a finished write into words; ok is false when a file
// failed or the run was stopped, so the screen shows it as an error.
func writeSummary(res *enrich.ApplyResult, stopped bool) (msg string, ok bool) {
	msg = fmt.Sprintf("Wrote tags to %d files. Reload the tags in rekordbox to see them.", res.Written)
	if stopped {
		msg += " Stopped before the last file."
	}
	if len(res.Failures) > 0 {
		var fails []string
		for _, f := range res.Failures {
			fails = append(fails, enrich.Printable(f.Name)+": "+enrich.Printable(f.Reason))
		}
		msg += fmt.Sprintf(" %d failed: %s", len(res.Failures), strings.Join(fails, "; "))
	}
	return msg, !stopped && len(res.Failures) == 0
}
```

Run: `go test ./cmd/djtools-app/ -run TestWriteSummary`
Expected: PASS.

- [ ] **Step 3: Add the write step to `cmd/djtools-app/enrich_view.go`**

Add this method:

```go
func (v *enrichView) write() {
	entries, ok := v.state.startWrite()
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.writeTotal = len(entries)
	v.written.Store(0)
	v.wg.Add(1)
	go func() {
		// done is only touched by this goroutine until it is handed over.
		done := map[string]bool{}
		res, err := safely(func() (*enrich.ApplyResult, error) {
			return enrich.ApplyContext(ctx, entries, func(n int, e enrich.Entry, reason string) {
				if reason == "" {
					done[e.Path] = true
				}
				v.written.Store(int64(n))
				v.window.Invalidate()
			})
		})
		cancel()
		v.wg.Done()
		v.done <- func() {
			v.cancel = nil
			if res == nil {
				// The write step broke down: err is the panic safely caught.
				v.state.writePanicked(err)
			} else {
				// With a result, err can only be the context's: Stop was pressed.
				v.state.writeDone(res, done, err != nil)
			}
			v.resetRows()
		}
		v.window.Invalidate()
	}()
}
```

At the end of `update`, add:

```go
	if v.focusCancel {
		v.focusCancel = false
		if v.state.phase == enrichConfirming {
			gtx.Execute(key.FocusCmd{Tag: &v.cancelBtn})
		}
	}
	if v.writeBtn.Clicked(gtx) {
		switch {
		case v.state.phase == enrichWriting:
			v.stop()
		case v.state.canWrite():
			v.state.askConfirm()
			v.focusCancel = true
			v.window.Invalidate()
		}
	}
	if v.cancelBtn.Clicked(gtx) || v.scrim.Clicked(gtx) {
		v.state.cancelConfirm()
	}
	v.sink.Clicked(gtx) // swallowed on purpose
	if v.confirmBtn.Clicked(gtx) {
		v.write()
	}
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			v.state.cancelConfirm()
		}
	}
```

In `status`, before the line `if v.token == "" {`, add:

```go
	if w := s.lastWrite; w != nil {
		msg, ok := writeSummary(w, s.writeStopped)
		if ok {
			return msg, pal.Success
		}
		return msg, pal.Error
	}
```

- [ ] **Step 4: Replace the two stubs in `cmd/djtools-app/enrich_layout.go`**

```go
func (v *enrichView) layoutWriteButton(gtx C, th *material.Theme) D {
	n := len(v.state.ticked())
	text := "Write tags"
	switch {
	case v.state.phase == enrichWriting:
		text = "Stop"
	case n > 0:
		text = fmt.Sprintf("Write tags to %d files", n)
		if !v.state.canWrite() {
			gtx = gtx.Disabled()
		}
	default:
		gtx = gtx.Disabled()
	}
	return button(th, &v.writeBtn, text, true)(gtx)
}

func (v *enrichView) layoutModal(gtx C, th *material.Theme) D {
	if v.state.phase != enrichConfirming {
		return D{}
	}
	n, medium := len(v.state.ticked()), v.state.mediumTicked()
	body := "The genre, label and year shown are written into the MP3 files. Every other tag is kept as it is. rekordbox is not changed: reload the tags there afterwards."
	if medium > 0 {
		body = fmt.Sprintf("%d of them are medium matches you ticked. ", medium) + body
	}
	return modal(gtx, &v.scrim, &v.sink, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				l := material.H6(th, fmt.Sprintf("Write tags to %d files?", n))
				l.Font.Weight = font.SemiBold
				return l.Layout(gtx)
			}),
			vspace(10),
			layout.Rigid(label(th, body, pal.Fg)),
			vspace(18),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, layout.Spacer{}.Layout),
					layout.Rigid(button(th, &v.cancelBtn, "Cancel", false)),
					hspace(8),
					layout.Rigid(button(th, &v.confirmBtn, "Write tags", true)),
				)
			}),
		)
	})
}
```

- [ ] **Step 5: Build and test**

Run: `gofmt -l . ; go vet ./... && go test ./... && go build -o dist/djtools-app ./cmd/djtools-app`
Expected: no gofmt output, vet clean, tests `ok`, binary built.

- [ ] **Step 6: Commit**

```bash
git add cmd/djtools-app
git commit -m "Write the ticked tracks from the Enrich screen after a confirmation, and show the result"
```

---

### Task 7: The token in the Keychain

**Files:**
- Create: `cmd/djtools-app/token.go`, `cmd/djtools-app/token_darwin.go`, `cmd/djtools-app/token_other.go`, `cmd/djtools-app/token_test.go`
- Modify: `cmd/djtools-app/enrich_view.go`, `cmd/djtools-app/enrich_layout.go`, `cmd/djtools-app/main.go`

- [ ] **Step 1: Write the failing tests**

Create `cmd/djtools-app/token_test.go`:

```go
package main

import (
	"errors"
	"testing"

	"github.com/aronbirkir/djtools/internal/enrich"
)

// memoryStore is a tokenStore that keeps the token in memory.
type memoryStore struct {
	token string
	err   error
}

func (m *memoryStore) Get() (string, error) { return m.token, m.err }
func (m *memoryStore) Set(t string) error {
	if m.err != nil {
		return m.err
	}
	m.token = t
	return nil
}
func (m *memoryStore) Delete() error {
	if m.err != nil {
		return m.err
	}
	m.token = ""
	return nil
}

func env(value string) func(string) string {
	return func(name string) string {
		if name == enrich.TokenEnv {
			return value
		}
		return ""
	}
}

func TestTheEnvironmentTokenGoesBeforeTheStoredOne(t *testing.T) {
	const fromEnv, stored = "env-token", "stored-token"
	got, isEnv, err := discogsToken(env("  "+fromEnv+"\n"), &memoryStore{token: stored})
	if got != fromEnv || !isEnv || err != nil {
		t.Errorf("with both: %q, from env %v, %v", got, isEnv, err)
	}
	got, isEnv, err = discogsToken(env(""), &memoryStore{token: stored})
	if got != stored || isEnv || err != nil {
		t.Errorf("stored only: %q, from env %v, %v", got, isEnv, err)
	}
	got, _, err = discogsToken(env(""), &memoryStore{})
	if got != "" || err != nil {
		t.Errorf("none: %q, %v", got, err)
	}
}

func TestAStoreThatFailsGivesNoTokenAndTheError(t *testing.T) {
	boom := errors.New("locked")
	got, _, err := discogsToken(env(""), &memoryStore{token: "x", err: boom})
	if got != "" || !errors.Is(err, boom) {
		t.Errorf("a failing store gave %q, %v", got, err)
	}
	// With a token in the environment the store is not asked at all.
	if got, _, err := discogsToken(env("e"), &memoryStore{err: boom}); got != "e" || err != nil {
		t.Errorf("env token with a failing store: %q, %v", got, err)
	}
}

func TestCleanTokenTrimsAndRefusesWhatIsNotAToken(t *testing.T) {
	if got, err := cleanToken("  abc123\n"); got != "abc123" || err != nil {
		t.Errorf("cleanToken = %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", "two words", "line\nbreak"} {
		if _, err := cleanToken(bad); err == nil {
			t.Errorf("cleanToken(%q) gave no error", bad)
		}
	}
}
```

Run: `go test ./cmd/djtools-app/ -run 'Token'`
Expected: build failure, `undefined: discogsToken`.

- [ ] **Step 2: Write `cmd/djtools-app/token.go`**

```go
package main

import (
	"errors"
	"strings"
	"unicode"

	"github.com/aronbirkir/djtools/internal/enrich"
)

// tokenStore keeps the Discogs token between runs, outside the config file.
// Get gives "" and no error when nothing is stored.
type tokenStore interface {
	Get() (string, error)
	Set(token string) error
	Delete() error
}

// errNoTokenStore is what the store of a system without one answers.
var errNoTokenStore = errors.New("this system has no place to keep the token; set " + enrich.TokenEnv + " and start the app again")

// discogsToken is the token to use: the environment's when it has one, then
// the store's. fromEnv says which. The store is not asked when the
// environment answers. An error is the store's, and comes with no token.
func discogsToken(getenv func(string) string, store tokenStore) (token string, fromEnv bool, err error) {
	if t := strings.TrimSpace(getenv(enrich.TokenEnv)); t != "" {
		return t, true, nil
	}
	t, err := store.Get()
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(t), false, nil
}

// cleanToken is a pasted token without the white space around it. A token
// has no white space or control character inside. The error never repeats
// what was pasted.
func cleanToken(pasted string) (string, error) {
	t := strings.TrimSpace(pasted)
	if t == "" {
		return "", errors.New("paste the token first")
	}
	for _, r := range t {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", errors.New("that does not look like a token: it has a space or a line break in it")
		}
	}
	return t, nil
}
```

- [ ] **Step 3: Write `cmd/djtools-app/token_other.go`**

```go
//go:build !darwin

package main

// newTokenStore is the system's place for the token: none here.
func newTokenStore() tokenStore { return noStore{} }

type noStore struct{}

func (noStore) Get() (string, error) { return "", nil }
func (noStore) Set(string) error     { return errNoTokenStore }
func (noStore) Delete() error        { return errNoTokenStore }
```

- [ ] **Step 4: Write `cmd/djtools-app/token_darwin.go`**

The package's cgo files are compiled as Objective-C (see `dockicon_darwin.go`); plain C is valid there. The token reaches the Keychain through the Security framework, in this process: it is never an argument of another command.

```go
package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <stdlib.h>
#include <string.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

static CFMutableDictionaryRef tokenQuery(const char *service, const char *account) {
	CFStringRef s = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef a = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
	CFDictionarySetValue(q, kSecAttrService, s);
	CFDictionarySetValue(q, kSecAttrAccount, a);
	CFRelease(s);
	CFRelease(a);
	return q;
}

static OSStatus tokenDelete(const char *service, const char *account) {
	CFMutableDictionaryRef q = tokenQuery(service, account);
	OSStatus st = SecItemDelete(q);
	CFRelease(q);
	return st;
}

static OSStatus tokenSet(const char *service, const char *account, const void *data, int length) {
	tokenDelete(service, account);
	CFMutableDictionaryRef q = tokenQuery(service, account);
	CFDataRef d = CFDataCreate(NULL, data, length);
	CFDictionarySetValue(q, kSecValueData, d);
	OSStatus st = SecItemAdd(q, NULL);
	CFRelease(d);
	CFRelease(q);
	return st;
}

// tokenGet gives the stored bytes in *out, which the caller frees.
static OSStatus tokenGet(const char *service, const char *account, void **out, int *length) {
	CFMutableDictionaryRef q = tokenQuery(service, account);
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef found = NULL;
	OSStatus st = SecItemCopyMatching(q, &found);
	CFRelease(q);
	if (st != errSecSuccess || found == NULL) {
		return st;
	}
	CFDataRef d = (CFDataRef)found;
	*length = (int)CFDataGetLength(d);
	*out = malloc(*length > 0 ? *length : 1);
	memcpy(*out, CFDataGetBytePtr(d), *length);
	CFRelease(found);
	return errSecSuccess;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// The Keychain item the token is kept in.
const (
	keychainService = "djtools: Discogs token"
	keychainAccount = "discogs"
)

// newTokenStore is the system's place for the token: the login Keychain.
func newTokenStore() tokenStore { return keychain{} }

type keychain struct{}

// keychainError names a Security framework status. It never holds the token.
func keychainError(what string, st C.OSStatus) error {
	return fmt.Errorf("the Keychain could not %s the token (status %d)", what, int(st))
}

func names() (service, account *C.char, free func()) {
	service, account = C.CString(keychainService), C.CString(keychainAccount)
	return service, account, func() {
		C.free(unsafe.Pointer(service))
		C.free(unsafe.Pointer(account))
	}
}

func (keychain) Get() (string, error) {
	service, account, free := names()
	defer free()
	var out unsafe.Pointer
	var length C.int
	switch st := C.tokenGet(service, account, &out, &length); st {
	case C.errSecSuccess:
		defer C.free(out)
		return C.GoStringN((*C.char)(out), length), nil
	case C.errSecItemNotFound:
		return "", nil
	default:
		return "", keychainError("read", st)
	}
}

func (keychain) Set(token string) error {
	service, account, free := names()
	defer free()
	data := C.CBytes([]byte(token))
	defer C.free(data)
	if st := C.tokenSet(service, account, data, C.int(len(token))); st != C.errSecSuccess {
		return keychainError("save", st)
	}
	return nil
}

func (keychain) Delete() error {
	service, account, free := names()
	defer free()
	if st := C.tokenDelete(service, account); st != C.errSecSuccess && st != C.errSecItemNotFound {
		return keychainError("remove", st)
	}
	return nil
}
```

If cgo rejects comparing `st` with `C.errSecSuccess` in a `switch` (the constants are untyped enums), convert both sides: `switch int(st) { case int(C.errSecSuccess): ...`.

- [ ] **Step 5: Run the token tests**

Run: `go test ./cmd/djtools-app/ -run 'Token' && go build ./cmd/djtools-app && GOOS=linux go vet ./cmd/djtools-app/token.go ./cmd/djtools-app/token_other.go`
Expected: tests PASS, the app builds. The last command checks the non-darwin file compiles; if it fails only because of missing package context, check it instead with `gofmt -l cmd/djtools-app/token_other.go` and by reading the file against the interface.

- [ ] **Step 6: Use the store in the view**

In `cmd/djtools-app/enrich_view.go`:

Add fields to `enrichView`:

```go
	store                        tokenStore
	tokenEd                      widget.Editor
	saveTokenBtn, removeTokenBtn widget.Clickable
	// tokenMsg is what the last save or removal has to say; never the token.
	tokenMsg string
```

Change `newEnrichView` to take the store as a last parameter `store tokenStore`, set `store: store,` and `tokenEd: widget.Editor{SingleLine: true, Submit: true, Mask: '•'},` in the literal, and replace the two lines that read the environment with:

```go
	v.loadToken()
```

Add:

```go
// loadToken finds the token off the UI goroutine: the Keychain may put up a
// dialog of its own before it answers.
func (v *enrichView) loadToken() {
	go func() {
		token, fromEnv, err := discogsToken(os.Getenv, v.store)
		v.done <- func() {
			v.token, v.tokenFromEnv = token, fromEnv
			if err != nil {
				v.tokenMsg = err.Error()
			}
		}
		v.window.Invalidate()
	}()
}

// saveToken stores what was pasted and uses it from now on. The field is
// cleared whether or not it worked.
func (v *enrichView) saveToken() {
	token, err := cleanToken(v.tokenEd.Text())
	v.tokenEd.SetText("")
	if err != nil {
		v.tokenMsg = err.Error()
		return
	}
	if err := v.store.Set(token); err != nil {
		v.tokenMsg = err.Error()
		return
	}
	v.token, v.tokenFromEnv, v.tokenMsg = token, false, ""
	if v.state.tokenRejected {
		v.state.inputsChanged()
		v.resetRows()
	}
}

func (v *enrichView) removeToken() {
	if err := v.store.Delete(); err != nil {
		v.tokenMsg = err.Error()
		return
	}
	v.token, v.tokenMsg = "", ""
}
```

In `update`, inside the `if !v.state.busy() {` block, add:

```go
		for {
			ev, ok := v.tokenEd.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				v.saveToken()
			}
		}
		if v.saveTokenBtn.Clicked(gtx) {
			v.saveToken()
		}
		if v.removeTokenBtn.Clicked(gtx) && !v.tokenFromEnv {
			v.removeToken()
		}
```

In `status`, replace the `if v.token == "" { ... }` block with:

```go
	if v.tokenMsg != "" {
		return v.tokenMsg, pal.Error
	}
	if v.token == "" {
		return "A Discogs token is needed. Create one at discogs.com/settings/developers and paste it above.", pal.Muted
	}
```

and in the `enrichError` case change the rejected-token line to:

```go
			return "Discogs rejected the token. Paste a new one above, or remove it.", pal.Error
```

- [ ] **Step 7: Draw the token row**

In `cmd/djtools-app/enrich_layout.go`, add this method:

```go
// layoutToken says where the token comes from, and takes a new one when
// there is none or Discogs rejected the one in use. The token is never drawn.
func (v *enrichView) layoutToken(gtx C, th *material.Theme) D {
	if v.state.busy() {
		gtx = gtx.Disabled()
	}
	switch {
	case v.tokenFromEnv:
		return label(th, "Discogs token: from "+enrich.TokenEnv+".", pal.Muted)(gtx)
	case v.token != "" && !v.state.tokenRejected:
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(label(th, "Discogs token: saved in the Keychain.", pal.Muted)),
			hspace(10),
			layout.Rigid(button(th, &v.removeTokenBtn, "Remove", false)),
		)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D { return input(gtx, th, &v.tokenEd, "Paste your Discogs token") }),
		hspace(8),
		layout.Rigid(button(th, &v.saveTokenBtn, "Save token", false)),
		layout.Rigid(func(gtx C) D {
			if v.token == "" {
				return D{}
			}
			return layout.Inset{Left: 8}.Layout(gtx, button(th, &v.removeTokenBtn, "Remove", false))
		}),
	)
}
```

and in `layoutInputs`, after the checkbox row, add:

```go
			vspace(12),
			layout.Rigid(func(gtx C) D { return v.layoutToken(gtx, th) }),
```

- [ ] **Step 8: Pass the store from `main.go`**

Change the constructor call in `run` to:

```go
	ui.enrich = newEnrichView(window, ui.cfg, home, ui.saveConfig, ui.prune.paths, newTokenStore())
```

- [ ] **Step 9: Build, test, and check the token never reaches a file**

Run: `gofmt -l . ; go vet ./... && go test ./... && go build -o dist/djtools-app ./cmd/djtools-app`
Expected: no gofmt output, vet clean, tests `ok`, binary built.

Run: `grep -n 'token' cmd/djtools-app/config.go`
Expected: no line that adds the token to `Config`.

Run: `grep -n 'log\.\(Print\|Fatal\)' cmd/djtools-app/enrich_view.go cmd/djtools-app/token*.go`
Expected: only the folder-dialog line; no line that logs `token`, `v.token` or the editor's text.

- [ ] **Step 10: Look at it, with a made-up token**

Run the app (`make run`) without `DISCOGS_TOKEN`. With the made-up value `not-a-real-token`, check and report what you saw:
- The token field shows dots, not the text typed.
- Save token: the row changes to "saved in the Keychain" and the field is gone.
- Quit and start again: the row still says saved (macOS may ask to allow access to the Keychain item).
- Remove: the field comes back.
- `security find-generic-password -s "djtools: Discogs token"` finds the item after Save and does not after Remove. Do not pass `-w` or `-g`: they print the secret.

Do **not** press Look up: a made-up token is rejected by Discogs, and lookups against the real library are the user's to run. If the Keychain prompts cannot be answered in your environment, say so and leave this step to the user.

- [ ] **Step 11: Commit**

```bash
git add cmd/djtools-app
git commit -m "Keep the app's Discogs token in the macOS Keychain, with a field to save and remove it"
```

---

### Task 8: Documentation

**Files:**
- Modify: `README.md`, `docs/superpowers/specs/2026-12-08-djtools-app-enrich-design.md`, this plan

- [ ] **Step 1: README**

Read the README's section on the desktop app (`grep -n -i 'djtools-app\|desktop' README.md`). Add an "Enrich" subsection beside the ones for Prune and MP3 Rename, in the same style and length, saying:

- What the screen does: looks tracks up at Discogs, lists strong and medium matches, writes the ticked ones to the MP3 files after a confirmation; rekordbox is not changed and its tags must be reloaded there.
- The inputs: the library and music folder come from the Rekordbox Prune screen; an optional folder; genre, label, year; the limit, which counts tracks with an update proposed.
- The list: strong matches start ticked, medium ones do not; a genre with a `▾` moves to the next style when clicked; a row that cannot be written says why.
- The token: from `DISCOGS_TOKEN` when set, otherwise pasted once and kept in the macOS Keychain; on other systems only the variable.
- That the app and `dj enrich` share the lookup cache beside the XML.

- [ ] **Step 2: Spec**

In the spec's "Unconfirmed" section, replace the Keychain point with what was built: the Security framework called through cgo, no new dependency, the item's service name. Leave the other two points, each with what was and was not checked.

- [ ] **Step 3: This plan**

Append a section "As built" listing every place the code differs from this plan and why.

- [ ] **Step 4: Check and commit**

Run: `grep -rnE '/Users/[a-z]' README.md docs/superpowers/specs/2026-12-08-djtools-app-enrich-design.md docs/superpowers/plans/2026-12-08-djtools-app-enrich.md cmd/djtools-app internal/enrich`
Expected: no output except this plan's own line showing that command.

```bash
git add README.md docs
git commit -m "Document the app's Enrich screen"
```

---

## What no task can check

These need the user, with the real library and a real token:

- A real lookup run from the app, and its progress line and Stop button.
- A real write from the app, and rekordbox showing the new tags after a reload.
- The Keychain prompt on an ad hoc signed build: macOS ties access to the app's signature, so a rebuilt app may ask again.
- The list with several hundred rows (limit 0).
- The screen in the light and the dark theme.

## As built (2026-12-08)

- **Tasks 1 and 2 are one commit**, as are Tasks 5 and 6: the code of each pair
  was written together. Build and tests passed at each commit.
- **`noteNoneUnderMusic` stays**: `reviewRun` calls it too. It now ends in the new
  `noteNoneUnder`, which `lookupRun` calls with the selection's counts.
- **The Keychain C functions return `int`**, and two small C functions give the
  values of `errSecSuccess` and `errSecItemNotFound`, so the Go side compares
  plain ints instead of cgo's enum constants.
- **`writeSummary` names a failed file by its base name**: `ApplyResult` holds
  whole paths, which would crowd the status line.
- **Removing a rejected token also clears the error**, as saving a new one does.
- **A test was added that the plan does not have**:
  `TestEnrichScreenDrawsInEveryPhase` lays the screen out without a window in
  every phase, and `TestEnrichStatusNeverShowsTheToken` checks the status lines.
- **Not done: the two "look at it" steps** (Task 5 step 8, Task 7 step 10). The
  app was built and its screen drawn in tests, but it was not started and looked
  at, and no Keychain item was saved, read or removed.

## After the review (2026-12-08)

An independent review of the branch found no defect in the write path or the
shutdown handling. What it found, and what was done:

- **A saved token could be brought back with undo and copied.** Emptying the
  field left the token in its undo history. The field is now replaced by a new
  one on every save, whether it works or not.
- **A failed save could lose the stored token.** The Keychain item was deleted
  and then added. It is now changed in place (`SecItemUpdate`) and added only
  when there is none.
- **A failed save was hidden behind "Discogs rejected the token".** What the
  store says now comes first in the status line.
- **Keychain writes ran on the UI goroutine**, and the Keychain was read when
  the app started. Saving and removing now run off it, like reading, and the
  token is read when the Enrich screen is first shown.
- **Changing an input cleared a rejection.** A rejected token now stays
  rejected until it is replaced or removed.
- **A style listed twice made the style button stick.** `specificStyles` now
  keeps each style once; this also tidies the command's ALSO column.
- **Tick boxes vanished behind the confirmation and while writing.** They are
  now drawn disabled.
- **Every row's widgets were asked for events each frame.** Only the rows on
  screen are asked.
- **Stop reasons and cache errors were shown raw.** They go through
  `enrich.Printable`.
- **Tests:** the status and summary texts the tests look for are constants now;
  a test that could not fail was replaced by tests of saving and removing the
  token, of the settings never holding it, and of a stopped lookup saving its
  cache.

Left as they are:

- **The cache steps exist twice**: `Run` loads, checks and saves the cache for
  the command, and `Lookup` does the same for the app. The spec's one shared
  function is `SelectFrom` plus `Selection.Plan`; the cache around them is not
  shared.
- **The command's last progress line** now comes after the pass that checks
  each entry's file, not before. What is printed is the same.
- **Token bytes are not zeroed** before they are freed in the cgo code; the Go
  string holding the token lives on in any case.
- **No test drives the screen's event handling** (`update`): Gio events are not
  simulated. The row and widget lists are covered by the draw test only.

## Added after first use was discussed (2026-12-08)

- **Styles as buttons.** `enrichState.nextStyle` and the one cycling button are
  gone. A row keeps the styles its release offered in their first order
  (`enrichRow.styles`), each is a button, and `setStyle` takes the one clicked
  through `Entry.WithStyle`, which still refuses anything that was not offered.
- **Play.** `player.go` is the interface; `player_darwin.go` plays through
  AVAudioPlayer, `player_other.go` has none. Tried once by hand on a short system
  sound: it started, reported playing, stopped, and reported the end. Not tried
  on an MP3 from the library, and not listened to.
