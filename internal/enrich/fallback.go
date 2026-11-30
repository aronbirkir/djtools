package enrich

import (
	"context"
	"strings"
)

// fallbackNameSeparator joins the source names in a Fallback's own name.
const fallbackNameSeparator = "+"

// Fallback asks each source in turn and stops at the first answer with a
// usable match: one Rank puts in the strong or medium band, which is what Build
// goes on to use. A later source is asked only when the one before answered and
// had nothing usable (no candidates, or only weak ones).
//
// An error from any source is returned as it is and ends the lookup: a source
// that is failing is not covered for by the next one. That keeps
// ErrUnauthorized and ErrCacheWrite stopping the run, lets Build count a source
// that is down as failed lookups, and leaves the track to be retried.
//
// When no source has a usable match, the candidates of all of them are
// returned together, so the caller can still report how weak the best was.
type Fallback struct{ Sources []Source }

// Name names every source in the chain. It is not the first source's name, so
// a Cached wrapped around a Fallback cannot file answers under that name; wrap
// each source in its own Cached instead.
func (f Fallback) Name() string {
	names := make([]string, len(f.Sources))
	for i, s := range f.Sources {
		names[i] = s.Name()
	}
	return strings.Join(names, fallbackNameSeparator)
}

func (f Fallback) Lookup(ctx context.Context, q Query) ([]Candidate, error) {
	var unusable []Candidate
	for _, s := range f.Sources {
		cands, err := s.Lookup(ctx, q)
		if err != nil {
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
