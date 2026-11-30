package native

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ExtractAssets materializes the embedded public/ and resources/ trees in an
// immutable content-addressed directory. Mutable application state is never
// placed inside this directory. Existing content is verified before reuse.
func ExtractAssets(assets fs.FS, dataDirectory string) (public, resources string, err error) {
	if assets == nil {
		return "", "", errors.New("native assets are required")
	}
	for _, root := range []string{"public", "resources"} {
		info, err := fs.Stat(assets, root)
		if err != nil || !info.IsDir() {
			return "", "", fmt.Errorf("native assets require %s/: build frontend and pack assets first", root)
		}
	}
	digest, err := assetDigest(assets)
	if err != nil {
		return "", "", err
	}
	base := filepath.Join(dataDirectory, "assets")
	if err := privateDirectory(base); err != nil {
		return "", "", err
	}
	destination := filepath.Join(base, digest)
	if info, err := os.Lstat(destination); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", "", errors.New("native asset destination is not a regular directory")
		}
		actual, err := assetDigest(os.DirFS(destination))
		if err != nil || actual != digest {
			return "", "", errors.New("native extracted assets failed integrity verification")
		}
		return filepath.Join(destination, "public"), filepath.Join(destination, "resources"), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	staging, err := os.MkdirTemp(base, ".prepare-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(staging)
	for _, tree := range []string{"public", "resources"} {
		err = fs.WalkDir(assets, tree, func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !fs.ValidPath(name) || entry.Type()&fs.ModeSymlink != 0 {
				return errors.New("native asset paths must be regular and relative")
			}
			file := filepath.Join(staging, filepath.FromSlash(name))
			if entry.IsDir() {
				return os.MkdirAll(file, 0700)
			}
			if !entry.Type().IsRegular() {
				return errors.New("native assets cannot contain special files")
			}
			data, err := fs.ReadFile(assets, name)
			if err != nil {
				return err
			}
			return os.WriteFile(file, data, 0600)
		})
		if err != nil {
			return "", "", err
		}
	}
	if err := os.Rename(staging, destination); err != nil {
		// A simultaneous first launch may have published the identical tree.
		actual, checkErr := assetDigest(os.DirFS(destination))
		if checkErr != nil || actual != digest {
			return "", "", err
		}
	}
	return filepath.Join(destination, "public"), filepath.Join(destination, "resources"), nil
}

func assetDigest(assets fs.FS) (string, error) {
	hash := sha256.New()
	for _, tree := range []string{"public", "resources"} {
		if err := fs.WalkDir(assets, tree, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !fs.ValidPath(name) || entry.Type()&fs.ModeSymlink != 0 {
				return errors.New("native assets reject symlinks or invalid paths")
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return errors.New("native assets reject non-regular files")
			}
			if strings.HasPrefix(path.Base(name), ".env") {
				return errors.New("native assets cannot contain environment files")
			}
			file, err := assets.Open(name)
			if err != nil {
				return err
			}
			info, err := file.Stat()
			if err != nil {
				file.Close()
				return err
			}
			fmt.Fprintf(hash, "%s\x00%d\x00", name, info.Size())
			_, copyErr := io.Copy(hash, file)
			return errors.Join(copyErr, file.Close())
		}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
