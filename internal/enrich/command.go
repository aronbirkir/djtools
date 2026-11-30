package enrich

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/aronbirkir/djtools/internal/rekordbox"
)

// Exit codes, matching dj prune and dj rename.
const (
	exitOK      = 0
	exitStopped = 1 // declined, usage error, missing token, unreadable XML
	exitPartial = 2 // some lookups or writes failed
)

// saveEvery is how many new lookups pass between cache saves, so an
// interrupted run loses at most this many.
const saveEvery = 25

// cacheFileName is the lookup cache's name when --cache is not given. It then
// sits next to the XML, so a rerun from any directory finds it again.
const cacheFileName = "enrich-cache.json"

type config struct {
	xmlPath, musicDir, folder string
	limit                     int
	dryRun, yes               bool
}

// Run executes the enrich subcommand and returns a process exit code.
func Run(args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	fs := flag.NewFlagSet("enrich", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfg config
	fs.StringVar(&cfg.xmlPath, "xml", "rekordbox.xml", "rekordbox XML export")
	fs.StringVar(&cfg.musicDir, "music", "music", "music folder")
	fs.StringVar(&cfg.folder, "folder", "", "only tracks under this folder")
	fs.IntVar(&cfg.limit, "limit", 0, "look at no more than this many tracks; counts the tracks selected from the XML, before their files are read (0 means all)")
	fs.BoolVar(&cfg.dryRun, "dry-run", false, "show the plan, change nothing")
	fs.BoolVar(&cfg.yes, "yes", false, "skip the confirmation prompt")
	cacheFlag := fs.String("cache", "", "lookup cache `file` (default "+cacheFileName+" next to the --xml file)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: dj enrich [flags]")
		fmt.Fprintln(stderr, "looks tracks up on Discogs, and on MusicBrainz when Discogs has no usable match")
		fmt.Fprintf(stderr, "needs a Discogs personal token in $%s\n", TokenEnv)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitStopped
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return exitStopped
	}

	token := os.Getenv(TokenEnv)
	if token == "" {
		fmt.Fprintf(stderr, "dj enrich: %s is not set; create a token at discogs.com/settings/developers\n", TokenEnv)
		return exitStopped
	}
	cache, err := LoadCache(cachePath(*cacheFlag, cfg.xmlPath))
	if err != nil {
		fmt.Fprintf(stderr, "dj enrich: %v\n", err)
		return exitStopped
	}
	// Found out now, not at the first periodic save, saveEvery lookups in.
	if err := cache.CheckWritable(); err != nil {
		fmt.Fprintf(stderr, "dj enrich: %v\n", err)
		return exitStopped
	}
	ctx, stop := interruptContext(context.Background())
	defer stop()

	src := realSources(token, cache)
	code := execute(ctx, cfg, src, stdout, stderr, stdin)
	if err := cache.Save(); err != nil {
		fmt.Fprintf(stderr, "dj enrich: saving the cache: %v\n", err)
		if code == exitOK {
			code = exitPartial
		}
	}
	return code
}

// realSources is what Run looks tracks up with: the real Discogs, then the
// real MusicBrainz, chained and cached by lookupSource.
func realSources(token string, cache *Cache) *Fallback {
	return lookupSource(NewDiscogs(token, ""), NewMusicBrainz(""), cache)
}

// lookupSource is the chain a run asks: primary first, then fallback when
// primary has no usable match. Each is cached by itself, under its own name,
// inside the chain. So a primary match never reaches fallback, a cached primary
// no-match is not asked again, and an answer from fallback is never stored as
// primary's: when primary fails nothing of it is cached and the next run asks
// it again. A fallback that stays throttled is switched off for the rest of the
// run (see Fallback) instead of stopping it.
func lookupSource(primary, fallback Source, cache *Cache) *Fallback {
	return &Fallback{Sources: []Source{
		&Cached{Inner: primary, Cache: cache, SaveEvery: saveEvery},
		&Cached{Inner: fallback, Cache: cache, SaveEvery: saveEvery},
	}}
}

