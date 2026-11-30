package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackReplacesGeneratedTreesAndExcludesMutableData(t *testing.T) {
	root := t.TempDir()
	public, resources, output := filepath.Join(root, "public"), filepath.Join(root, "resources"), filepath.Join(root, "out")
	for _, directory := range []string{public, filepath.Join(public, "storage"), resources} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{filepath.Join(public, "app.js"): "frontend", filepath.Join(public, "hot"): "http://dev.test", filepath.Join(public, "storage", "private.txt"): "upload", filepath.Join(resources, "app.gohtml"): "view"} {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := pack(public, resources, output); err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"hot", "storage"} {
		if _, err := os.Stat(filepath.Join(output, "public", excluded)); !os.IsNotExist(err) {
			t.Fatalf("included %s", excluded)
		}
	}
	if err := os.Remove(filepath.Join(public, "app.js")); err != nil {
		t.Fatal(err)
	}
	if err := pack(public, resources, output); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(output, "public", "app.js")); !os.IsNotExist(err) {
		t.Fatal("stale asset survived rebuild")
	}
	if err := pack(public, resources, public); err == nil {
		t.Fatal("accepted overlapping input/output")
	}
}
