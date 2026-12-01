package packaging

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const dmgMiB int64 = 1 << 20

func (b *builder) createDMG(source, output string) error {
	if err := newDMGOutput(b.work, output); err != nil {
		return err
	}
	logical, megabytes, err := dmgImageSize(source)
	if err != nil {
		return err
	}
	fmt.Fprintf(b.stdout, "native: DMG source logical bytes=%d requested capacity MiB=%d\n", logical, megabytes)
	b.dmgDiagnostics()
	// Retain the source filesystem (APFS on the verified macOS host). Explicit
	// capacity avoids hdiutil's minimal automatic source-folder estimate.
	args := []string{"create", "-volname", b.metadata.Name, "-srcfolder", source, "-size", strconv.FormatInt(megabytes, 10) + "m", "-format", "UDZO", output}
	err = retryDMGCreate(b.ctx, func(attempt int) (string, error) {
		fmt.Fprintf(b.stdout, "native: hdiutil create attempt %d/%d\n", attempt, dmgCreateAttempts)
		return runDMGCommand(b.command(b.root, nil, "hdiutil", args...), b.work, b.stdout)
	}, func(attempt int, delay time.Duration) error {
		b.dmgDiagnostics()
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if err := removePartialDMG(b.work, output); err != nil {
			return err
		}
		fmt.Fprintf(b.stdout, "native: retrying Resource busy DMG creation after %s (attempt %d/%d)\n", delay, attempt+1, dmgCreateAttempts)
		return waitDMGRetry(b.ctx, delay)
	})
	if err != nil {
		if b.ctx.Err() == nil {
			b.dmgDiagnostics()
		}
		return err
	}
	// Verification is mandatory and is never part of the create retry policy.
	if err := b.run(b.root, nil, "hdiutil", "verify", output); err != nil {
		if b.ctx.Err() == nil {
			b.dmgDiagnostics()
		}
		return err
	}
	return nil
}

// Diagnostics must never replace the original create/verify error. Inspect
// both locations because hdiutil may place intermediate data in TMPDIR.
func (b *builder) dmgDiagnostics() {
	if err := b.run(b.work, nil, "df", "-k", b.work, os.TempDir()); err != nil {
		fmt.Fprintf(b.stderr, "native: DMG disk-space diagnostics unavailable: %v\n", err)
	}
	fmt.Fprintln(b.stdout, "native: hdiutil info -plist (diagnostic)")
	if _, err := runDMGCommand(b.command(b.work, nil, "hdiutil", "info", "-plist"), b.work, b.stdout); err != nil {
		fmt.Fprintf(b.stderr, "native: DMG attachment diagnostics unavailable: %v\n", err)
	}
}

func dmgImageSize(root string) (logicalBytes, megabytes int64, err error) {
	info, err := os.Lstat(root)
	if err != nil {
		return 0, 0, err
	}
	if !info.IsDir() {
		return 0, 0, errors.New("native DMG source must be a directory")
	}
	err = filepath.WalkDir(root, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		var size int64
		switch {
		case info.Mode().IsRegular():
			// Logical size counts holes in sparse executables, unlike disk-use
			// estimates. The destination filesystem may allocate those bytes.
			size = info.Size()
		case info.Mode()&os.ModeSymlink != 0:
			// WalkDir does not follow links. Count only the link itself, never
			// the contents of the /Applications installation shortcut.
			target, err := os.Readlink(name)
			if err != nil {
				return err
			}
			size = int64(len(target))
		default:
			return fmt.Errorf("native DMG source contains an unsupported file: %s", name)
		}
		if size < 0 || logicalBytes > math.MaxInt64-size {
			return errors.New("native DMG source size overflows")
		}
		logicalBytes += size
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	megabytes, err = dmgCapacityMiB(logicalBytes)
	return logicalBytes, megabytes, err
}

func dmgCapacityMiB(logicalBytes int64) (int64, error) {
	const overhead = 32 * dmgMiB
	// Include rounding in the overflow bound. This also leaves the requested
	// byte capacity representable if a caller converts the result back to bytes.
	if logicalBytes < 0 || logicalBytes > (math.MaxInt64-overhead-(dmgMiB-1))/2 {
		return 0, errors.New("native DMG capacity overflows")
	}
	megabytes := (2*logicalBytes + overhead + dmgMiB - 1) / dmgMiB
	return max(128, megabytes), nil
}
