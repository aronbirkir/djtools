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
	"strings"
	"time"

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

// Flag names that tests and messages refer to.
const (
	flagMusicBrainz = "musicbrainz"
	flagVerbose     = "verbose"
	flagFields      = "fields"
)

type config struct {
	xmlPath, musicDir, folder string
	cache                     string // the --cache flag; "" means next to the XML
	limit                     int
	dryRun, yes               bool
	musicBrainz               bool     // ask MusicBrainz too
	verbose                   bool     // a progress line for every track
	fields                    FieldSet // the fields to work on (--fields)
}

// parseFlags reads the command line. When ok is false the run ends here with
// code: a usage error, or --help.
func parseFlags(args []string, stderr io.Writer) (cfg config, code int, ok bool) {
	fs := flag.NewFlagSet("enrich", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.xmlPath, "xml", "rekordbox.xml", "rekordbox XML export")
	fs.StringVar(&cfg.musicDir, "music", "music", "music folder")
	fs.StringVar(&cfg.folder, "folder", "", "only tracks under this folder")
	fs.IntVar(&cfg.limit, "limit", 0, "look at no more than this many tracks; counts the tracks selected from the XML, before their files are read (0 means all)")
	fs.BoolVar(&cfg.dryRun, "dry-run", false, "show the plan, change nothing")
	fs.BoolVar(&cfg.yes, "yes", false, "skip the confirmation prompt")
	fs.BoolVar(&cfg.musicBrainz, flagMusicBrainz, false, "also ask MusicBrainz when Discogs has no usable match; it currently supplies only a year and can be slow")
	fs.BoolVar(&cfg.verbose, flagVerbose, false, "print a progress line for every track, not only for those that are looked up")
	fields := fs.String(flagFields, strings.Join(fieldNames, ","),
		"the fields to work on, a comma-separated `list` of "+AllFields().String()+
			": a track is looked up only when one of them is generic or missing, and only they are proposed; for genres alone, --"+flagFields+" "+fieldGenre)
	fs.StringVar(&cfg.cache, "cache", "", "lookup cache `file` (default "+cacheFileName+" next to the --xml file)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: dj enrich [flags]")
		fmt.Fprintf(stderr, "looks tracks up on Discogs; with --%s, also on MusicBrainz when Discogs has no usable match\n", flagMusicBrainz)
		fmt.Fprintf(stderr, "needs a Discogs personal token in $%s\n", TokenEnv)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, exitOK, false
		}
		return cfg, exitStopped, false
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return cfg, exitStopped, false
	}
	var err error
	if cfg.fields, err = parseFields(*fields); err != nil {
		fmt.Fprintf(stderr, "dj enrich: --%s: %v\n", flagFields, err)
		return cfg, exitStopped, false
	}
	return cfg, exitOK, true
}

// Run executes the enrich subcommand and returns a process exit code.
func Run(args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	cfg, code, ok := parseFlags(args, stderr)
	if !ok {
		return code
	}

	token := os.Getenv(TokenEnv)
	if token == "" {
		fmt.Fprintf(stderr, "dj enrich: %s is not set; create a token at discogs.com/settings/developers\n", TokenEnv)
		return exitStopped
	}
	cache, err := LoadCache(cachePath(cfg.cache, cfg.xmlPath))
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

	src := realSources(token, cache, cfg.musicBrainz)
	code = execute(ctx, cfg, src, stdout, stderr, stdin)
	if err := cache.Save(); err != nil {
		fmt.Fprintf(stderr, "dj enrich: saving the cache: %v\n", err)
		if code == exitOK {
			code = exitPartial
		}
	}
	return code
}

// realSources is what Run looks tracks up with: the real Discogs alone, or,
// when musicBrainz is set (--musicbrainz), the real Discogs and then the real
// MusicBrainz. Either way the sources are chained and cached by lookupSource.
// MusicBrainz is asked for, not the default: its recording search gives no
// genres and no label, only a year, and in the first real run it took 11 to 20
// seconds and more to answer.
func realSources(token string, cache *Cache, musicBrainz bool) *Fallback {
	if !musicBrainz {
		return lookupSource(NewDiscogs(token, ""), nil, cache)
	}
	return lookupSource(NewDiscogs(token, ""), NewMusicBrainz(""), cache)
}

// lookupSource is the chain a run asks: primary first, then fallback when
// primary has no usable match. A nil fallback leaves primary alone in the
// chain, which then has primary's name. Each is cached by itself, under its
// own name, inside the chain. So a primary match never reaches fallback, a
// cached primary no-match is not asked again, and an answer from fallback is
// never stored as primary's: when primary fails nothing of it is cached and
// the next run asks it again. A fallback that stays throttled or keeps failing
// is switched off for the rest of the run (see Fallback) instead of stopping
// it or failing lookups.
func lookupSource(primary, fallback Source, cache *Cache) *Fallback {
	chain := &Fallback{Sources: []Source{&Cached{Inner: primary, Cache: cache, SaveEvery: saveEvery}}}
	if fallback != nil {
		chain.Sources = append(chain.Sources, &Cached{Inner: fallback, Cache: cache, SaveEvery: saveEvery})
	}
	return chain
}

// What execute tells the user when it stops early.
const (
	// execute runs before Run saves the cache, so neither message may claim
	// the lookups are saved already.
	msgInterrupted = "interrupted; saving the lookups so far"
	msgThrottled   = "try again later (the lookups so far are cached)"
	msgNoWrites    = "writing tags is not available yet; re-run with --dry-run"
	// A switched-off source is reported as "<name> <msgSwitchedOff>: <why>;
	// <msgRetriedNextRun>".
	msgSwitchedOff    = "is not asked again in this run"
	msgRetriedNextRun = "nothing was cached for the tracks it would have answered; they will be retried on the next run"
)

