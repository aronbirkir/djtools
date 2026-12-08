package main

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"github.com/ncruces/zenity"

	"github.com/aronbirkir/djtools/internal/enrich"
)

const (
	tabMatches = iota
	tabNotMatched
)

// enrichView is the Enrich screen: its widgets, plus the enrichState that
// decides what they may do.
type enrichView struct {
	window *app.Window
	home   string
	save   func()
	// paths gives the rekordbox export and the music folder, which are set
	// on the Prune screen.
	paths func() (xml, music string)
	state enrichState

	folder, limit                      widget.Editor
	fieldGenre, fieldLabel, fieldYear  widget.Bool
	browseBtn, lookBtn, writeBtn       widget.Clickable
	confirmBtn, cancelBtn, scrim, sink widget.Clickable
	tabs                               [2]widget.Clickable
	tab                                int
	list                               widget.List
	// ticks, playBtns and styleBtns are the widgets of state.rows, in order:
	// a tick box and a Play button each, and a button for each of the row's
	// styles.
	ticks     []widget.Bool
	playBtns  []widget.Clickable
	styleBtns [][]widget.Clickable
	skipBtn   widget.Clickable

	// player plays a row's file so it can be heard; playing is the path of
	// the file it was last asked to play, "" when none.
	player  player
	playing string
	// playMsg says that a file could not be played.
	playMsg string

	// token is the Discogs token in use. It is never shown, logged or saved
	// in the config file: it comes from the environment or from store.
	token        string
	tokenFromEnv bool
	store        tokenStore
	// tokenEd takes a pasted token and is cleared as soon as it is read.
	tokenEd                      widget.Editor
	saveTokenBtn, removeTokenBtn widget.Clickable
	// tokenMsg is what the last save or removal has to say; never the token.
	tokenMsg string
	// tokenLoaded says the token has been asked for, which happens when the
	// screen is first shown; tokenBusy that the store is being read or
	// written, off the UI goroutine, since the Keychain may ask the user.
	tokenLoaded, tokenBusy bool

	// usedXML and usedMusic are the paths the list was made for.
	usedXML, usedMusic string

	// progress is the latest track the lookups reported, and written how many
	// files the write step has dealt with: both are set by the worker.
	progress   atomic.Pointer[enrich.Progress]
	written    atomic.Int64
	writeTotal int
	// cancel stops the lookups or the writing in hand; nil when idle.
	cancel context.CancelFunc

	done        chan func()
	browsing    bool
	focusCancel bool
	// wg counts lookups and writes in progress, so closing the window waits
	// for the cache to be saved and for the file in hand to be finished.
	wg sync.WaitGroup
}

func newEnrichView(w *app.Window, cfg Config, home string, save func(), paths func() (string, string), store tokenStore, pl player) *enrichView {
	v := &enrichView{
		window:  w,
		player:  pl,
		home:    home,
		save:    save,
		paths:   paths,
		store:   store,
		folder:  widget.Editor{SingleLine: true, Submit: true},
		limit:   widget.Editor{SingleLine: true, Submit: true},
		tokenEd: newTokenEditor(),
		list:    widget.List{List: layout.List{Axis: layout.Vertical}},
		done:    make(chan func(), 4),
	}
	v.folder.SetText(cfg.EnrichFolder)
	v.limit.SetText(cfg.EnrichLimit)
	v.fieldGenre.Value, v.fieldLabel.Value, v.fieldYear.Value = cfg.EnrichGenre, cfg.EnrichLabel, cfg.EnrichYear
	return v
}

// newTokenEditor is an empty field for a pasted token, which shows dots.
func newTokenEditor() widget.Editor {
	return widget.Editor{SingleLine: true, Submit: true, Mask: '•'}
}

// loadToken finds the token off the UI goroutine: the Keychain may put up a
// dialog of its own before it answers. It is called when the screen is first
// shown, not when the app starts, so that nobody is asked who never opens it.
func (v *enrichView) loadToken() {
	v.tokenBusy = true
	go func() {
		token, fromEnv, err := discogsToken(os.Getenv, v.store)
		v.done <- func() {
			v.tokenBusy = false
			v.token, v.tokenFromEnv = token, fromEnv
			if err != nil {
				v.tokenMsg = err.Error()
			}
		}
		v.window.Invalidate()
	}()
}

