package enrich

import (
	"context"
	"errors"
	"strings"
)

// fallbackNameSeparator joins the source names in a Fallback's own name.
const fallbackNameSeparator = "+"

// Fallback asks each source in turn and stops at the first answer with a
// usable match: one Rank puts in the strong or medium band, which is what Build
// goes on to use. A later source is asked only when the one before answered and
// had nothing usable (no candidates, or only weak ones).
//
// An error from a source is returned as it is and ends the lookup: a source
// that is failing is not covered for by the next one. That keeps
// ErrUnauthorized and ErrCacheWrite stopping the run, lets Build count a source
// that is down as failed lookups, and leaves the track to be retried.
//
// The one exception is ErrThrottled from a source after the first. The first
// source is the one the run depends on, and its ErrThrottled stops the run. A
// later source is optional help, and being busy must not cost the run what the
// first source can still give: that source is switched off, meaning it is not
// asked again by this Fallback, and the lookup is answered as if it had not
// been in the chain. Nothing is cached for it, so the next run asks it again.
//
// When no source has a usable match, the candidates of all of them are
// returned together, so the caller can still report how weak the best was.
//
// A Fallback remembers what it switched off, so use it through a pointer. It
// is not safe for concurrent use; lookups run one at a time.
type Fallback struct {
	Sources []Source
	off     map[int]bool // indexes into Sources of those switched off
}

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

// SwitchedOff names, in chain order, the sources this Fallback stopped asking
// because they stayed throttled.
func (f *Fallback) SwitchedOff() []string {
	var names []string
	for i, s := range f.Sources {
		if f.off[i] {
			names = append(names, s.Name())
		}
	}
	return names
}

func (f *Fallback) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	var unusable []Candidate
	for i, s := range f.Sources {
		if f.off[i] {
			continue
		}
		cands, err := s.Lookup(ctx, q)
		if err != nil {
			if i > 0 && errors.Is(err, ErrThrottled) {
				if f.off == nil {
					f.off = map[int]bool{}
				}
				f.off[i] = true
				continue
			}
			return nil, err
		}
		if usable(q, cands) {
			return cands, nil
		}
		// Appending copies: cands may be a slice the cache holds.
		unusable = append(unusable, cands...)
	}
	return unusable, nil
}

// usable reports whether cands hold a match Build would act on.
func usable(q Query, cands []Candidate) bool {
	m, ok := Rank(q, cands)
	return ok && m.Band != BandWeak
}
