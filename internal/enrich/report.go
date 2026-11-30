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
)

// Summary writes the table of proposed changes, the skipped and failed tracks,
// and the totals, in the aligned style of dj rename. MATCH is the band and the
// score behind it, MATCHED the artist of the candidate that scored it: together
// they show whether the thresholds sit in the right place. SOURCE is the
// database the candidate came from. Every value is
// passed through cell, so nothing in a tag or an error can break the layout.
func Summary(w io.Writer, p *Plan) error {
	if len(p.Entries) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TRACK\tMATCH\t"+columnMatched+"\t"+columnSource+"\tGENRE\tLABEL\tYEAR")
		for _, e := range p.Entries {
			fmt.Fprintf(tw, "%s\t%s %.2f\t%s\t%s\t%s\t%s\t%s\n",
				truncate(cell(e.Artist+" - "+e.Title), maxTrackWidth), e.Band, e.Score, cell(e.Matched), cell(e.Source),
				change(e.Old.Genre, e.New.Genre), change(e.Old.Label, e.New.Label), change(e.Old.Year, e.New.Year))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	list(w, "SKIPPED", p.Skipped)
	list(w, "LOOKUP FAILED (will be retried on the next run)", p.Failed)

	strong, medium := 0, 0
	for _, e := range p.Entries {
		if e.Band == BandStrong {
			strong++
		} else {
			medium++
		}
	}
	_, err := fmt.Fprintf(w, "\n%d %s, %d %s, %d skipped, %d lookups failed, %d already complete\n",
		strong, BandStrong, medium, BandMedium, len(p.Skipped), len(p.Failed), p.Unchanged)
	return err
}

// change renders one field: "-" when it stays as it is.
func change(old, new string) string {
	if new == "" {
		return "-"
	}
	if old == "" {
		old = noValue
	}
	return cell(old) + " " + arrow + " " + cell(new)
}

// cell makes a value safe to print on one line: tabs, line breaks and every
// other control character (an escape sequence in a tag, say) become spaces.
func cell(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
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

func list(w io.Writer, heading string, skips []Skip) {
	if len(skips) == 0 {
		return
	}
	fmt.Fprintln(w, "\n"+heading)
	for _, s := range skips {
		fmt.Fprintf(w, "  %s: %s\n", cell(s.Name), cell(s.Reason))
	}
}
