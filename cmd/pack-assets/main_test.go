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

func TestPackageSourcesRejectInvalidAndDuplicateInputs(t *testing.T) {
	for _, value := range []string{"notes", "=modules/notes", "a=modules/a", "Notes=modules/notes", "notes=", "notes= ", "notes=.", "notes=modules/../notes", "notes=modules/notes\x00"} {
		t.Run(value, func(t *testing.T) {
			sources := packageSources{}
			if err := sources.Set(value); err == nil || len(sources) != 0 {
				t.Fatalf("invalid source changed input: %q, %v, %v", value, sources, err)
			}
		})
	}
	sources := packageSources{}
	if err := sources.Set("notes=modules/notes"); err != nil {
		t.Fatal(err)
	}
	if sources["notes"] != filepath.Join("modules", "notes") {
		t.Fatal(sources)
	}
	if err := sources.Set("notes=modules/other"); err == nil {
		t.Fatal("duplicate source owner was accepted")
	}
	if sources["notes"] != filepath.Join("modules", "notes") {
		t.Fatal("duplicate input replaced the original source")
	}
}
