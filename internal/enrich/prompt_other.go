//go:build !darwin && !linux

package enrich

import "os"

// discardPending does nothing here: dropping what was typed ahead at a
// terminal is done on macOS and Linux only.
func discardPending(*os.File) {}
