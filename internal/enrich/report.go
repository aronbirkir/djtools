package enrich

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"unicode"
)

const (
	arrow   = "→"
	noValue = "(none)"

	// maxTrackWidth is the widest the TRACK column gets, in characters; longer
	// names are cut and end in ellipsis.
	maxTrackWidth = 60
	ellipsis      = "…"

	columnMatched = "MATCHED"
	columnSource  = "SOURCE"
	// One column for each field, there only when the run works on that field
	// (Plan.Fields).
	columnGenre = "GENRE"
	columnLabel = "LABEL"
	columnYear  = "YEAR"
	// columnAlso comes straight after GENRE, there only when GENRE is and an
	// entry has other styles (Entry.OtherStyles): what else the release
	// offered, at most maxAlsoStyles of them joined by alsoSeparator and cut to
	// maxAlsoWidth like TRACK. noAlso stands in a row that has none.
	columnAlso    = "ALSO"
	maxAlsoStyles = 3
	alsoSeparator = ", "
	maxAlsoWidth  = 40
	noAlso        = "-"
	// columnNote is the last column, there only when an entry has a note.
	columnNote = "NOTE"
	// maxNoteWidth is the widest the NOTE column gets, cut like TRACK.
	maxNoteWidth = 50

	// libraryMark follows an old value that the file does not hold: it is the
	// rekordbox library's. libraryLegend explains it under the table.
	libraryTag    = "(library)"
	libraryMark   = " " + libraryTag
	libraryLegend = libraryTag + " marks a value from the rekordbox library, not from the file's own tag"

	// headingRefused is over the entries whose file would not be written to,
	// each with the reason (Plan.Refused), and totalRefused counts them at the
	// end of the totals line, where there are any.
	headingRefused = "WOULD NOT BE WRITTEN (the write step refuses these files; they are left as they are)"
	totalRefused   = "%d would not be written"
)

// Summary writes the table of proposed changes, the skipped and failed tracks,
// and the totals, in the aligned style of dj rename. MATCH is the band and the
// score behind it, MATCHED the artist of the candidate that scored it: together
// they show whether the thresholds sit in the right place. SOURCE is the
// database the candidate came from. An old value that is the library's rather
// than the file's carries libraryMark, explained by one line under the table.
// GENRE, LABEL and YEAR are there for the fields the run worked on
// (Plan.Fields; all three when it names none). ALSO follows GENRE when some
// entry's release offered more styles than the one proposed
// (Entry.OtherStyles), so the owner can see what else there was to choose.
// NOTE is there only when some entry has a note (Entry.Note: why the entry
// goes to review whatever it scored). After the skipped and the failed tracks
// come the entries of the table whose file would not be written to
// (Plan.Refused), and the totals count them when there are any. Every value is
// passed through cell, so nothing in a tag or an error can break the layout.
func Summary(w io.Writer, p *Plan) error {
	if len(p.Entries) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		shown := p.Fields
		if shown == (FieldSet{}) {
			shown = AllFields()
		}
		notes, also := false, false
		for _, e := range p.Entries {
			notes = notes || e.Note != ""
			also = also || shown.Genre && len(e.OtherStyles) > 0
		}
		header := []string{"TRACK", "MATCH", columnMatched, columnSource}
		if shown.Genre {
			header = append(header, columnGenre)
		}
		if also {
			header = append(header, columnAlso)
		}
		if shown.Label {
			header = append(header, columnLabel)
		}
		if shown.Year {
			header = append(header, columnYear)
		}
		if notes {
			header = append(header, columnNote)
		}
		fmt.Fprintln(tw, strings.Join(header, "\t"))
		marked := false
		// field renders one field and notes whether its old value was marked.
		field := func(old, file, new string) string {
			s, fromLibrary := change(old, file, new)
			marked = marked || fromLibrary
			return s
		}
		for _, e := range p.Entries {
			row := []string{
				truncate(cell(e.Artist+trackSeparator+e.Title), maxTrackWidth),
				fmt.Sprintf("%s %.2f", e.Band, e.Score), cell(e.Matched), cell(e.Source),
			}
			if shown.Genre {
				row = append(row, field(e.Old.Genre, e.File.Genre, e.New.Genre))
			}
			if also {
				row = append(row, alsoCell(e.OtherStyles))
			}
			if shown.Label {
				row = append(row, field(e.Old.Label, e.File.Label, e.New.Label))
			}
			if shown.Year {
				row = append(row, field(e.Old.Year, e.File.Year, e.New.Year))
			}
			if notes {
				row = append(row, truncate(cell(e.Note), maxNoteWidth))
			}
			fmt.Fprintln(tw, strings.Join(row, "\t"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if marked {
			fmt.Fprintln(w, libraryLegend)
		}
	}
	list(w, "SKIPPED", p.Skipped)
	list(w, "LOOKUP FAILED (will be retried on the next run)", p.Failed)
	list(w, headingRefused, p.Refused)

	strong, medium := 0, 0
	for _, e := range p.Entries {
		if e.Band == BandStrong {
			strong++
		} else {
			medium++
		}
	}
	totals := fmt.Sprintf("%d %s, %d %s, %d skipped, %d lookups failed, %d %s",
		strong, BandStrong, medium, BandMedium, len(p.Skipped), len(p.Failed), p.Unchanged, StatusComplete)
	if len(p.Refused) > 0 {
		totals += ", " + fmt.Sprintf(totalRefused, len(p.Refused))
	}
	_, err := fmt.Fprintf(w, "\n%s\n", totals)
	return err
}

// alsoCell renders the ALSO column for one entry (see columnAlso).
func alsoCell(styles []string) string {
	if len(styles) == 0 {
		return noAlso
	}
	if len(styles) > maxAlsoStyles {
		styles = styles[:maxAlsoStyles]
	}
	return truncate(cell(strings.Join(styles, alsoSeparator)), maxAlsoWidth)
}

// change renders one field: "-" when it stays as it is. An old value the file
// does not hold came from the library and is marked so; fromLibrary reports it.
func change(old, file, new string) (s string, fromLibrary bool) {
	if new == "" {
		return "-", false
	}
	shown := noValue
	if old != "" {
		shown = cell(old)
		if fromLibrary = old != file; fromLibrary {
			shown += libraryMark
		}
	}
	return shown + " " + arrow + " " + cell(new), fromLibrary
}

// cellReplacement stands in a printed value for a character that would not
// be seen or would change how the text around it is shown (see cell).
const cellReplacement = '\uFFFD'

// cell makes a value safe to print on one line. Tabs, line breaks and every
// other control character (an escape sequence in a tag, say) become spaces.
// The characters Unicode has for formatting (category Cf: the marks and
// overrides that change the direction text is shown in, zero-width spaces and
// joiners, the byte-order mark, the soft hyphen) and its line and paragraph
// separators (Zl, Zp) become cellReplacement, which can be seen: a name that
// reads one way and is another must not pass for it, and a character must not
// vanish without a trace. Only what is printed is changed, never a value that
// is written or compared.
func cell(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			return cellReplacement
		}
		return r
	}, s)
}

// truncate cuts s to at most width characters, the last being an ellipsis.
func truncate(s string, width int) string {
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	return string(r[:width-1]) + ellipsis
}

// listIndent starts each line of a list under its heading.
const listIndent = "  "

func list(w io.Writer, heading string, skips []Skip) {
	if len(skips) == 0 {
		return
	}
	fmt.Fprintln(w, "\n"+heading)
	for _, s := range skips {
		fmt.Fprintf(w, "%s%s: %s\n", listIndent, cell(s.Name), cell(s.Reason))
	}
}
