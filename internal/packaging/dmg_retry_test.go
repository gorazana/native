package packaging

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const dmgBusyDiagnostic = "hdiutil: create failed - Resource busy\n"

func TestDMGCreateRetriesOnlyExactBusyFailure(t *testing.T) {
	failure := errors.New("tool exit status 1")
	for _, output := range []string{
		"", "hdiutil: create failed - No space left on device\n", "hdiutil: create failed - Permission denied\n",
		"hdiutil: verify failed - Resource busy\n", "unable to read /tmp/Resource busy/source\n",
		dmgBusyDiagnostic + "hdiutil: create failed - No space left on device\n",
	} {
		attempts := 0
		err := retryDMGCreate(context.Background(), func(int) (string, error) {
			attempts++
			return output, failure
		}, func(int, time.Duration) error { t.Fatal("retried a non-busy create failure"); return nil })
		if !errors.Is(err, failure) || attempts != 1 {
			t.Fatalf("non-busy failure changed: attempts=%d err=%v", attempts, err)
		}
	}
	attempts, retries := 0, 0
	err := retryDMGCreate(context.Background(), func(int) (string, error) {
		attempts++
		if attempts == 1 {
			return "hdiutil: create: returning 49168\n" + dmgBusyDiagnostic + "\n", failure
		}
		return "created: private.dmg\n", nil
	}, func(int, time.Duration) error { retries++; return nil })
	if err != nil || attempts != 2 || retries != 1 {
		t.Fatalf("busy-then-success: attempts=%d retries=%d err=%v", attempts, retries, err)
	}
}

func TestDMGCreateExhaustionAndCancellation(t *testing.T) {
	failure := errors.New("tool exit status 1")
	attempts := 0
	var delays []time.Duration
	err := retryDMGCreate(context.Background(), func(int) (string, error) {
		attempts++
		return dmgBusyDiagnostic, failure
	}, func(_ int, delay time.Duration) error { delays = append(delays, delay); return nil })
	if !errors.Is(err, failure) || attempts != 5 || !reflect.DeepEqual(delays, []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}) {
		t.Fatalf("unbounded or lost create failure: attempts=%d delays=%v err=%v", attempts, delays, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	attempts = 0
	err = retryDMGCreate(ctx, func(int) (string, error) {
		attempts++
		return dmgBusyDiagnostic, failure
	}, func(int, time.Duration) error { cancel(); return waitDMGRetry(ctx, time.Hour) })
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("cancellation started another attempt: attempts=%d err=%v", attempts, err)
	}
	err = retryDMGCreate(ctx, func(int) (string, error) { t.Fatal("started a cancelled create"); return "", nil }, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation before the first create")
	}
	cleanup := errors.New("unsafe partial output")
	err = retryDMGCreate(context.Background(), func(int) (string, error) { return dmgBusyDiagnostic, failure }, func(int, time.Duration) error { return cleanup })
	if !errors.Is(err, cleanup) || !errors.Is(err, failure) {
		t.Fatal("retry preparation replaced the original tool failure")
	}
}

func TestDMGRetryWaitObservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- waitDMGRetry(ctx, time.Hour) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("retry wait lost cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("retry wait ignored cancellation")
	}
}

func TestDMGCommandCapturesThroughRegularFiles(t *testing.T) {
	work := t.TempDir()
	command := exec.Command(os.Args[0], "-test.run=^TestDMGLogCommandProcess$")
	command.Env = append(os.Environ(), "GORAZANA_DMG_LOG_HELPER=1")
	var replay bytes.Buffer
	output, err := runDMGCommand(command, work, &replay)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 || !strings.HasPrefix(output, "regular stdout and stderr\n") || !dmgCreateBusy(output) || output != replay.String() {
		t.Fatalf("command capture lost its real descriptors, output or error: output=%q err=%v", output, err)
	}
	logs, err := filepath.Glob(filepath.Join(work, "hdiutil-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatal("command did not use its own private log")
	}
	info, err := os.Lstat(logs[0])
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("command log is not a private regular file")
	}
}

func TestDMGLogCommandProcess(t *testing.T) {
	if os.Getenv("GORAZANA_DMG_LOG_HELPER") != "1" {
		return
	}
	for _, stream := range []*os.File{os.Stdout, os.Stderr} {
		info, err := stream.Stat()
		if err != nil || !info.Mode().IsRegular() {
			os.Exit(24)
		}
	}
	fmt.Fprintln(os.Stdout, "regular stdout and stderr")
	fmt.Fprint(os.Stderr, dmgBusyDiagnostic)
	os.Exit(23)
}

func TestDMGPartialCleanupOnlyRemovesOwnedRegularOutput(t *testing.T) {
	work := t.TempDir()
	output := filepath.Join(work, "partial.dmg")
	if err := newDMGOutput(work, output); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := newDMGOutput(work, output); err == nil {
		t.Fatal("accepted preexisting output before the first attempt")
	}
	if err := removePartialDMG(work, output); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owned partial output survived cleanup")
	}
	outside := filepath.Join(t.TempDir(), "unrelated.dmg")
	if err := os.WriteFile(outside, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removePartialDMG(work, outside); err == nil {
		t.Fatal("accepted cleanup outside the private workspace")
	}
	if err := os.Symlink(outside, output); err != nil {
		t.Fatal(err)
	}
	if err := removePartialDMG(work, output); err == nil {
		t.Fatal("accepted a linked output for cleanup")
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "preserve" {
		t.Fatal("partial cleanup changed an unrelated file")
	}
	if err := os.Remove(output); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(output, 0700); err != nil {
		t.Fatal(err)
	}
	if err := removePartialDMG(work, output); err == nil {
		t.Fatal("accepted a directory as partial output")
	}
}

func TestDMGCreateRejectsExistingOutputBeforeCommands(t *testing.T) {
	work := t.TempDir()
	output := filepath.Join(work, "existing.dmg")
	if err := os.WriteFile(output, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	b := builder{ctx: context.Background(), work: work, root: work, stdout: io.Discard, stderr: io.Discard}
	if err := b.createDMG(filepath.Join(work, "missing-source"), output); err == nil || !strings.Contains(err.Error(), "existing output") {
		t.Fatalf("preexisting output reached image commands: %v", err)
	}
	data, err := os.ReadFile(output)
	if err != nil || string(data) != "preserve" {
		t.Fatal("existing output was changed")
	}
}
