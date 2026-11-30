package native

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackConsolidatesOnlyActiveModuleIconsAndRejectsDuplicates(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("public/build/app.js", "frontend")
	write("core/resources/brand/icons/global.svg", "<svg/>")
	write("modules/productivity/notes/module.go", "package notes")
	write("modules/productivity/notes/resources/brand/icons/notes.svg", "<svg/>")
	write("modules/productivity/inactive/module.go", "package inactive")
	write("modules/productivity/inactive/resources/brand/icons/inactive.svg", "<svg/>")
	out := filepath.Join(root, "embedded")
	pack := func() error {
		return PackAssets(filepath.Join(root, "public"), filepath.Join(root, "core/resources"), out, root, []string{"notes"})
	}
	if err := pack(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"global.svg", "notes.svg"} {
		if _, err := os.Stat(filepath.Join(out, "resources/brand/icons", name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "resources/brand/icons/inactive.svg")); !os.IsNotExist(err) {
		t.Fatal("inactive icon was embedded")
	}
	write("modules/productivity/notes/resources/brand/icons/global.svg", "<svg/>")
	if err := pack(); err == nil {
		t.Fatal("duplicate icon name did not fail the pack")
	}
	if _, err := os.Stat(filepath.Join(out, "resources/brand/icons/notes.svg")); err != nil {
		t.Fatal("failed pack damaged prior assets")
	}
}

func TestPackRejectsSymlinkInOutputBeforeCreatingDirectories(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := PackAssets(filepath.Join(root, "public"), filepath.Join(root, "resources"), filepath.Join(link, "new"), root, nil); err == nil {
		t.Fatal("accepted symlink in output")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
		t.Fatalf("created directory through output symlink: %v", err)
	}
}
