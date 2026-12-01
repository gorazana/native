package native

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

type Paths struct {
	Config    string
	Cache     string
	Data      string
	Storage   string
	Public    string
	Resources string
}

var appIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

func appPaths(appID string) (Paths, error) {
	if !appIDPattern.MatchString(appID) || appID == "." || appID == ".." {
		return Paths{}, errors.New("native application identifier must be a simple stable name")
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return Paths{}, err
	}
	data := os.Getenv("XDG_DATA_HOME")
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		data = config
	}
	if runtime.GOOS == "windows" {
		data = os.Getenv("LOCALAPPDATA")
	}
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Paths{}, err
		}
		data = filepath.Join(home, ".local", "share")
	}
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		// The Android host sets these roots before System.loadLibrary starts Go.
		// iOS provides HOME before its Go archive starts. Resolve only the OS
		// sandbox root here; privateDirectory still rejects symlinks within it.
		var err error
		config, cache, data, err = sandboxRoots(config, cache, data)
		if err != nil {
			return Paths{}, err
		}
	}
	for _, base := range []string{config, cache, data} {
		if !filepath.IsAbs(base) || filepath.Clean(base) != base {
			return Paths{}, errors.New("native operating-system data, config and cache roots must be absolute clean paths")
		}
	}
	p := Paths{Config: filepath.Join(config, appID), Cache: filepath.Join(cache, appID), Data: filepath.Join(data, appID)}
	p.Storage = filepath.Join(p.Data, "storage")
	return p, nil
}

func sandboxRoots(config, cache, data string) (string, string, string, error) {
	// iOS commonly exposes /var as an OS-managed symlink. Resolve the existing
	// ancestor, then retain the not-yet-created application subdirectories.
	resolve := func(name string) (string, error) {
		if !filepath.IsAbs(name) || filepath.Clean(name) != name {
			return "", errors.New("native mobile sandbox roots must be absolute clean paths")
		}
		ancestor := name
		for {
			if _, err := os.Lstat(ancestor); err == nil {
				resolved, err := filepath.EvalSymlinks(ancestor)
				if err != nil {
					return "", err
				}
				rel, err := filepath.Rel(ancestor, name)
				if err != nil {
					return "", err
				}
				return filepath.Join(resolved, rel), nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			if filepath.Dir(ancestor) == ancestor {
				return "", errors.New("native mobile sandbox has no existing root")
			}
			ancestor = filepath.Dir(ancestor)
		}
	}
	for _, value := range []*string{&config, &cache, &data} {
		resolved, err := resolve(*value)
		if err != nil {
			return "", "", "", err
		}
		*value = resolved
	}
	return config, cache, data, nil
}

func checkDirectoryPath(name string) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return errors.New("native path must be absolute and clean")
	}
	for current := name; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("native path contains a non-directory or symlink: %s", current)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	return nil
}

func privateDirectory(name string) error {
	if err := checkDirectoryPath(name); err != nil {
		return err
	}
	if err := os.MkdirAll(name, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("native path is not a regular directory: %s", name)
	}
	return os.Chmod(name, 0700)
}
