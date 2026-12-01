package native

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/goravel/framework/contracts/config"
	"github.com/gorazana/core/target"
)

type Prepared struct {
	Settings Settings
	Paths    Paths
	key      string
}

type PrepareOption func(*prepareOptions)
type prepareOptions struct{ assets fs.FS }

// packagedMode is set by Native's packaging command with -ldflags -X. It is a
// nonsecret first-install default, never an override of an existing private
// settings file. Legacy builds keep their original local default.
var packagedMode = "local"

// WithAssets supplies a filesystem containing public/ and resources/. The
// generated native entry embeds it at build time; no working-directory change
// or repository checkout is needed by a packaged application.
func WithAssets(assets fs.FS) PrepareOption {
	return func(options *prepareOptions) { options.assets = assets }
}

// Prepare must run from an import of the host config package, before its init
// functions. It prepares the process environment as well as later target
// configuration; setting APP_KEY only in main is too late for Goravel.
func Prepare(appID string, options ...PrepareOption) (*Prepared, error) {
	opts := prepareOptions{}
	for _, option := range options {
		option(&opts)
	}
	paths, err := appPaths(appID)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{paths.Config, paths.Cache} {
		if err := privateDirectory(dir); err != nil {
			return nil, err
		}
	}
	settingsPath := os.Getenv("NATIVE_SETTINGS")
	if settingsPath == "" {
		settingsPath = filepath.Join(paths.Config, "settings.json")
	}
	if !filepath.IsAbs(settingsPath) || filepath.Clean(settingsPath) != settingsPath {
		return nil, errors.New("NATIVE_SETTINGS must be an absolute clean path")
	}
	s := DefaultSettings(appID)
	data, err := readPrivateFile(settingsPath)
	if err == nil {
		s, err = DecodeSettings(strings.NewReader(string(data)), appID)
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else {
		s.Mode = target.Mode(packagedMode)
	}
	if mode := os.Getenv("NATIVE_MODE"); mode != "" {
		s.Mode = target.Mode(mode)
	}
	if remote := os.Getenv("NATIVE_REMOTE_URL"); remote != "" {
		s.RemoteURL = remote
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if errors.Is(err, os.ErrNotExist) {
		encoded, _ := json.MarshalIndent(s, "", "  ")
		if err := createPrivateFile(settingsPath, append(encoded, '\n')); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if s.Mode == target.RemoteDB {
		// Session IDs must never cross account databases when the configured
		// mode or PostgreSQL endpoint changes. Credentials are excluded from
		// the path identity; normal password rotation preserves the same store.
		db := s.Database
		identity, _ := json.Marshal([]string{db.Host, strconv.Itoa(db.Port), db.Database, db.Schema, db.Username})
		digest := sha256.Sum256(identity)
		paths.Storage = filepath.Join(paths.Data, "remote-db", hex.EncodeToString(digest[:]), "storage")
	}
	p := &Prepared{Settings: s, Paths: paths}
	if s.Mode == target.Client {
		p.key, err = randomKey()
	} else {
		for _, dir := range []string{paths.Data, paths.Storage, filepath.Join(paths.Storage, "framework", "sessions"), filepath.Join(paths.Storage, "logs")} {
			if err := privateDirectory(dir); err != nil {
				return nil, err
			}
		}
		p.key, err = persistedKey(filepath.Join(paths.Config, "app.key"))
		if err == nil && opts.assets != nil {
			p.Paths.Public, p.Paths.Resources, err = ExtractAssets(opts.assets, paths.Data)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := p.prepareEnvironment(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Prepared) prepareEnvironment() error {
	env := map[string]string{"APP_KEY": p.key, "APP_ENV": "production"}
	if p.Settings.Mode != target.Client {
		if p.Settings.Tenant == nil {
			env["APP_URL"] = p.Settings.BackendOrigin
		}
		if p.Settings.Mode == target.RemoteDB {
			db := p.Settings.Database
			env["DB_CONNECTION"], env["DB_HOST"], env["DB_PORT"] = "postgres", db.Host, strconv.Itoa(db.Port)
			env["DB_DATABASE"], env["DB_USERNAME"], env["DB_PASSWORD"], env["DB_SSLMODE"], env["DB_SCHEMA"] = db.Database, db.Username, db.Password, db.SSLMode, db.Schema
		} else {
			env["DB_CONNECTION"], env["DB_DATABASE"] = "sqlite", filepath.Join(p.Paths.Data, "app.sqlite")
		}
	}
	for key, value := range env {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	return nil
}

func (p *Prepared) TargetOptions() target.Options {
	return target.Options{Name: "native", Mode: p.Settings.Mode,
		Paths:     target.Paths{Storage: p.Paths.Storage, Public: p.Paths.Public, Resources: p.Paths.Resources},
		Configure: p.Configure,
	}
}

// Configure applies the prepared process settings before providers open stores.
func (p *Prepared) Configure(c config.Config) error {
	if p == nil || p.Settings.Mode == target.Client {
		return errors.New("native client mode must not configure a backend")
	}
	if err := p.Settings.Validate(); err != nil {
		return err
	}
	c.Add("app.key", p.key)
	// Tenancy derives its landlord hosts from http.url. A pinned tenant host
	// must never become a landlord host as a side effect of this adapter.
	if p.Settings.Tenant == nil {
		c.Add("http.url", p.Settings.BackendOrigin)
	}
	c.Add("session.files", filepath.Join(p.Paths.Storage, "framework", "sessions"))
	if p.Settings.Mode == target.RemoteDB {
		db := p.Settings.Database
		c.Add("database.default", "postgres")
		for key, value := range map[string]any{"host": db.Host, "port": db.Port, "database": db.Database, "username": db.Username, "password": db.Password, "sslmode": db.SSLMode, "schema": db.Schema} {
			c.Add("database.connections.postgres."+key, value)
		}
	} else {
		c.Add("database.default", "sqlite")
		c.Add("database.connections.sqlite.database", filepath.Join(p.Paths.Data, "app.sqlite"))
	}
	return nil
}

func randomKey() (string, error) {
	data := make([]byte, 24)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func persistedKey(file string) (string, error) {
	data, err := readPrivateFile(file)
	if errors.Is(err, os.ErrNotExist) {
		key, keyErr := randomKey()
		if keyErr != nil {
			return "", keyErr
		}
		if err := createPrivateFile(file, []byte(key+"\n")); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		data, err = readPrivateFile(file)
	}
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(data))
	decoded, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(decoded) != 24 || len(key) != 32 {
		return "", errors.New("native persisted application key is invalid; it was not replaced")
	}
	return key, nil
}

func readPrivateFile(file string) ([]byte, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 64<<10 {
		return nil, errors.New("native settings/key must be a regular file smaller than 64 KiB")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("native settings/key file must be private (mode 0600)")
	}
	return os.ReadFile(file)
}

func createPrivateFile(file string, data []byte) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	syncErr, closeErr := f.Sync(), f.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}

func (p Prepared) String() string {
	return fmt.Sprintf("native mode=%s config=%s data=%s", p.Settings.Mode, p.Paths.Config, p.Paths.Data)
}
