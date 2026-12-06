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
		return PackAssets(filepath.Join(root, "public"), filepath.Join(root, "core/resources"), out, root, []string{"notes"}, nil)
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
	if err := PackAssets(filepath.Join(root, "public"), filepath.Join(root, "resources"), filepath.Join(link, "new"), root, nil, nil); err == nil {
		t.Fatal("accepted symlink in output")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
		t.Fatalf("created directory through output symlink: %v", err)
	}
}

func TestPackAcceptsOnlyExplicitLinkedPackageRoots(t *testing.T) {
	root := t.TempDir()
	source := t.TempDir()
	for _, directory := range []string{filepath.Join(root, "public"), filepath.Join(root, "core", "resources"), filepath.Join(root, "modules"), filepath.Join(source, "resources", "brand", "icons")} {
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "resources", "brand", "icons", "notes.svg"), []byte("<svg/>"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "modules", "notes")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "embedded")
	pack := func(sources map[string]string) error {
		return PackAssets(filepath.Join(root, "public"), filepath.Join(root, "core", "resources"), out, root, []string{"notes"}, sources)
	}
	if err := pack(nil); err == nil {
		t.Fatal("unrecognized package link was accepted")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("rejected link changed output: %v", err)
	}
	if err := pack(map[string]string{"notes": source}); err == nil {
		t.Fatal("destination path incorrectly authorized a package link")
	}
	if err := pack(map[string]string{"notes": link}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(out, "resources", "brand", "icons", "notes.svg")); err != nil || string(data) != "<svg/>" {
		t.Fatalf("recognized package icon missing: %q, %v", data, err)
	}
}
