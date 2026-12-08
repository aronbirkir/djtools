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

func TestSetStyleTakesAnyOfferedStyleAndNoOther(t *testing.T) {
	s := looked(t)
	offered := lookedResult().Plan.Entries[0].Styles()
	if got := s.rows[0].styles; len(got) != len(offered) || got[0] != offered[0] || got[1] != offered[1] {
		t.Fatalf("the row offers %q, want %q", got, offered)
	}
	s.setStyle(0, offered[1])
	if got := s.rows[0].entry.New.Genre; got != offered[1] {
		t.Errorf("after choosing %q the genre is %q", offered[1], got)
	}
	// The choices stay in the order they came, whatever is chosen.
	if got := s.rows[0].styles; got[0] != offered[0] || got[1] != offered[1] {
		t.Errorf("choosing a style reordered the choices: %q", got)
	}
	s.setStyle(0, offered[0])
	if got := s.rows[0].entry.New.Genre; got != offered[0] {
		t.Errorf("choosing the first again gave %q", got)
	}
	s.setStyle(0, "Polka")
	if got := s.rows[0].entry.New.Genre; got != offered[0] {
		t.Errorf("a style that was not offered was taken: %q", got)
	}
	// The row that would be refused keeps its genre: it cannot be written.
	before := s.rows[2].entry.New.Genre
	s.setStyle(2, before)
	if s.rows[2].entry.New.Genre != before {
		t.Error("a blocked row changed")
	}
	// What is written is what was chosen.
	s.setStyle(0, offered[1])
	if got := s.ticked()[0].New.Genre; got != offered[1] {
		t.Errorf("the entry to write has the genre %q, want %q", got, offered[1])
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
	for stop, want := range map[error]string{
		context.Canceled:          noteStopped,
		enrich.ErrThrottled:       noteThrottled,
		enrich.ErrTooManyFailures: enrich.ErrTooManyFailures.Error(),
	} {
		s := &enrichState{}
		s.startLookup()
		s.lookupDone(lookedResult(), stop)
		if s.phase != enrichLooked || len(s.rows) != 3 || !strings.Contains(s.note, want) {
			t.Errorf("%v: phase %v, %d rows, note %q, want %q in it", stop, s.phase, len(s.rows), s.note, want)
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

func TestWriteSummarySaysWhatWasWrittenAndWhatFailed(t *testing.T) {
	res := &enrich.ApplyResult{Written: 3, Failures: []enrich.Skip{{Name: pathMedium, Path: pathMedium, Reason: enrich.ReasonChanged}}}
	msg, ok := writeSummary(res, true)
	if ok {
		t.Error("a run with a failure is reported as a success")
	}
	for _, want := range []string{"3", enrich.ReasonChanged, msgReloadTags, msgWriteStopped} {
		if !strings.Contains(msg, want) {
			t.Errorf("summary %q lacks %q", msg, want)
		}
	}
	msg, ok = writeSummary(&enrich.ApplyResult{Written: 2}, false)
	if !ok || strings.Contains(msg, msgWriteStopped) || strings.Contains(msg, msgWriteFailed) {
		t.Errorf("a clean run gave %q, %v", msg, ok)
	}
}

// Changing the folder or the limit must not make a rejected token look good
// again: only a new token, or removing it, does.
func TestARejectedTokenStaysRejectedUntilItIsReplaced(t *testing.T) {
	s := &enrichState{}
	s.startLookup()
	s.lookupDone(&enrich.LookupResult{}, enrich.ErrUnauthorized)
	s.inputsChanged()
	if !s.tokenRejected || s.canLookup(true, true) {
		t.Errorf("after an input changed: rejected %v, can look up %v", s.tokenRejected, s.canLookup(true, true))
	}
	s.tokenReplaced()
	if s.tokenRejected || s.phase != enrichIdle || !s.canLookup(true, true) {
		t.Errorf("after a new token: rejected %v, phase %v", s.tokenRejected, s.phase)
	}
}
