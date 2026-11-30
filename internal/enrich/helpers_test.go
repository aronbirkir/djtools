package enrich

import "context"

// fakeSource answers lookups from a map and counts the calls it gets.
type fakeSource struct {
	name    string
	results map[Query][]Candidate
	err     error
	calls   int
}

func (f *fakeSource) Name() string {
	if f.name == "" {
		return "fake"
	}
	return f.name
}

func (f *fakeSource) Lookup(_ context.Context, q Query) ([]Candidate, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.results[q], nil
}
