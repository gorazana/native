// Package packaging implements Native's versioned build handoff. It has no
// GUI or application-bootstrap imports: this command always runs on the host.
package packaging

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const (
	Schema             = 1
	RequestEnvironment = "GORAZANA_NATIVE_BUILD_REQUEST"
	GoVersion          = "go1.26.11"
	WailsVersion       = "v3.0.0"
	GoravelVersion     = "v1.18.0"
)

// Contract is the capability advertisement consumed by Core. Recipes may be
// present without being listed until their real platform build is verified.
type Contract struct {
	Schema        int          `json:"schema"`
	Wails         string       `json:"wails"`
	Go            string       `json:"go"`
	Goravel       string       `json:"goravel"`
	Taskfile      string       `json:"taskfile"`
	RequestEnv    string       `json:"request_env"`
	ArtifactsFile string       `json:"artifacts_file"`
	Targets       []Capability `json:"targets"`
}

type Capability struct {
	Target        string   `json:"target"`
	Task          string   `json:"task"`
	Hosts         []string `json:"hosts"`
	Architectures []string `json:"architectures"`
	Modes         []string `json:"modes"`
	Formats       []string `json:"formats"`
	Destinations  []string `json:"destinations"`
	Experimental  bool     `json:"experimental"`
	Verification  string   `json:"verification"`
}

// Request contains decisions, never commands, flags, credentials or settings.
type Request struct {
	Schema      int    `json:"schema"`
	Manager     string `json:"manager"`
	Target      string `json:"target"`
	Arch        string `json:"arch"`
	Mode        string `json:"mode"`
	Format      string `json:"format"`
	Destination string `json:"destination"`
	OutputDir   string `json:"output_dir"`
}

type Metadata struct {
	Schema              int    `json:"schema"`
	AppID               string `json:"app_id"`
	Name                string `json:"name"`
	Version             string `json:"version"`
	Description         string `json:"description"`
	Company             string `json:"company"`
	Icon                string `json:"icon"`
	MobileApplicationID string `json:"mobile_application_id"`
}

type Artifact struct {
	Path               string `json:"path"`
	Format             string `json:"format"`
	Signing            string `json:"signing"`
	ApplicationSigning string `json:"application_signing,omitempty"`
}

type Result struct {
	Schema       int        `json:"schema"`
	Target       string     `json:"target"`
	Arch         string     `json:"arch"`
	Mode         string     `json:"mode"`
	Destination  string     `json:"destination"`
	Experimental bool       `json:"experimental"`
	Artifacts    []Artifact `json:"artifacts"`
}

var applicationNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var mobileIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func (r Request) Validate(task, hostOS, hostArch string) error {
	if r.Schema != Schema {
		return errors.New("native build request requires schema 1")
	}
	if r.Manager != "npm" && r.Manager != "pnpm" {
		return errors.New("native build manager must be npm or pnpm")
	}
	if r.Target != task {
		return errors.New("native build request target does not match the fixed task")
	}
	if r.Arch != "amd64" && r.Arch != "arm64" {
		return errors.New("native build architecture must be amd64 or arm64")
	}
	switch r.Mode {
	case "local", "client", "remote-db", "synced":
	default:
		return errors.New("native build mode is unsupported")
	}
	format := map[string]string{"linux": "deb", "darwin": "dmg", "windows": "nsis", "android": "apk", "ios": "app.zip"}[r.Target]
	if format == "" || r.Format != format {
		return fmt.Errorf("native target %q does not implement format %q", r.Target, r.Format)
	}
	switch r.Target {
	case "linux", "darwin", "windows":
		if hostOS != r.Target || hostArch != r.Arch {
			return errors.New("desktop packaging requires a matching operating system and architecture")
		}
		if r.Destination != "desktop" {
			return errors.New("desktop packaging destination must be desktop")
		}
	case "android":
		if hostOS != "linux" && hostOS != "darwin" {
			return errors.New("Android packaging requires Linux or macOS")
		}
		if hostOS == "linux" && hostArch != "amd64" {
			return errors.New("Android's pinned Linux NDK host toolchain requires amd64")
		}
		if r.Destination != "debug" {
			return errors.New("Android packaging implements only the experimental debug destination")
		}
	case "ios":
		if hostOS != "darwin" || hostArch != "arm64" || r.Arch != "arm64" {
			return errors.New("iOS packaging requires an arm64 macOS host and target")
		}
		if r.Destination != "simulator" {
			return errors.New("iOS packaging implements only the experimental simulator destination")
		}
	}
	if !filepath.IsAbs(r.OutputDir) || filepath.Clean(r.OutputDir) != r.OutputDir || filepath.Dir(r.OutputDir) == r.OutputDir {
		return errors.New("native output_dir must be an absolute clean non-root staging directory")
	}
	return nil
}

