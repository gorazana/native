package native

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestEmbeddedAssetsAreExtractedAndReusedWithoutChangingDirectory(t *testing.T) {
	assets := fstest.MapFS{
		"public/build/app.js":      {Data: []byte("export const app = true")},
		"resources/views/app.tmpl": {Data: []byte("<html>test</html>")},
	}
	before, _ := os.Getwd()
	dir := t.TempDir()
	public, resources, err := ExtractAssets(assets, dir)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.Getwd()
	if before != after {
		t.Fatal("asset extraction changed process directory")
	}
	if file, err := os.ReadFile(filepath.Join(public, "build", "app.js")); err != nil || string(file) != string(assets["public/build/app.js"].Data) {
		t.Fatalf("public asset: %v", err)
	}
	if _, err := os.Stat(filepath.Join(resources, "views", "app.tmpl")); err != nil {
		t.Fatal(err)
	}
	again, _, err := ExtractAssets(assets, dir)
	if err != nil || again != public {
		t.Fatalf("reuse: %s %v", again, err)
	}
	if err := os.WriteFile(filepath.Join(public, "build", "app.js"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ExtractAssets(assets, dir); err == nil {
		t.Fatal("reused corrupted extracted assets")
	}
}

func TestAssetsRejectIncompleteTreesSymlinksAndEnvironmentFiles(t *testing.T) {
	for _, assets := range []fstest.MapFS{
		{"public/a": {Data: []byte("x")}},
		{"public/a": {Data: []byte("x"), Mode: os.ModeSymlink}, "resources/a": {Data: []byte("x")}},
		{"public/.env": {Data: []byte("x")}, "resources/a": {Data: []byte("x")}},
	} {
		if _, _, err := ExtractAssets(assets, t.TempDir()); err == nil {
			t.Fatal("accepted unsafe asset tree")
		}
	}
}
