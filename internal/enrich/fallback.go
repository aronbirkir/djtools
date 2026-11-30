package enrich

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// fallbackNameSeparator joins the source names in a Fallback's own name.
const fallbackNameSeparator = "+"

// maxFallbackFailures is how many lookups in a row a source after the first
// may fail before a Fallback stops asking it. A slow or unreachable source
// costs its whole timeout each time, so it is not given many.
const maxFallbackFailures = 2

// maxReasonRunes caps how much of an error's text goes into a SwitchOff's
// Reason.
const maxReasonRunes = 300

// SwitchOff is a source a Fallback stopped asking, and why.
type SwitchOff struct {
	Source string
	// Reason is safe to print on one line: ErrThrottled's text, or the count
	// of failures and the last one's error.
	Reason string
}

// Fallback asks each source in turn and stops at the first answer with a
// usable match: one Rank puts in the strong or medium band, which is what Build
// goes on to use. A later source is asked only when the one before answered and
// had nothing usable (no candidates, or only weak ones).
//
// An error from the first source is returned as it is and ends the lookup: the
// first source is the one the run depends on, and when it is failing the next
// one does not cover for it. That lets Build count a first source that is down
// as failed lookups, stops the run on its ErrThrottled, and leaves the track to
// be retried.
//
// A source after the first is optional help, and must not cost the run what
// the first can still give. When it fails, the lookup is answered as if it had
// not been in the chain: with the candidates of the other sources, pooled as
// on the no-usable-match path. Nothing is cached for it, so the next run asks
// it again for that track. It is switched off, meaning it is not asked again
// by this Fallback, when it returns ErrThrottled (the next lookup would meet
// the same wall after the same waits), or when maxFallbackFailures of its
// lookups in a row fail in any other way (a timeout, a network error, a
// response it cannot read); an answer from it, a cached one included, starts
// that count again. Three errors are never absorbed and end the lookup
// whichever source they come from: ErrUnauthorized, ErrCacheWrite, and the
// run's own cancellation.
//
// When no source has a usable match, the candidates of all of them are
// returned together, so the caller can still report how weak the best was.
//
// A Fallback remembers what it switched off, so use it through a pointer. It
// is not safe for concurrent use; lookups run one at a time.
type Fallback struct {
	Sources []Source
	notify  func(SwitchOff)
	off     map[int]string // why each switched-off source, by index, was
	failed  map[int]int    // failures in a row, by index into Sources
}

// OnSwitchOff sets a function to be called at the moment a source is switched
// off, so the user can be told while the run goes on.
func (f *Fallback) OnSwitchOff(notify func(SwitchOff)) { f.notify = notify }

// Name names every source in the chain. It is not the first source's name, so
// a Cached wrapped around a Fallback cannot file answers under that name; wrap
// each source in its own Cached instead.
func (f *Fallback) Name() string {
	names := make([]string, len(f.Sources))
	for i, s := range f.Sources {
		names[i] = s.Name()
	}
	return strings.Join(names, fallbackNameSeparator)
}

// Pacing is that of every source in the chain that is paced, in chain order.
func (f *Fallback) Pacing() []Pacing {
	var all []Pacing
	for _, s := range f.Sources {
		if p, ok := s.(paced); ok {
			all = append(all, p.Pacing()...)
		}
	}
	return all
}

// SwitchedOff lists, in chain order, the sources this Fallback stopped asking.
func (f *Fallback) SwitchedOff() []SwitchOff {
	var off []SwitchOff
	for i, s := range f.Sources {
		if reason, ok := f.off[i]; ok {
			off = append(off, SwitchOff{Source: s.Name(), Reason: reason})
		}
	}
	return off
}

// switchOff stops asking source i and tells whoever is listening.
func (f *Fallback) switchOff(i int, reason string) {
	if f.off == nil {
		f.off = map[int]string{}
	}
	f.off[i] = reason
	if f.notify != nil {
		f.notify(SwitchOff{Source: f.Sources[i].Name(), Reason: reason})
	}
}

func (f *Fallback) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	var unusable []Candidate
	for i, s := range f.Sources {
		if _, off := f.off[i]; off {
			continue
		}
		cands, err := s.Lookup(ctx, q)
		if err != nil {
			if i == 0 || stopsTheRun(ctx, err) {
				return nil, err
			}
			f.failedLookup(i, err)
			continue
		}
		delete(f.failed, i)
		if usable(q, cands) {
			return cands, nil
		}
		// Appending copies: cands may be a slice the cache holds.
		unusable = append(unusable, cands...)
	}
	return unusable, nil
}

// stopsTheRun reports whether err is one no source's failure may be taken
// for: the credentials were rejected, the cache cannot be written, or the run
// is being cancelled. The run's context is asked as well as the error, because
// a request cut short by a cancellation need not say so. A request that timed
// out is none of these: its error is a deadline's, not a cancellation's.
func stopsTheRun(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) ||
		errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrCacheWrite)
}

// failedLookup notes that source i, one after the first, failed a lookup with
// err, and switches it off when that is one failure too many.
func (f *Fallback) failedLookup(i int, err error) {
	if errors.Is(err, ErrThrottled) {
		f.switchOff(i, ErrThrottled.Error())
		return
	}
	if f.failed == nil {
		f.failed = map[int]int{}
	}
	f.failed[i]++
	if n := f.failed[i]; n >= maxFallbackFailures {
		f.switchOff(i, fmt.Sprintf("%d lookups in a row failed, the last with: %s", n, printable(err.Error())))
	}
}

// printable makes an error's text safe to print on one line and cuts it to
// maxReasonRunes. The sources keep credentials out of their errors themselves
// (see fetcher.get); nothing is known of them here.
func printable(s string) string {
	return truncate(strings.Join(strings.Fields(cell(s)), " "), maxReasonRunes)
}

// usable reports whether cands hold a match Build would act on: one that is
// not weak and, when q names a remix or another version, is a release of that
// version and not the original (Match.OtherVersion).
func usable(q Query, cands []Candidate) bool {
	m, ok := Rank(q, cands)
	return ok && m.Band != BandWeak && !m.OtherVersion
}
