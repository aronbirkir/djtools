package enrich

import (
	"bytes"
	"path/filepath"
	"syscall"
	"testing"
)

// A file locked in the Finder (the user-immutable flag) cannot be replaced:
// the rename fails. The dry run should say so before anything is tried.
func TestALockedFileIsRefusedBeforeTheWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mp3")
	writeMP3(t, path, testArtist, testTitle, Fields{})
	e := entryFor(t, path, Fields{Genre: "Deep House"})
	before := mustRead(t, path)
	if err := syscall.Chflags(path, userImmutable); err != nil {
		t.Skipf("cannot lock a file here: %v", err)
	}
	t.Cleanup(func() { syscall.Chflags(path, 0) })

	if got := WriteRefusal(path); got != ReasonLocked {
		t.Errorf("WriteRefusal = %q, want %q", got, ReasonLocked)
	}
	res := Apply([]Entry{e})
	if res.Written != 0 || len(res.Failures) != 1 || res.Failures[0].Reason != ReasonLocked {
		t.Errorf("result %+v", res)
	}
	if !bytes.Equal(mustRead(t, path), before) {
		t.Error("the file was changed")
	}
	wantOnlyFile(t, filepath.Dir(path), "t.mp3")
}
