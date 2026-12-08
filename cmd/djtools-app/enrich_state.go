package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aronbirkir/djtools/internal/enrich"
)

type enrichPhase int

const (
	enrichIdle enrichPhase = iota
	enrichLooking
	enrichLooked
	enrichConfirming
	enrichWriting
	enrichError
)

// enrichRow is one proposed change on the screen.
type enrichRow struct {
	entry  enrich.Entry
	ticked bool
	// blocked is why this row cannot be written: the write step would refuse
	// its file, or a write of it failed. Such a row has no tick box.
	blocked string
	// styles is what the genre may be: the style proposed and the others the
	// release offered, in the order they came. It does not change when one is
	// chosen, so the choices stay where they are on the screen.
	styles []string
}

// enrichState is the Enrich screen minus its widgets. What may be proposed
// and written is decided in internal/enrich; this decides only what the
// screen lets the user ask for.
type enrichState struct {
	phase enrichPhase
	rows  []enrichRow
	plan  *enrich.Plan
	// note says what the user should know about the last lookups besides the
	// list: why they stopped early, that the cache was not saved, that no
	// track is under the music folder.
	note          string
	err           error
	tokenRejected bool
	lastWrite     *enrich.ApplyResult
	writeStopped  bool
}

func (s *enrichState) busy() bool {
	return s.phase == enrichLooking || s.phase == enrichWriting
}

// inputsChanged discards the list: it was made for other inputs. A token
// that was rejected stays rejected: the inputs have nothing to do with it.
func (s *enrichState) inputsChanged() {
	if s.busy() {
		return
	}
	*s = enrichState{tokenRejected: s.tokenRejected}
}

func (s *enrichState) fail(err error) {
	if s.busy() {
		return
	}
	*s = enrichState{phase: enrichError, err: err, tokenRejected: s.tokenRejected}
}

// tokenReplaced records that the token in use is another one, or none: what
// Discogs said of the old one no longer holds.
func (s *enrichState) tokenReplaced() {
	if s.busy() || !s.tokenRejected {
		return
	}
	*s = enrichState{}
}

func (s *enrichState) canLookup(hasToken, anyField bool) bool {
	return !s.busy() && s.phase != enrichConfirming && hasToken && anyField && !s.tokenRejected
}

func (s *enrichState) startLookup() bool {
	if s.busy() || s.phase == enrichConfirming || s.tokenRejected {
		return false
	}
	*s = enrichState{phase: enrichLooking}
	return true
}

// lookupDone takes what enrich.Lookup returned. A run that stopped early
// still has a plan, which is shown with the reason beside it.
func (s *enrichState) lookupDone(res *enrich.LookupResult, err error) {
	if res == nil || res.Plan == nil {
		if err == nil {
			err = errors.New("the lookups returned nothing")
		}
		*s = enrichState{phase: enrichError, err: err, tokenRejected: errors.Is(err, enrich.ErrUnauthorized)}
		return
	}
	refused := map[string]string{}
	for _, r := range res.Plan.Refused {
		refused[r.Path] = r.Reason
	}
	rows := make([]enrichRow, 0, len(res.Plan.Entries))
	for _, e := range res.Plan.Entries {
		reason := refused[e.Path]
		rows = append(rows, enrichRow{entry: e, blocked: reason, ticked: reason == "" && e.Band == enrich.BandStrong, styles: e.Styles()})
	}
	*s = enrichState{phase: enrichLooked, rows: rows, plan: res.Plan, note: lookupNote(res, err)}
}

// What the screen says of lookups that stopped before the last track.
const (
	noteStopped   = "Stopped. The lookups so far are saved."
	noteThrottled = "Discogs is rate-limiting. Try again later; the lookups so far are saved."
)

// What the screen says of a finished write, besides the counts.
const (
	msgReloadTags   = "Reload the tags in rekordbox to see them."
	msgWriteStopped = "Stopped before the last file."
	msgWriteFailed  = "failed"
)

// lookupNote puts into words what came with the plan. An error may quote
// what a server answered, so it is cleaned like everything else shown.
func lookupNote(res *enrich.LookupResult, err error) string {
	var notes []string
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		notes = append(notes, noteStopped)
	case errors.Is(err, enrich.ErrThrottled):
		notes = append(notes, noteThrottled)
	default:
		notes = append(notes, fmt.Sprintf("Stopped: %s.", enrich.Printable(err.Error())))
	}
	if res.CacheErr != nil {
		notes = append(notes, fmt.Sprintf("The lookups could not be saved: %s.", enrich.Printable(res.CacheErr.Error())))
	}
	if res.NoneUnderMusic {
		n := fmt.Sprintf("None of the library's tracks is under %s.", enrich.Printable(res.MusicDir))
		if res.MusicResolved != "" {
			n += fmt.Sprintf(" That folder is really %s.", enrich.Printable(res.MusicResolved))
		}
		notes = append(notes, n)
	}
	return strings.Join(notes, " ")
}

