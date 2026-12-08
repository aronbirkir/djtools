package enrich

import "strings"

// GenericGenres are the genres that say nothing useful and may be replaced. An
// empty genre is generic too.
var GenericGenres = []string{"Dance", "Other", "Music"}

// IsGeneric reports whether genre is empty or one of GenericGenres.
func IsGeneric(genre string) bool {
	g := strings.TrimSpace(genre)
	if g == "" {
		return true
	}
	for _, x := range GenericGenres {
		if strings.EqualFold(g, x) {
			return true
		}
	}
	return false
}
