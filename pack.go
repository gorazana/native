package native

import (
	"errors"
	"fmt"
	corehttp "github.com/gorazana/core/http"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PackAssets prepares public/ and resources/ for embedding. Active descriptors
// determine module icon ownership; the Core collector validates and consolidates
// the complete catalogue before any generated tree is changed. Recognized linked
// package roots must be supplied explicitly in sourceDirectories.
func PackAssets(public, resources, output, appRoot string, activeModules []string, sourceDirectories map[string]string) error {
	icons, err := corehttp.BrandIconFiles(appRoot, activeModules, sourceDirectories)
	if err != nil {
		return err
	}
	if filepath.Clean(output) == "." || filepath.Clean(output) == string(filepath.Separator) {
		return errors.New("refusing unsafe asset output directory")
	}
	out, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	for _, source := range []string{public, resources} {
		absolute, err := filepath.Abs(source)
		if err != nil {
			return err
		}
		if treesOverlap(out, absolute) {
			return errors.New("asset input and output trees must not overlap")
		}
	}
	if filepath.Dir(out) == out {
		return errors.New("refusing volume root as asset output")
	}
	if err := checkDirectoryPath(out); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	out, err = filepath.EvalSymlinks(out)
	if err != nil {
		return err
	}
	for name, source := range map[string]string{"public": public, "resources": resources} {
		root, err := filepath.EvalSymlinks(source)
		if err != nil {
			return err
		}
		root, err = filepath.Abs(root)
		if err != nil {
			return err
		}
		if treesOverlap(out, root) {
			return errors.New("resolved asset input and output trees must not overlap")
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return fmt.Errorf("asset source %s is not a directory", name)
		}
		stage, err := os.MkdirTemp(out, ".pack-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		err = filepath.WalkDir(root, func(file string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(root, file)
			if err != nil {
				return err
			}
			if rel == "storage" && name == "public" {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if rel == "hot" && name == "public" {
				return nil
			}
			if strings.HasPrefix(entry.Name(), ".env") {
				return errors.New("environment files cannot be embedded")
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("asset symlinks cannot be embedded: %s", rel)
			}
			dest := filepath.Join(stage, rel)
			if entry.IsDir() {
				return os.MkdirAll(dest, 0755)
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("asset is not a regular file: %s", rel)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			return os.WriteFile(dest, data, 0644)
		})
		if err != nil {
			return err
		}
		dest := filepath.Join(out, name)
		if info, err := os.Lstat(dest); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("asset output cannot be a symlink")
		}
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
		if err := os.Rename(stage, dest); err != nil {
			return err
		}
	}
	iconDirectory := filepath.Join(out, "resources", "brand", "icons")
	if err := os.RemoveAll(iconDirectory); err != nil {
		return err
	}
	if err := os.MkdirAll(iconDirectory, 0755); err != nil {
		return err
	}
	for name, data := range icons {
		if err := os.WriteFile(filepath.Join(iconDirectory, name), data, 0644); err != nil {
			return err
		}
	}
	return nil
}

func treesOverlap(first, second string) bool {
	rel, err := filepath.Rel(first, second)
	if err != nil {
		return false
	}
	if rel == "." || filepath.IsLocal(rel) {
		return true
	}
	rel, err = filepath.Rel(second, first)
	return err == nil && filepath.IsLocal(rel)
}