func (s *enrichState) setTicked(i int, on bool) {
	if s.phase != enrichLooked || i < 0 || i >= len(s.rows) || s.rows[i].blocked != "" {
		return
	}
	s.rows[i].ticked = on
}

// setStyle makes style the genre row i would get. Only a style the release
// offered is taken (Entry.WithStyle); anything else leaves the row as it is.
func (s *enrichState) setStyle(i int, style string) {
	if s.phase != enrichLooked || i < 0 || i >= len(s.rows) || s.rows[i].blocked != "" {
		return
	}
	if next, ok := s.rows[i].entry.WithStyle(style); ok {
		s.rows[i].entry = next
	}
}

// ticked is the entries to write, in the list's order.
func (s *enrichState) ticked() []enrich.Entry {
	var out []enrich.Entry
	for _, r := range s.rows {
		if r.ticked && r.blocked == "" {
			out = append(out, r.entry)
		}
	}
	return out
}

func (s *enrichState) mediumTicked() int {
	n := 0
	for _, e := range s.ticked() {
		if e.Band != enrich.BandStrong {
			n++
		}
	}
	return n
}

// counts is the rows by band, and how many of them cannot be written.
func (s *enrichState) counts() (strong, medium, blocked int) {
	for _, r := range s.rows {
		if r.entry.Band == enrich.BandStrong {
			strong++
		} else {
			medium++
		}
		if r.blocked != "" {
			blocked++
		}
	}
	return strong, medium, blocked
}

func (s *enrichState) canWrite() bool {
	return s.phase == enrichLooked && len(s.ticked()) > 0
}

func (s *enrichState) askConfirm() {
	if s.canWrite() {
		s.phase = enrichConfirming
	}
}

func (s *enrichState) cancelConfirm() {
	if s.phase == enrichConfirming {
		s.phase = enrichLooked
	}
}

func (s *enrichState) startWrite() ([]enrich.Entry, bool) {
	if s.phase != enrichConfirming {
		return nil, false
	}
	entries := s.ticked()
	if len(entries) == 0 {
		s.phase = enrichLooked
		return nil, false
	}
	s.phase = enrichWriting
	return entries, true
}

// writeDone records a write. written holds the paths that were written; they
// leave the list. A row whose write failed stays, with the reason, and can no
// longer be ticked. stopped says the run was stopped before its last file.
func (s *enrichState) writeDone(res *enrich.ApplyResult, written map[string]bool, stopped bool) {
	failed := map[string]string{}
	for _, f := range res.Failures {
		failed[f.Path] = f.Reason
	}
	var rows []enrichRow
	for _, r := range s.rows {
		if written[r.entry.Path] {
			continue
		}
		if reason := failed[r.entry.Path]; reason != "" {
			r.blocked, r.ticked = reason, false
		}
		rows = append(rows, r)
	}
	s.rows, s.lastWrite, s.writeStopped = rows, res, stopped
	s.phase = enrichLooked
}

// writePanicked records that the write step itself broke down, as opposed to
// single files failing. The list no longer says what is true of the files.
func (s *enrichState) writePanicked(err error) {
	*s = enrichState{phase: enrichError, err: fmt.Errorf("Writing stopped part way: %w. Look up again to see what is left.", err)}
}

// writeSummary puts a finished write into words; ok is false when a file
// failed or the run was stopped, so the screen shows it as an error.
func writeSummary(res *enrich.ApplyResult, stopped bool) (msg string, ok bool) {
	msg = fmt.Sprintf("Wrote tags to %d files. %s", res.Written, msgReloadTags)
	if stopped {
		msg += " " + msgWriteStopped
	}
	if len(res.Failures) > 0 {
		var fails []string
		for _, f := range res.Failures {
			fails = append(fails, enrich.Printable(filepath.Base(f.Name))+": "+enrich.Printable(f.Reason))
		}
		msg += fmt.Sprintf(" %d %s: %s", len(res.Failures), msgWriteFailed, strings.Join(fails, "; "))
	}
	return msg, !stopped && len(res.Failures) == 0
}

// enrichLimit reads the limit field: empty and 0 mean no limit.
func enrichLimit(text string) (int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("the limit must be a whole number, 0 or more: %q", text)
	}
	return n, nil
}

// changeText is what a row says would change: the genre apart, since it can
// be clicked, and the label and year after it.
func changeText(e enrich.Entry) (genre, rest string) {
	if e.New.Genre != "" {
		old := e.Old.Genre
		if old == "" {
			old = "(none)"
		}
		genre = enrich.Printable(old + " → " + e.New.Genre)
	}
	var parts []string
	if e.New.Label != "" {
		parts = append(parts, "label: "+e.New.Label)
	}
	if e.New.Year != "" {
		parts = append(parts, "year: "+e.New.Year)
	}
	return genre, enrich.Printable(strings.Join(parts, "  ·  "))
}