// saveToken stores what was pasted and uses it from now on. The field is
// replaced whether or not it works: emptying it would leave the token in
// its undo history, from where it could be brought back and copied.
func (v *enrichView) saveToken() {
	token, err := cleanToken(v.tokenEd.Text())
	v.tokenEd = newTokenEditor()
	if err != nil {
		v.tokenMsg = err.Error()
		return
	}
	v.tokenBusy = true
	go func() {
		err := v.store.Set(token)
		v.done <- func() { v.tokenSaved(token, err) }
		v.window.Invalidate()
	}()
}

// tokenSaved takes the store's answer to a save. A token that could not be
// stored is not used: the one in use, if any, stays.
func (v *enrichView) tokenSaved(token string, err error) {
	v.tokenBusy = false
	if err != nil {
		v.tokenMsg = err.Error()
		return
	}
	v.token, v.tokenFromEnv, v.tokenMsg = token, false, ""
	v.state.tokenReplaced()
	v.resetRows()
}

func (v *enrichView) removeToken() {
	v.tokenBusy = true
	go func() {
		err := v.store.Delete()
		v.done <- func() { v.tokenRemoved(err) }
		v.window.Invalidate()
	}()
}

// tokenRemoved takes the store's answer to a removal.
func (v *enrichView) tokenRemoved(err error) {
	v.tokenBusy = false
	if err != nil {
		v.tokenMsg = err.Error()
		return
	}
	v.token, v.tokenMsg = "", ""
	v.state.tokenReplaced()
	v.resetRows()
}

func (v *enrichView) fillConfig(cfg *Config) {
	cfg.EnrichFolder = strings.TrimSpace(v.folder.Text())
	cfg.EnrichLimit = strings.TrimSpace(v.limit.Text())
	cfg.EnrichGenre, cfg.EnrichLabel, cfg.EnrichYear = v.fieldGenre.Value, v.fieldLabel.Value, v.fieldYear.Value
}

func (v *enrichView) fieldSet() enrich.FieldSet {
	return enrich.FieldSet{Genre: v.fieldGenre.Value, Label: v.fieldLabel.Value, Year: v.fieldYear.Value}
}

func (v *enrichView) canLookup() bool {
	return v.state.canLookup(v.token != "", v.fieldSet() != (enrich.FieldSet{}))
}

// drain runs results that worker goroutines sent back; see drainFuncs.
func (v *enrichView) drain() {
	drainFuncs(v.done)
}

// stop asks the lookups or the writing in hand to stop. Lookups stop after
// the request in hand; writing stops before the next file.
func (v *enrichView) stop() {
	if v.cancel != nil {
		v.cancel()
	}
}

// resetRows makes the row widgets match state.rows again. A file that is
// playing and is no longer in the list is stopped.
func (v *enrichView) resetRows() {
	v.ticks = make([]widget.Bool, len(v.state.rows))
	v.playBtns = make([]widget.Clickable, len(v.state.rows))
	v.styleBtns = make([][]widget.Clickable, len(v.state.rows))
	listed := false
	for i, r := range v.state.rows {
		v.ticks[i].Value = r.ticked
		v.styleBtns[i] = make([]widget.Clickable, len(r.styles))
		listed = listed || r.entry.Path == v.playing
	}
	if !listed {
		v.stopPlaying()
	}
	v.list.Position = layout.Position{}
}

// togglePlay plays the file of row i, or stops it when it is the one playing.
func (v *enrichView) togglePlay(i int) {
	path := v.state.rows[i].entry.Path
	if v.isPlaying(path) {
		v.stopPlaying()
		return
	}
	v.playMsg = ""
	if err := v.player.Play(path); err != nil {
		v.playing = ""
		v.playMsg = fmt.Sprintf("Could not play %s: %v.", enrich.Printable(filepath.Base(path)), err)
		return
	}
	v.playing = path
}

func (v *enrichView) stopPlaying() {
	if v.playing != "" {
		v.player.Stop()
		v.playing = ""
	}
}

// isPlaying says whether path is the file playing now. It notices a file
// that has played to its end.
func (v *enrichView) isPlaying(path string) bool {
	if v.playing != "" && !v.player.Playing() {
		v.playing = ""
	}
	return v.playing != "" && v.playing == path
}

func (v *enrichView) changed() {
	v.state.inputsChanged()
	v.resetRows()
	v.save()
}

