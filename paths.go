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
	if runtime.GOOS == "darwin" {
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
	for _, base := range []string{config, cache, data} {
		if !filepath.IsAbs(base) || filepath.Clean(base) != base {
			return Paths{}, errors.New("native operating-system data, config and cache roots must be absolute clean paths")
		}
	}
	p := Paths{Config: filepath.Join(config, appID), Cache: filepath.Join(cache, appID), Data: filepath.Join(data, appID)}
	p.Storage = filepath.Join(p.Data, "storage")
	return p, nil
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
