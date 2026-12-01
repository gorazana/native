package native

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/goravel/framework/contracts/foundation"
	"github.com/gorazana/core/target"
)

func isolateSettings(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for key, value := range map[string]string{
		"APPDATA": filepath.Join(root, "config"), "LOCALAPPDATA": filepath.Join(root, "data"), "HOME": root,
		"XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_CACHE_HOME": filepath.Join(root, "cache"), "XDG_DATA_HOME": filepath.Join(root, "data"),
		"NATIVE_SETTINGS": "", "NATIVE_MODE": "", "NATIVE_REMOTE_URL": "", "APP_KEY": "", "APP_ENV": "testing", "APP_URL": "",
		"DB_CONNECTION": "", "DB_DATABASE": "", "DB_HOST": "", "DB_PORT": "", "DB_USERNAME": "", "DB_PASSWORD": "", "DB_SSLMODE": "", "DB_SCHEMA": "",
	} {
		t.Setenv(key, value)
	}
	return root
}

func TestPreparePersistsPrivateKeyAndOSDataPaths(t *testing.T) {
	root := isolateSettings(t)
	first, err := Prepare("test-app")
	if err != nil {
		t.Fatal(err)
	}
	expectedData := filepath.Join(root, "data", "test-app")
	if runtime.GOOS == "darwin" {
		expectedData = filepath.Join(root, "Library", "Application Support", "test-app")
	}
	if first.Paths.Data != expectedData || os.Getenv("DB_DATABASE") != filepath.Join(first.Paths.Data, "app.sqlite") || os.Getenv("DB_CONNECTION") != "sqlite" {
		t.Fatalf("incorrect data paths: %+v", first.Paths)
	}
	key := os.Getenv("APP_KEY")
	if len(key) != 32 {
		t.Fatal("key is not valid before host config initialization")
	}
	second, err := Prepare("test-app")
	if err != nil {
		t.Fatal(err)
	}
	if key != os.Getenv("APP_KEY") || first.key != second.key {
		t.Fatal("application key changed between launches")
	}
	for _, name := range []string{"settings.json", "app.key"} {
		info, err := os.Stat(filepath.Join(first.Paths.Config, name))
		if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			t.Fatalf("private %s: %v", name, err)
		}
	}
	if strings.Contains(first.String(), key) {
		t.Fatal("prepared diagnostic exposes a key")
	}
}

