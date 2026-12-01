package packaging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const dmgCreateAttempts = 5

// runDMGCommand gives hdiutil real file descriptors rather than output pipes.
// A diskimages-helper child may inherit those descriptors after hdiutil exits;
// waiting for pipe EOF would then keep the packaging command hanging.
func runDMGCommand(cmd *exec.Cmd, work string, output io.Writer) (string, error) {
	log, err := os.CreateTemp(work, "hdiutil-*.log")
	if err != nil {
		return "", err
	}
	cmd.Stdout, cmd.Stderr = log, log
	commandErr := cmd.Run()
	closeErr := log.Close()
	data, readErr := os.ReadFile(log.Name())
	_, replayErr := output.Write(data)
	if err := errors.Join(closeErr, readErr, replayErr); err != nil {
		// A recording failure must not masquerade as a retryable tool error.
		return "", errors.Join(commandErr, err)
	}
	return string(data), commandErr
}

func retryDMGCreate(ctx context.Context, create func(int) (string, error), beforeRetry func(int, time.Duration) error) error {
	for attempt := 1; attempt <= dmgCreateAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		output, err := create(attempt)
		if err == nil {
			return nil
		}
		failure := fmt.Errorf("native hdiutil create failed on attempt %d: %w", attempt, err)
		if cancelled := ctx.Err(); cancelled != nil {
			return errors.Join(failure, cancelled)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || attempt == dmgCreateAttempts || !dmgCreateBusy(output) {
			return failure
		}
		delay := (2 * time.Second) << (attempt - 1)
		if err := beforeRetry(attempt, delay); err != nil {
			return errors.Join(failure, err)
		}
	}
	panic("unreachable DMG retry state")
}

func dmgCreateBusy(output string) bool {
	output = strings.TrimSpace(output)
	_, line, found := strings.Cut(output, "\n")
	for found {
		output = line
		_, line, found = strings.Cut(output, "\n")
	}
	return strings.TrimSpace(output) == "hdiutil: create failed - Resource busy"
}

func waitDMGRetry(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func validateDMGOutput(work, output string) error {
	if !filepath.IsAbs(work) || filepath.Clean(work) != work || filepath.Dir(work) == work || filepath.Clean(output) != output || filepath.Dir(output) != work || filepath.Ext(output) != ".dmg" {
		return errors.New("native DMG output must be the expected file inside its private workspace")
	}
	info, err := os.Lstat(work)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("native DMG workspace must be a directory without a symlink")
	}
	return nil
}

func newDMGOutput(work, output string) error {
	if err := validateDMGOutput(work, output); err != nil {
		return err
	}
	if _, err := os.Lstat(output); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return errors.New("native DMG creation refuses an existing output")
}

func removePartialDMG(work, output string) error {
	if err := validateDMGOutput(work, output); err != nil {
		return err
	}
	info, err := os.Lstat(output)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("native DMG retry refuses to remove a symlink or nonregular output")
	}
	return os.Remove(output)
}
