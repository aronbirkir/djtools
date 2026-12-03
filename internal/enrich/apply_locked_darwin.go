package enrich

import (
	"os"
	"syscall"
)

// The file flags (chflags) that stop a file from being changed, renamed or
// replaced: the user's, which the Finder sets as "Locked", and the system's.
const (
	userImmutable   = 0x00000002 // UF_IMMUTABLE
	systemImmutable = 0x00020000 // SF_IMMUTABLE
)

// locked reports whether the file info describes has an immutable flag.
func locked(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Flags&(userImmutable|systemImmutable) != 0
}
