package enrich

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushRead is the argument that makes TIOCFLUSH drop what was typed and not
// yet read, and leave what is still to be shown (FREAD in <sys/fcntl.h>).
const flushRead = 1

// discardPending drops what was typed at f before now and not yet read, when
// f is a terminal; it does nothing to a pipe or a file. A y and Enter typed
// while the lookups ran must not answer a question that had not been asked.
func discardPending(f *os.File) {
	fd := int(f.Fd())
	if _, err := unix.IoctlGetTermios(fd, unix.TIOCGETA); err != nil {
		return // not a terminal
	}
	unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, flushRead)
}
