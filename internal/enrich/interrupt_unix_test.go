//go:build unix

package enrich

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

const (
	interruptHelperEnv = "DJ_ENRICH_INTERRUPT_HELPER"
	helperReady        = "ready"
	helperCancelled    = "cancelled"
	helperSurvived     = "survived"
	// The helper's two ways to run: as a run that is winding down, and as one
	// that is writing files (holdInterrupts).
	helperPlain = "plain"
	helperHold  = "hold"
)

// TestInterruptHelper is not a test: it is the child process of
// TestASecondInterruptKills and of TestInterruptsAreHeldWhileFilesAreWritten,
// standing in for a run that is slow to stop.
func TestInterruptHelper(t *testing.T) {
	mode := os.Getenv(interruptHelperEnv)
	if mode == "" {
		t.Skip("only runs as the child of the interrupt tests")
	}
	ctx, stop := interruptContext(context.Background())
	defer stop()
	if mode == helperHold {
		release := holdInterrupts()
		defer release()
	}
	fmt.Println(helperReady)
	<-ctx.Done()
	fmt.Println(helperCancelled)
	io.Copy(io.Discard, os.Stdin) // hangs until the parent closes it, if it does
	fmt.Println(helperSurvived)
}

// childOutputTimeout bounds each wait for a line from the child, so a child
// that says nothing fails the test in seconds.
const childOutputTimeout = 5 * time.Second

// interruptHelper starts the helper in mode. It returns the process, its
// stdin, and a function that waits for the next line of its output and fails
// the test unless that line is the one wanted.
func interruptHelper(t *testing.T, mode string) (cmd *exec.Cmd, stdin io.WriteCloser, expect func(want string)) {
	t.Helper()
	// A process started with SIGINT ignored (a background job of a
	// non-interactive shell, say) hands that on to its children, and once the
	// child stops listening it is back to ignoring: no Ctrl-C can kill it.
	if signal.Ignored(os.Interrupt) {
		t.Skip("SIGINT is ignored in this process, so the child would ignore it too")
	}
	cmd = exec.Command(os.Args[0], "-test.run=^TestInterruptHelper$")
	cmd.Env = append(os.Environ(), interruptHelperEnv+"="+mode)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close() })
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })

	lines := make(chan string)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(stdout); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	return cmd, stdin, func(want string) {
		t.Helper()
		select {
		case got, ok := <-lines:
			if !ok || got != want {
				t.Fatalf("child printed %q (output open: %v), want %q", got, ok, want)
			}
		case <-time.After(childOutputTimeout):
			t.Fatalf("child printed nothing for %v, want %q", childOutputTimeout, want)
		}
	}
}

func TestASecondInterruptKills(t *testing.T) {
	cmd, _, expect := interruptHelper(t, helperPlain)
	expect(helperReady)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	expect(helperCancelled) // the first Ctrl-C cancels and the run carries on

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// The child lets go of the signal a moment after cancelling, so keep
	// pressing Ctrl-C until it dies.
	again := time.NewTicker(10 * time.Millisecond)
	defer again.Stop()
	giveUp := time.After(3 * time.Second)
	for {
		select {
		case err := <-exited:
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("child ended with %v, want death by signal", err)
			}
			if ws, ok := exit.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
				t.Errorf("child ended with %v, want death by SIGINT", err)
			}
			return
		case <-again.C:
			cmd.Process.Signal(os.Interrupt)
		case <-giveUp:
			t.Fatal("the child survived repeated interrupts after the first one cancelled it")
		}
	}
}

// While files are written a second Ctrl-C must not kill: the file in hand
// would be left half made beside the old one, with nothing said. The first
// still cancels, which is what stops the writing before the next file.
func TestInterruptsAreHeldWhileFilesAreWritten(t *testing.T) {
	cmd, stdin, expect := interruptHelper(t, helperHold)
	expect(helperReady)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	expect(helperCancelled)
	// Long enough for the plain helper to have let go and died (see above).
	for range 30 {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatalf("the child is gone: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	stdin.Close() // the file in hand is done
	expect(helperSurvived)
	if err := cmd.Wait(); err != nil {
		t.Errorf("child ended with %v, want a clean exit", err)
	}
}