func TestPackagedModeOnlyAppliesToFirstInstallation(t *testing.T) {
	isolateSettings(t)
	old := packagedMode
	t.Cleanup(func() { packagedMode = old })
	packagedMode = "local"
	installed, err := Prepare("installed")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(installed.Paths.Config, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	packagedMode = "client"
	t.Setenv("NATIVE_REMOTE_URL", "https://example.test/app")
	upgraded, err := Prepare("installed")
	if err != nil {
		t.Fatal(err)
	}
	if upgraded.Settings.Mode != target.Local {
		t.Fatal("package upgrade replaced the installation's selected mode")
	}
	after, err := os.ReadFile(filepath.Join(installed.Paths.Config, "settings.json"))
	if err != nil || string(before) != string(after) {
		t.Fatal("package upgrade rewrote private settings")
	}
	fresh, err := Prepare("fresh")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Settings.Mode != target.Client {
		t.Fatal("new installation ignored the packaged mode")
	}
	if _, err := os.Stat(filepath.Join(fresh.Paths.Config, "app.key")); !os.IsNotExist(err) {
		t.Fatal("client package created a persistent application key")
	}
	t.Setenv("NATIVE_MODE", "local")
	overridden, err := Prepare("fresh")
	if err != nil || overridden.Settings.Mode != target.Local {
		t.Fatal("explicit process mode lost precedence")
	}
}

func TestMobileSandboxRootsResolveOSAliases(t *testing.T) {
	root := t.TempDir()
	physical := filepath.Join(root, "physical")
	if err := os.Mkdir(physical, 0700); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(physical)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(physical, alias); err != nil {
		t.Fatal(err)
	}
	config, cache, data, err := sandboxRoots(filepath.Join(alias, "config"), filepath.Join(alias, "cache"), filepath.Join(alias, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if config != filepath.Join(physical, "config") || cache != filepath.Join(physical, "cache") || data != filepath.Join(physical, "data") {
		t.Fatal("mobile sandbox kept an operating-system path alias")
	}
	if _, _, _, err := sandboxRoots("relative", cache, data); err == nil {
		t.Fatal("accepted a relative mobile sandbox")
	}
}

func TestClientHasOnlySettingsAndCacheAndNeverCallsBackend(t *testing.T) {
	isolateSettings(t)
	t.Setenv("NATIVE_MODE", "client")
	t.Setenv("NATIVE_REMOTE_URL", "https://example.test/app")
	p, err := Prepare("client-app")
	if err != nil {
		t.Fatal(err)
	}
	localState := []string{p.Paths.Storage, filepath.Join(p.Paths.Data, "app.sqlite"), filepath.Join(p.Paths.Config, "app.key")}
	if p.Paths.Data != p.Paths.Cache && p.Paths.Data != p.Paths.Config {
		localState = append(localState, p.Paths.Data)
	}
	for _, file := range localState {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("client created local app state: %s: %v", file, err)
		}
	}
	if os.Getenv("DB_CONNECTION") != "" || os.Getenv("DB_DATABASE") != "" {
		t.Fatal("client configured a database")
	}
	if len(os.Getenv("APP_KEY")) != 32 {
		t.Fatal("host config needs an ephemeral key even when backend will not boot")
	}
	backend, err := OpenBackend(p, func(target.Options) foundation.Application { t.Fatal("client called backend factory"); return nil })
	if err != nil || backend != nil {
		t.Fatalf("client backend: %v %v", backend, err)
	}
}

func TestRemoteDBUsesConfiguredPostgreSQLAndLocalStorage(t *testing.T) {
	isolateSettings(t)
	s := DefaultSettings("remote-app")
	s.Mode = target.RemoteDB
	s.Database.Host, s.Database.Database, s.Database.Username = "database.example.test", "app", "app"
	s.Database.Password = "synthetic-test-value"
	file := filepath.Join(t.TempDir(), "settings.json")
	data, _ := json.Marshal(s)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATIVE_SETTINGS", file)
	p, err := Prepare("remote-app")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("DB_CONNECTION") != "postgres" || os.Getenv("DB_DATABASE") != "app" || os.Getenv("DB_SSLMODE") != "verify-full" {
		t.Fatal("PostgreSQL settings were not applied before config")
	}
	if _, err := os.Stat(filepath.Join(p.Paths.Data, "app.sqlite")); !os.IsNotExist(err) {
		t.Fatal("remote-db created a SQLite database")
	}
	if _, err := os.Stat(p.Paths.Storage); err != nil {
		t.Fatal(err)
	}
	if p.Paths.Storage == filepath.Join(p.Paths.Data, "storage") {
		t.Fatal("remote database shares local session storage")
	}
	firstStorage := p.Paths.Storage
	s.Database.Password = "rotated-synthetic-value"
	data, _ = json.Marshal(s)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	rotated, err := Prepare("remote-app")
	if err != nil || rotated.Paths.Storage != firstStorage {
		t.Fatal("password rotation changed database storage identity")
	}
	s.Database.Database = "another-app"
	data, _ = json.Marshal(s)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	other, err := Prepare("remote-app")
	if err != nil || other.Paths.Storage == firstStorage {
		t.Fatal("another account database reused file sessions")
	}
}

func TestInvalidConfigurationFailsBeforeBackendAndDoesNotReplaceKey(t *testing.T) {
	isolateSettings(t)
	for _, input := range []string{`{"mode":"unknown"}`, `{"mode":"client"}`, `{"mode":"client","remote_url":"http://remote.test"}`, `{"backend_origin":"https://native.invalid/path"}`, `{"unrecognized":true}`, `{} {}`} {
		if _, err := DecodeSettings(strings.NewReader(input), "app"); err == nil {
			t.Fatalf("accepted invalid settings: %s", input)
		}
	}
	for _, appID := range []string{"../escape", "a/b", "", ".."} {
		if _, err := Prepare(appID); err == nil {
			t.Fatalf("accepted application ID %q", appID)
		}
	}
	p, err := Prepare("invalid-key")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(p.Paths.Config, "app.key")
	if err := os.WriteFile(file, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare("invalid-key"); err == nil {
		t.Fatal("replaced invalid key")
	}
	if content, _ := os.ReadFile(file); string(content) != "corrupt" {
		t.Fatal("invalid key was modified")
	}
}

func TestUnsafePathsAndSettingsPermissionsRefused(t *testing.T) {
	isolateSettings(t)
	dataEnv := "XDG_DATA_HOME"
	if runtime.GOOS == "windows" {
		dataEnv = "LOCALAPPDATA"
	} else if runtime.GOOS == "darwin" {
		dataEnv = "HOME"
	}
	t.Setenv(dataEnv, "relative")
	if _, err := Prepare("app"); err == nil {
		t.Fatal("accepted relative data path")
	}
	t.Setenv(dataEnv, filepath.Join(t.TempDir(), "data"))
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATIVE_SETTINGS", file)
	if runtime.GOOS != "windows" {
		if _, err := Prepare("app"); err == nil {
			t.Fatal("accepted world-readable settings")
		}
	}
	link := filepath.Join(t.TempDir(), "settings.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATIVE_SETTINGS", link)
	if _, err := Prepare("app"); err == nil {
		t.Fatal("accepted symlink settings")
	}
	t.Setenv("NATIVE_SETTINGS", "")
	paths, err := appPaths("nested-link")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.Storage, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(paths.Storage, "framework")); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare("nested-link"); err == nil {
		t.Fatal("accepted symlink inside storage")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("wrote through storage symlink before rejection")
	}
}
