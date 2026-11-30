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
)

// TestInterruptHelper is not a test: it is the child process of
// TestASecondInterruptKills, standing in for a run that is slow to stop.
func TestInterruptHelper(t *testing.T) {
	if os.Getenv(interruptHelperEnv) == "" {
		t.Skip("only runs as the child of TestASecondInterruptKills")
	}
	ctx, stop := interruptContext(context.Background())
	defer stop()
	fmt.Println(helperReady)
	<-ctx.Done()
	fmt.Println(helperCancelled)
	io.Copy(io.Discard, os.Stdin) // the parent never closes it: hang
}

// childOutputTimeout bounds each wait for a line from the child, so a child
// that says nothing fails the test in seconds.
const childOutputTimeout = 5 * time.Second

func TestASecondInterruptKills(t *testing.T) {
	// A process started with SIGINT ignored (a background job of a
	// non-interactive shell, say) hands that on to its children, and once the
	// child stops listening it is back to ignoring: no Ctrl-C can kill it.
	if signal.Ignored(os.Interrupt) {
		t.Skip("SIGINT is ignored in this process, so the child would ignore it too")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptHelper$")
	cmd.Env = append(os.Environ(), interruptHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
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
	expect := func(want string) {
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