func (v *enrichView) update(gtx C) {
	v.drain()
	if !v.tokenLoaded {
		v.tokenLoaded = true
		v.loadToken()
	}

	// The list was made for the paths the Prune screen had then.
	if xml, music := v.paths(); v.state.plan != nil && !v.state.busy() && (xml != v.usedXML || music != v.usedMusic) {
		v.state.inputsChanged()
		v.resetRows()
	}

	// As in the other screens: inputs are not read at all while busy.
	if !v.state.busy() {
		for _, ed := range []*widget.Editor{&v.folder, &v.limit} {
			for {
				ev, ok := ed.Update(gtx)
				if !ok {
					break
				}
				switch ev.(type) {
				case widget.ChangeEvent:
					v.changed()
				case widget.SubmitEvent:
					v.lookup()
				}
			}
		}
		for _, b := range []*widget.Bool{&v.fieldGenre, &v.fieldLabel, &v.fieldYear} {
			if b.Update(gtx) {
				v.changed()
			}
		}
		if v.browseBtn.Clicked(gtx) && !v.browsing {
			v.browse()
		}
	}
	if !v.state.busy() && !v.tokenBusy {
		for {
			ev, ok := v.tokenEd.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok && !v.tokenBusy {
				v.saveToken()
			}
		}
		if v.saveTokenBtn.Clicked(gtx) && !v.tokenBusy {
			v.saveToken()
		}
		if v.removeTokenBtn.Clicked(gtx) && !v.tokenBusy && !v.tokenFromEnv {
			v.removeToken()
		}
	}
	if v.lookBtn.Clicked(gtx) {
		if v.state.phase == enrichLooking {
			v.stop()
		} else {
			v.lookup()
		}
	}
	for i := range v.tabs {
		if v.tabs[i].Clicked(gtx) && v.tab != i {
			v.tab = i
			v.list.Position = layout.Position{}
		}
	}
	if v.state.phase == enrichLooked && len(v.ticks) == len(v.state.rows) {
		// Only the rows on screen can have been clicked; a widget that is
		// not laid out gets no events, and asking thousands each frame is
		// work for nothing.
		first := v.list.Position.First
		last := min(first+v.list.Position.Count+1, len(v.ticks))
		for i := first; i < last; i++ {
			if v.ticks[i].Update(gtx) {
				v.state.setTicked(i, v.ticks[i].Value)
				v.ticks[i].Value = v.state.rows[i].ticked
			}
			for j := range v.styleBtns[i] {
				if v.styleBtns[i][j].Clicked(gtx) {
					v.state.setStyle(i, v.state.rows[i].styles[j])
				}
			}
			if v.playBtns[i].Clicked(gtx) {
				v.togglePlay(i)
			}
		}
		if v.skipBtn.Clicked(gtx) && v.playing != "" {
			v.player.Skip(skipSeconds)
		}
	}
	if v.playing != "" {
		// Drawn again a little later, so that a file that played to its end
		// loses its Stop button without waiting for a click.
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(500 * time.Millisecond)})
	}

	if v.focusCancel {
		v.focusCancel = false
		if v.state.phase == enrichConfirming {
			gtx.Execute(key.FocusCmd{Tag: &v.cancelBtn})
		}
	}
	if v.writeBtn.Clicked(gtx) {
		switch {
		case v.state.phase == enrichWriting:
			v.stop()
		case v.state.canWrite():
			v.state.askConfirm()
			v.focusCancel = true
			v.window.Invalidate()
		}
	}
	if v.cancelBtn.Clicked(gtx) || v.scrim.Clicked(gtx) {
		v.state.cancelConfirm()
	}
	v.sink.Clicked(gtx) // swallowed on purpose
	if v.confirmBtn.Clicked(gtx) {
		v.write()
	}
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			v.state.cancelConfirm()
		}
	}
}

func (v *enrichView) lookup() {
	if !v.canLookup() {
		return
	}
	limit, err := enrichLimit(v.limit.Text())
	if err != nil {
		v.state.fail(err)
		v.resetRows()
		return
	}
	xml, music := v.paths()
	opts := enrich.LookupOptions{
		XMLPath:  expandHome(xml, v.home),
		MusicDir: expandHome(music, v.home),
		Folder:   expandHome(v.folder.Text(), v.home),
		Fields:   v.fieldSet(),
		Limit:    limit,
		Token:    v.token,
	}
	if opts.XMLPath == "" || opts.MusicDir == "" {
		v.state.fail(errors.New("Set the rekordbox XML and the music folder on the Rekordbox Prune screen first."))
		v.resetRows()
		return
	}
	if !v.state.startLookup() {
		return
	}
	v.resetRows()
	v.usedXML, v.usedMusic = xml, music
	v.save()
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.progress.Store(nil)
	v.wg.Add(1)
	go func() {
		res, err := safely(func() (*enrich.LookupResult, error) {
			return enrich.Lookup(ctx, opts, func(p enrich.Progress) {
				v.progress.Store(&p)
				v.window.Invalidate()
			})
		})
		cancel()
		v.wg.Done()
		v.done <- func() {
			v.cancel = nil
			v.state.lookupDone(res, err)
			v.resetRows()
			v.tab = tabMatches
		}
		v.window.Invalidate()
	}()
}