// Progress goes to stderr, each line starting with progressIndent; the lines
// that start "dj enrich:" are the ones that say something went wrong.
const (
	progressIndent = "  "
	// msgPaced opens the note on how fast lookups can go.
	msgPaced = "lookups are paced"
	// msgFields opens the list of fields the run works on, in the first line
	// of stdout.
	msgFields = "fields"
	// msgNoLookup follows the number of tracks dealt with without a lookup.
	msgNoLookup = "needed no lookup"
	// msgPace follows a source's name in the pace note and takes its interval;
	// msgPerTrack comes straight after, for a source that may make more than
	// one request for a track, and takes how many.
	msgPace     = "at about one every %v"
	msgPerTrack = " and up to %d for one track"
)

// Pacing is how far apart a source spaces its requests.
type Pacing struct {
	Source   string
	Interval time.Duration
	// PerTrack is the most requests one track can take: a source tries an
	// artist and a title in more than one form, and Discogs searches more than
	// one type. 0 or 1 means one.
	PerTrack int
}

// paced is a source that spaces its requests, or holds sources that do.
type paced interface {
	Pacing() []Pacing
}

// paceNote is one line on what to expect of the sources src asks, or "" when
// none of them is paced.
func paceNote(src Source) string {
	p, ok := src.(paced)
	if !ok {
		return ""
	}
	var parts []string
	for _, pace := range p.Pacing() {
		if pace.Interval > 0 {
			part := cell(pace.Source) + " " + fmt.Sprintf(msgPace, pace.Interval)
			if pace.PerTrack > 1 {
				part += fmt.Sprintf(msgPerTrack, pace.PerTrack)
			}
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return progressIndent + msgPaced + ": " + strings.Join(parts, ", ") + "; answers already in the cache come at once"
}

// progressLine is the line for one track: "  12/50  Artist - Title: strong
// (discogs)". The track and the status come from tags and errors, so both go
// through cell, and the track is cut like the table's TRACK column.
func progressLine(p Progress) string {
	return fmt.Sprintf("%s%d/%d%s%s: %s", progressIndent, p.Done, p.Total, progressIndent,
		truncate(cell(p.Track), maxTrackWidth), cell(p.Status))
}

// progressPrinter writes a line for each track as Build reports it. A track
// that needed no lookup (complete, unreadable, nothing to search for) gets no
// line of its own unless verbose is set: such tracks pass in an instant and
// would bury the lookups. They are counted instead, and the count is added to
// the next line printed, so a jump in the numbers explains itself.
type progressPrinter struct {
	w        io.Writer
	verbose  bool
	noLookup int      // tracks so far that needed no lookup
	said     int      // noLookup as it was last printed
	last     Progress // the latest track reported
}

func (pp *progressPrinter) track(p Progress) {
	pp.last = p
	if !p.LookedUp {
		pp.noLookup++
		if !pp.verbose {
			return
		}
	}
	line := progressLine(p)
	if note := pp.countNote(); note != "" {
		line += progressIndent + note
	}
	fmt.Fprintln(pp.w, line)
}

// countNote is the count of tracks that needed no lookup, when it has grown
// since it was last printed and those tracks had no lines of their own.
func (pp *progressPrinter) countNote() string {
	if pp.verbose || pp.noLookup == pp.said {
		return ""
	}
	pp.said = pp.noLookup
	return fmt.Sprintf("[%d %s]", pp.noLookup, msgNoLookup)
}

// finish prints the count once more when the run ended on tracks that needed
// no lookup, so the last line reaches the last track.
func (pp *progressPrinter) finish() {
	if note := pp.countNote(); note != "" {
		fmt.Fprintf(pp.w, "%s%d/%d%s%s\n", progressIndent, pp.last.Done, pp.last.Total, progressIndent, note)
	}
}

// switcher is a source that may stop asking some of its sources during a run,
// as a Fallback does.
type switcher interface {
	SwitchedOff() []SwitchOff
	OnSwitchOff(func(SwitchOff))
}

// reportSwitchOff says on one line that a source is not asked any more, and
// why.
func reportSwitchOff(stderr io.Writer, off SwitchOff) {
	fmt.Fprintf(stderr, "dj enrich: %s %s: %s; %s\n", cell(off.Source), msgSwitchedOff, cell(off.Reason), msgRetriedNextRun)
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

	tracks := Select(coll, musicDir, rekordbox.CurrentHost(), folder, cfg.fields)
	if cfg.limit > 0 && len(tracks) > cfg.limit {
		tracks = tracks[:cfg.limit]
	}
	fmt.Fprintf(stdout, "%d tracks to look up (%s: %s)\n", len(tracks), msgFields, cfg.fields)

	// Said as it happens: the summary may be a long way off.
	sw, _ := src.(switcher)
	if sw != nil {
		sw.OnSwitchOff(func(off SwitchOff) { reportSwitchOff(stderr, off) })
	}
	if note := paceNote(src); note != "" && len(tracks) > 0 {
		fmt.Fprintln(stderr, note)
	}
	printer := &progressPrinter{w: stderr, verbose: cfg.verbose}
	plan, err := Build(ctx, tracks, src, cfg.fields, printer.track)
	printer.finish()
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
	// And once more where it will be read with the plan.
	if sw != nil {
		for _, off := range sw.SwitchedOff() {
			reportSwitchOff(stderr, off)
		}
	}

	fmt.Fprintln(stdout, "\nThis was a dry run. No tags were changed.")
	if len(plan.Failed) > 0 {
		return exitPartial
	}
	return exitOK
}