// What execute tells the user when it stops early.
const (
	// execute runs before Run saves the cache, so neither message may claim
	// the lookups are saved already.
	msgInterrupted = "interrupted; saving the lookups so far"
	msgThrottled   = "try again later (the lookups so far are cached)"
	msgNoWrites    = "writing tags is not available yet; re-run with --dry-run"
	// After the name of a source the chain switched off.
	msgSwitchedOff = "kept answering that it is rate-limiting or unavailable and was not asked again; tracks it would have answered will be retried on the next run (nothing was cached for them)"
)

// switcher is a source that may stop asking some of its sources during a run,
// as a Fallback does.
type switcher interface {
	SwitchedOff() []string
}

// reportSwitchedOff says, one line for each, which sources src stopped asking.
func reportSwitchedOff(stderr io.Writer, src Source) {
	if s, ok := src.(switcher); ok {
		for _, name := range s.SwitchedOff() {
			fmt.Fprintf(stderr, "dj enrich: %s %s\n", name, msgSwitchedOff)
		}
	}
}

// interruptContext returns a context that is cancelled by the first Ctrl-C.
// It then stops listening, so that a second Ctrl-C gets the default behaviour
// and kills a run that is slow to wind down.
func interruptContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

// cachePath is the cache file to use: the one asked for, or cacheFileName in
// the XML's folder.
func cachePath(flagValue, xmlPath string) string {
	if flagValue != "" {
		return flagValue
	}
	return filepath.Join(filepath.Dir(xmlPath), cacheFileName)
}

// execute is Run after flags and credentials: it takes the source as a
// parameter so tests can supply a fake.
func execute(ctx context.Context, cfg config, src Source, stdout, stderr io.Writer, stdin io.Reader) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "dj enrich: %v\n", err)
		return exitStopped
	}
	// Refuse before any work: a full lookup run takes about an hour.
	if !cfg.dryRun {
		fmt.Fprintf(stderr, "dj enrich: %s\n", msgNoWrites)
		return exitStopped
	}
	f, err := os.Open(cfg.xmlPath)
	if err != nil {
		return fail(err)
	}
	coll, err := rekordbox.Parse(f)
	f.Close()
	if err != nil {
		return fail(err)
	}
	musicDir, err := filepath.Abs(cfg.musicDir)
	if err != nil {
		return fail(err)
	}
	folder := ""
	if cfg.folder != "" {
		if folder, err = filepath.Abs(cfg.folder); err != nil {
			return fail(err)
		}
	}

	tracks := Select(coll, musicDir, rekordbox.CurrentHost(), folder)
	if cfg.limit > 0 && len(tracks) > cfg.limit {
		tracks = tracks[:cfg.limit]
	}
	fmt.Fprintf(stdout, "%d tracks to look up\n", len(tracks))

	plan, err := Build(ctx, tracks, src, func(done, total int) {
		fmt.Fprintf(stderr, "  %d/%d looked up\n", done, total)
	})
	if err != nil {
		// A run that stops early still shows what it found.
		if plan != nil && len(plan.Entries)+len(plan.Skipped)+len(plan.Failed)+plan.Unchanged > 0 {
			if err := Summary(stdout, plan); err != nil {
				return fail(err)
			}
		}
		switch {
		case errors.Is(err, context.Canceled):
			fmt.Fprintf(stderr, "dj enrich: %s\n", msgInterrupted)
		case errors.Is(err, ErrThrottled):
			fmt.Fprintf(stderr, "dj enrich: stopped: %v; %s\n", err, msgThrottled)
		case errors.Is(err, ErrTooManyFailures):
			fmt.Fprintf(stderr, "dj enrich: stopped: %v; the lookups so far are cached, re-run to retry the failures\n", err)
		case errors.Is(err, ErrCacheWrite):
			fmt.Fprintf(stderr, "dj enrich: stopped: %v; further lookups could not be saved\n", err)
		default:
			return fail(err)
		}
		return exitStopped
	}
	if err := Summary(stdout, plan); err != nil {
		return fail(err)
	}
	reportSwitchedOff(stderr, src)

	fmt.Fprintln(stdout, "\nThis was a dry run. No tags were changed.")
	if len(plan.Failed) > 0 {
		return exitPartial
	}
	return exitOK
}