func (v *enrichView) write() {
	entries, ok := v.state.startWrite()
	if !ok {
		return
	}
	// Nothing plays while files are replaced.
	v.stopPlaying()
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.writeTotal = len(entries)
	v.written.Store(0)
	v.wg.Add(1)
	go func() {
		// done is only touched by this goroutine until it is handed over.
		done := map[string]bool{}
		res, err := safely(func() (*enrich.ApplyResult, error) {
			return enrich.ApplyContext(ctx, entries, func(n int, e enrich.Entry, reason string) {
				if reason == "" {
					done[e.Path] = true
				}
				v.written.Store(int64(n))
				v.window.Invalidate()
			})
		})
		cancel()
		v.wg.Done()
		v.done <- func() {
			v.cancel = nil
			if res == nil {
				// The write step broke down: err is the panic safely caught.
				v.state.writePanicked(err)
			} else {
				// With a result, err can only be the context's: Stop was pressed.
				v.state.writeDone(res, done, err != nil)
			}
			v.resetRows()
		}
		v.window.Invalidate()
	}()
}

func (v *enrichView) browse() {
	v.browsing = true
	start := expandHome(v.folder.Text(), v.home)
	if start == "" {
		_, music := v.paths()
		start = expandHome(music, v.home)
	}
	go func() {
		opts := []zenity.Option{zenity.Directory(), zenity.Title("Choose a folder inside the music folder")}
		if start != "" {
			opts = append(opts, zenity.Filename(start+string(filepath.Separator)))
		}
		dir, err := zenity.SelectFile(opts...)
		if err != nil && !errors.Is(err, zenity.ErrCanceled) {
			log.Printf("folder dialog: %v", err)
		}
		v.done <- func() {
			v.browsing = false
			if dir != "" && !v.state.busy() {
				v.folder.SetText(dir)
				v.changed()
			}
		}
		v.window.Invalidate()
	}()
}

func (v *enrichView) status() (string, color.NRGBA) {
	s := &v.state
	switch s.phase {
	case enrichLooking:
		if p := v.progress.Load(); p != nil {
			return fmt.Sprintf("Looking up %d of %d: %s", p.Done, p.Total, enrich.Printable(p.Track)), pal.Muted
		}
		return "Reading the library…", pal.Muted
	case enrichWriting:
		return fmt.Sprintf("Writing tags: %d of %d…", v.written.Load(), v.writeTotal), pal.Muted
	}
	// What the store said of a save or a removal comes first: it is the
	// answer to what was just done, also while a rejection is showing.
	if v.tokenMsg != "" {
		return v.tokenMsg, pal.Error
	}
	if v.playMsg != "" {
		return v.playMsg, pal.Error
	}
	if s.tokenRejected {
		if v.tokenFromEnv {
			return "Discogs rejected the token in " + enrich.TokenEnv + ".", pal.Error
		}
		return "Discogs rejected the token. Paste a new one above, or remove it.", pal.Error
	}
	if s.phase == enrichError {
		return enrich.Printable(s.err.Error()), pal.Error
	}
	if w := s.lastWrite; w != nil {
		msg, ok := writeSummary(w, s.writeStopped)
		if ok {
			return msg, pal.Success
		}
		return msg, pal.Error
	}
	if v.tokenBusy {
		return "", pal.Muted
	}
	if v.token == "" {
		return "A Discogs token is needed. Create one at discogs.com/settings/developers and paste it above.", pal.Muted
	}
	p := s.plan
	if p == nil {
		return "", pal.Muted
	}
	strong, medium, blocked := s.counts()
	msg := fmt.Sprintf("%d strong, %d medium, %d skipped, %d failed, %d already complete.",
		strong, medium, len(p.Skipped), len(p.Failed), p.Unchanged)
	if blocked > 0 {
		msg += fmt.Sprintf(" %d cannot be written.", blocked)
	}
	if s.note != "" {
		msg += " " + s.note
	}
	return msg, pal.Muted
}
