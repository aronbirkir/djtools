package main

import (
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/aronbirkir/djtools/internal/enrich"
)

func testEnrichView() *enrichView {
	return &enrichView{
		paths: func() (string, string) { return "/d/rekordbox.xml", "/d/music" },
		store: &memoryStore{},
		list:  widget.List{List: layout.List{Axis: layout.Vertical}},
	}
}

// TestEnrichScreenDrawsInEveryPhase lays the screen out without a window, in
// each state it can be in: a row widget missing for a row, or a nil plan
// read, would panic here instead of in the app.
func TestEnrichScreenDrawsInEveryPhase(t *testing.T) {
	th := newTheme()
	applyTheme(th, ThemeLight, false)
	draw := func(v *enrichView) {
		gtx := layout.Context{
			Ops:         new(op.Ops),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1100, 760)),
		}
		v.Layout(gtx, th)
		v.layoutModal(gtx, th)
	}

	v := testEnrichView()
	draw(v) // nothing looked up, no token

	v.token = "t"
	v.state.startLookup()
	draw(v)
	v.progress.Store(&enrich.Progress{Done: 1, Total: 2, Track: "a - b"})
	draw(v)

	v.state.lookupDone(lookedResult(), nil)
	v.resetRows()
	for v.tab = range v.tabs {
		draw(v)
	}
	v.tab = tabMatches

	v.state.askConfirm()
	draw(v)
	entries, ok := v.state.startWrite()
	if !ok {
		t.Fatal("no write to draw")
	}
	v.writeTotal = len(entries)
	draw(v)

	res := &enrich.ApplyResult{Written: 1}
	v.state.writeDone(res, map[string]bool{pathStrong: true}, false)
	v.resetRows()
	draw(v)
	if msg, c := v.status(); !strings.Contains(msg, "rekordbox") || c != pal.Success {
		t.Errorf("after a clean write the status is %q in %v", msg, c)
	}

	v.state.lookupDone(&enrich.LookupResult{}, enrich.ErrUnauthorized)
	v.resetRows()
	draw(v)
	if msg, c := v.status(); msg == "" || c != pal.Error {
		t.Errorf("a rejected token gives the status %q in %v", msg, c)
	}
}

// TestEnrichStatusNeverShowsTheToken covers every status line the screen can
// show with a token in use.
func TestEnrichStatusNeverShowsTheToken(t *testing.T) {
	const token = "s3cr3t-token-value"
	v := testEnrichView()
	v.token = token
	check := func(when string) {
		t.Helper()
		if msg, _ := v.status(); strings.Contains(msg, token) {
			t.Errorf("%s: the status shows the token: %q", when, msg)
		}
	}
	check("idle")
	v.state.startLookup()
	check("looking up")
	v.state.lookupDone(&enrich.LookupResult{}, enrich.ErrUnauthorized)
	check("rejected")
	v.state.lookupDone(lookedResult(), nil)
	check("looked up")
}
