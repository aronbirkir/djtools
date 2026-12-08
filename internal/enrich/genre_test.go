package enrich

import "testing"

func TestIsGeneric(t *testing.T) {
	for _, g := range GenericGenres {
		if !IsGeneric(g) {
			t.Errorf("IsGeneric(%q) = false, want true", g)
		}
		if !IsGeneric("  " + g + " ") {
			t.Errorf("IsGeneric with padding around %q = false, want true", g)
		}
	}
	if !IsGeneric("") || !IsGeneric("   ") {
		t.Error("an empty genre must count as generic")
	}
	if IsGeneric("Deep House") {
		t.Error(`IsGeneric("Deep House") = true, want false`)
	}
	if IsGeneric(GenericGenres[0] + "able") {
		t.Error("a genre that merely starts with a generic word is not generic")
	}
}
