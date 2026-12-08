package main

import (
	"encoding/json"
	"errors"
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/aronbirkir/djtools/internal/enrich"
)

// fakePlayer is a player that plays nothing and remembers what it was asked.
type fakePlayer struct {
	path    string // what is playing; "" when nothing is
	err     error  // every Play fails with this
	skipped float64
}

func (p *fakePlayer) Available() bool { return true }
func (p *fakePlayer) Play(path string) error {
	if p.err != nil {
		return p.err
	}
	p.path = path
	return nil
}
func (p *fakePlayer) Stop()          { p.path = "" }
func (p *fakePlayer) Skip(s float64) { p.skipped += s }
func (p *fakePlayer) Playing() bool  { return p.path != "" }

func testEnrichView() *enrichView {
	return &enrichView{
		paths:  func() (string, string) { return "/d/rekordbox.xml", "/d/music" },
		store:  &memoryStore{},
		player: &fakePlayer{},
		list:   widget.List{List: layout.List{Axis: layout.Vertical}},
	}
}

func TestPlayStartsStopsAndFollowsTheList(t *testing.T) {
	v := testEnrichView()
	pl := v.player.(*fakePlayer)
	v.state.lookupDone(lookedResult(), nil)
	v.resetRows()

	v.togglePlay(0)
	if pl.path != pathStrong || !v.isPlaying(pathStrong) || v.isPlaying(pathMedium) {
		t.Fatalf("after Play on the first row %q is playing", pl.path)
	}
	// Another row takes over; the same row again stops.
	v.togglePlay(1)
	if pl.path != pathMedium || v.isPlaying(pathStrong) {
		t.Errorf("after Play on the second row %q is playing", pl.path)
	}
	v.togglePlay(1)
	if pl.path != "" || v.playing != "" {
		t.Errorf("Play on the playing row did not stop it: %q", pl.path)
	}
	// A file that played to its end is no longer the one playing.
	v.togglePlay(0)
	pl.path = ""
	if v.isPlaying(pathStrong) || v.playing != "" {
		t.Error("a file that ended still counts as playing")
	}
	// A row that leaves the list takes its sound with it.
	v.togglePlay(0)
	v.state.askConfirm()
	v.state.startWrite()
	v.state.writeDone(&enrich.ApplyResult{Written: 1}, map[string]bool{pathStrong: true}, false)
	v.resetRows()
	if pl.path != "" || v.playing != "" {
		t.Errorf("the written row's file is still playing: %q", pl.path)
	}
}

func TestAFileThatCannotBePlayedSaysSo(t *testing.T) {
	v := testEnrichView()
	boom := errors.New("no such codec")
	v.player.(*fakePlayer).err = boom
	v.state.lookupDone(lookedResult(), nil)
	v.resetRows()
	v.togglePlay(0)
	if msg, c := v.status(); !strings.Contains(msg, boom.Error()) || c != pal.Error || v.playing != "" {
		t.Errorf("status = %q, playing %q", msg, v.playing)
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
	v.togglePlay(0)
	draw(v)
	v.state.setStyle(0, v.state.rows[0].styles[1])
	draw(v)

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
	if msg, c := v.status(); !strings.Contains(msg, msgReloadTags) || c != pal.Success {
		t.Errorf("after a clean write the status is %q in %v", msg, c)
	}

	v.state.lookupDone(&enrich.LookupResult{}, enrich.ErrUnauthorized)
	v.resetRows()
	draw(v)
	if msg, c := v.status(); msg == "" || c != pal.Error {
		t.Errorf("a rejected token gives the status %q in %v", msg, c)
	}
}

// A save that fails must say so, also when the screen is showing that
// Discogs rejected the token: that is when a new one is pasted.
func TestAFailedTokenSaveIsShownAndKeepsTheOldToken(t *testing.T) {
	const old, pasted = "old-token", "new-token"
	v := testEnrichView()
	v.token = old
	v.state.lookupDone(&enrich.LookupResult{}, enrich.ErrUnauthorized)
	boom := errors.New("the keychain is locked")
	v.tokenSaved(pasted, boom)
	if msg, c := v.status(); !strings.Contains(msg, boom.Error()) || c != pal.Error {
		t.Errorf("status after a failed save = %q", msg)
	}
	if v.token != old || !v.state.tokenRejected {
		t.Errorf("a failed save changed the token in use, or cleared the rejection")
	}
	v.tokenSaved(pasted, nil)
	if v.token != pasted || v.tokenFromEnv || v.tokenMsg != "" || v.state.tokenRejected {
		t.Errorf("after a save: from env %v, message %q, rejected %v", v.tokenFromEnv, v.tokenMsg, v.state.tokenRejected)
	}
	v.tokenRemoved(boom)
	if v.token != pasted || v.tokenMsg != boom.Error() {
		t.Errorf("a failed removal dropped the token or said nothing: %q", v.tokenMsg)
	}
	v.tokenRemoved(nil)
	if v.token != "" || v.tokenMsg != "" {
		t.Errorf("after a removal the token is still in use, or a message is left: %q", v.tokenMsg)
	}
}

// What was pasted must not stay in the field, nor in its undo history: the
// field is replaced by a new one, not emptied.
func TestSaveTokenLeavesNothingInTheField(t *testing.T) {
	v := testEnrichView()
	v.tokenEd = newTokenEditor()
	before := &v.tokenEd
	v.tokenEd.SetText("two words")
	typed := v.tokenEd.Len()
	v.saveToken() // not a token: refused before anything is stored
	if v.tokenEd.Text() != "" || v.tokenMsg == "" || before.Len() == typed {
		t.Errorf("after a refused paste the field holds %d characters, message %q", v.tokenEd.Len(), v.tokenMsg)
	}
	if v.tokenEd.Mask == 0 {
		t.Error("the new field does not hide what is typed")
	}
	if v.store.(*memoryStore).token != "" {
		t.Error("a refused paste was stored")
	}
}

func TestTheTokenIsNotInTheSavedSettings(t *testing.T) {
	const token = "s3cr3t-token-value"
	v := testEnrichView()
	v.token = token
	var cfg Config
	v.fillConfig(&cfg)
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), token) {
		t.Errorf("the settings hold the token: %s", data)
	}
}
