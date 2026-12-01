package packaging

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestDMGImageSizeCountsSparseFilesWithoutFollowingLinks(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "Example.app", "Contents", "MacOS", "example")
	if err := os.MkdirAll(filepath.Dir(binary), 0755); err != nil {
		t.Fatal(err)
	}
	const binaryBytes = 80*dmgMiB + 1
	makeSparseFile(t, binary, binaryBytes)
	logical, capacity, err := dmgImageSize(root)
	if err != nil || logical != binaryBytes || capacity != 193 {
		t.Fatalf("sparse executable needs its full logical size and rounded headroom: bytes=%d MiB=%d err=%v", logical, capacity, err)
	}
	outside := t.TempDir()
	makeSparseFile(t, filepath.Join(outside, "unrelated-application"), 512*dmgMiB)
	if err := os.Symlink(outside, filepath.Join(root, "Applications")); err != nil {
		t.Fatal(err)
	}
	logical, capacity, err = dmgImageSize(root)
	if err != nil || logical < binaryBytes || logical >= binaryBytes+dmgMiB || capacity != 193 {
		t.Fatalf("image sizing followed the external Applications shortcut: bytes=%d MiB=%d err=%v", logical, capacity, err)
	}
}

func TestDMGCapacityRoundsUpAndRejectsOverflow(t *testing.T) {
	for _, test := range []struct{ payload, want int64 }{
		{0, 128}, {48 * dmgMiB, 128}, {48*dmgMiB + 1, 129}, {256 * dmgMiB, 544},
	} {
		actual, err := dmgCapacityMiB(test.payload)
		if err != nil || actual != test.want {
			t.Errorf("capacity for %d bytes: got %d, want %d: %v", test.payload, actual, test.want, err)
		}
	}
	for _, payload := range []int64{-1, math.MaxInt64, (math.MaxInt64-32*dmgMiB-(dmgMiB-1))/2 + 1} {
		if _, err := dmgCapacityMiB(payload); err == nil {
			t.Errorf("accepted invalid or overflowing payload %d", payload)
		}
	}
}

func makeSparseFile(t *testing.T, name string, size int64) {
	t.Helper()
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(size)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("create sparse fixture: %v %v", err, closeErr)
	}
}
