//go:build !darwin

package enrich

import "os"

// locked reports whether a file has an immutable flag. It is known how to
// ask only on macOS (apply_locked_darwin.go); elsewhere a locked file is
// found when the write fails, which leaves it as it was.
func locked(os.FileInfo) bool { return false }
