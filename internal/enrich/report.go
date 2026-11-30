package enrich

import (
	"fmt"
	"io"
	"text/tabwriter"
)

const (
	arrow   = "→"
	noValue = "(none)"
)

// Summary writes the table of proposed changes, the skipped and failed tracks,
// and the totals, in the aligned style of dj rename.
func Summary(w io.Writer, p *Plan) error {
	if len(p.Entries) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TRACK\tMATCH\tGENRE\tLABEL\tYEAR")
		for _, e := range p.Entries {
			fmt.Fprintf(tw, "%s - %s\t%s\t%s\t%s\t%s\n", e.Artist, e.Title, e.Band,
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
	return old + " " + arrow + " " + new
}

func list(w io.Writer, heading string, skips []Skip) {
	if len(skips) == 0 {
		return
	}
	fmt.Fprintln(w, "\n"+heading)
	for _, s := range skips {
		fmt.Fprintf(w, "  %s: %s\n", s.Name, s.Reason)
	}
}
