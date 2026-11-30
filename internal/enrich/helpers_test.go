package enrich

import "context"

// fakeSource answers lookups from a map and counts the calls it gets.
type fakeSource struct {
	name    string
	results map[Query][]Candidate
	err     error           // every lookup fails with this
	failing map[Query]error // these lookups fail
	before  func(q Query)   // called at the start of every lookup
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
	if f.before != nil {
		f.before(q)
	}
	if f.err != nil {
		return nil, f.err
	}
	if err := f.failing[q]; err != nil {
		return nil, err
	}
	return f.results[q], nil
}