func (m Metadata) Validate() error {
	if m.Schema != Schema || !idPattern.MatchString(m.AppID) || !applicationNamePattern.MatchString(m.Name) || !versionPattern.MatchString(m.Version) {
		return errors.New("native package metadata requires schema 1, a stable app_id, a file-safe application name and a numeric three-part version")
	}
	for _, value := range []string{m.Company, m.Description} {
		if value == "" || len(value) > 300 || strings.ContainsAny(value, "\r\n\t\x00\"`$<>\\") {
			return errors.New("native package description and company must be plain single-line text")
		}
	}
	if m.Icon != "build/native/icons/application.png" {
		return errors.New("native package icon must use build/native/icons/application.png")
	}
	if m.MobileApplicationID != "" && !mobileIDPattern.MatchString(m.MobileApplicationID) {
		return errors.New("mobile_application_id must be a lowercase reverse-domain Android application ID")
	}
	return nil
}

func (m Metadata) ValidateFor(target string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if target == "ios" && strings.Contains(m.MobileApplicationID, "_") {
		return errors.New("iOS mobile_application_id cannot contain underscores; use a stable identifier valid on both platforms")
	}
	if target == "android" {
		_, err := androidVersionCode(m.Version)
		return err
	}
	return nil
}

func readMetadata(name, target string) (Metadata, error) {
	var metadata Metadata
	if err := readJSON(name, &metadata); err != nil {
		return Metadata{}, err
	}
	if err := metadata.ValidateFor(target); err != nil {
		return Metadata{}, err
	}
	metadata.Name = packageName(metadata.Name)
	return metadata, nil
}

// packageName resolves an already validated application name for all package
// formats. Core's published AppName may start with a digit or contain capitals;
// its AppID is a separate storage/installation identity and is never changed.
func packageName(name string) string {
	resolved := strings.TrimRight(strings.ToLower(strings.ReplaceAll(name, "_", "-")), ".")
	base, _, _ := strings.Cut(resolved, ".")
	reserved := base == "con" || base == "prn" || base == "aux" || base == "nul"
	if len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) && base[3] >= '1' && base[3] <= '9' {
		reserved = true
	}
	// Debian package names need at least two characters; Windows disallows
	// device names even with an extension and trims trailing periods.
	if len(resolved) < 2 || resolved[0] < 'a' || resolved[0] > 'z' || reserved {
		resolved = "app-" + resolved
	}
	if len(resolved) > 80 {
		digest := sha256.Sum256([]byte(name))
		resolved = fmt.Sprintf("%s-%x", resolved[:63], digest[:8])
	}
	return resolved
}

// androidVersionCode preserves semantic-version ordering within the documented
// 0..999 bounds, and gives 0.0.0 a valid positive Android version code.
func androidVersionCode(version string) (int, error) {
	if !versionPattern.MatchString(version) {
		return 0, errors.New("Android version must be canonical major.minor.patch")
	}
	code := 0
	for _, part := range strings.Split(version, ".") {
		value, err := strconv.Atoi(part)
		if err != nil || value > 999 {
			return 0, errors.New("Android version components must be between 0 and 999")
		}
		code = code*1000 + value
	}
	return code + 1, nil
}

func readJSON(name string, value any) error {
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return errors.New("native JSON input must be a regular file at most 64 KiB")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if err := uniqueJSON(json.NewDecoder(bytes.NewReader(data)), reflect.TypeOf(value).Elem()); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("native JSON input: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("native JSON input must contain exactly one object")
	}
	return nil
}

// uniqueJSON requires exact tagged keys. encoding/json otherwise accepts
// case-insensitive aliases (including Unicode folds) for struct field names.
func uniqueJSON(d *json.Decoder, expected reflect.Type) error {
	for expected.Kind() == reflect.Pointer {
		expected = expected.Elem()
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		if expected.Kind() != reflect.Struct {
			return errors.New("native JSON object has the wrong type")
		}
		fields := map[string]reflect.Type{}
		for i := 0; i < expected.NumField(); i++ {
			field := expected.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name != "" && name != "-" {
				fields[name] = field.Type
			}
		}
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("native JSON input contains duplicate object names")
			}
			seen[name] = true
			fieldType, known := fields[name]
			if !known {
				return fmt.Errorf("native JSON input contains unknown field %q", name)
			}
			if err := uniqueJSON(d, fieldType); err != nil {
				return err
			}
		}
	case '[':
		if expected.Kind() != reflect.Slice && expected.Kind() != reflect.Array {
			return errors.New("native JSON array has the wrong type")
		}
		for d.More() {
			if err := uniqueJSON(d, expected.Elem()); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid native JSON input")
	}
	_, err = d.Token()
	return err
}

func emptyOutput(name, root string) error {
	if containsPath(name, root) {
		return errors.New("native staging output must not contain the application source")
	}
	for current := name; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return errors.New("native staging output must not contain symlinks or nondirectories")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	if err := os.MkdirAll(name, 0700); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return err
	}
	same := resolved == name
	if runtime.GOOS == "windows" {
		// EvalSymlinks also expands Windows 8.3 aliases and canonical casing.
		// Every existing component was checked above for symlink/junction
		// reparse points; compare the resulting directory identity, not text.
		originalInfo, originalErr := os.Lstat(name)
		resolvedInfo, resolvedErr := os.Stat(resolved)
		if err := errors.Join(originalErr, resolvedErr); err != nil {
			return err
		}
		same = os.SameFile(originalInfo, resolvedInfo)
	}
	if !same {
		return errors.New("native staging output must not contain symlinks")
	}
	entries, err := os.ReadDir(name)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("native staging output must be empty; old artifacts are never reused")
	}
	return nil
}

func containsPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
