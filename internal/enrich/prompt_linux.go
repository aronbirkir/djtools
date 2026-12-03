package enrich

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardPending drops what was typed at f before now and not yet read, when
// f is a terminal; it does nothing to a pipe or a file. A y and Enter typed
// while the lookups ran must not answer a question that had not been asked.
func discardPending(f *os.File) {
	fd := int(f.Fd())
	if _, err := unix.IoctlGetTermios(fd, unix.TCGETS); err != nil {
		return // not a terminal
	}
	unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH)
}
