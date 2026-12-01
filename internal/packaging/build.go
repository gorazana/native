package packaging

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type builder struct {
	ctx                       context.Context
	root, work, assets, wails string
	request                   Request
	metadata                  Metadata
	stdout, stderr            io.Writer
}

// Build implements one fixed Taskfile entry. Result publication happens only
// after the requested platform package exists and all commands have succeeded.
func Build(ctx context.Context, task string, stdout, stderr io.Writer) error {
	requestPath := os.Getenv(RequestEnvironment)
	if !filepath.IsAbs(requestPath) || filepath.Clean(requestPath) != requestPath {
		return fmt.Errorf("%s must name an absolute clean JSON request file", RequestEnvironment)
	}
	var request Request
	if err := readJSON(requestPath, &request); err != nil {
		return err
	}
	if err := request.Validate(task, runtime.GOOS, runtime.GOARCH); err != nil {
		return err
	}
	if runtime.Version() != GoVersion {
		return fmt.Errorf("native packaging requires %s; helper uses %s", GoVersion, runtime.Version())
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	var metadata Metadata
	if err := readJSON(filepath.Join(root, "build", "native", "package.json"), &metadata); err != nil {
		return err
	}
	if err := metadata.ValidateFor(request.Target); err != nil {
		return err
	}
	if err := emptyOutput(request.OutputDir, root); err != nil {
		return err
	}
	wails, err := exec.LookPath("wails3")
	if err != nil {
		return fmt.Errorf("install the pinned Wails CLI: go install github.com/wailsapp/wails/v3/cmd/wails3@%s: %w", WailsVersion, err)
	}
	info, err := buildinfo.ReadFile(wails)
	if err != nil || info.Main.Path != "github.com/wailsapp/wails/v3" || info.Main.Version != WailsVersion || info.Main.Replace != nil {
		return fmt.Errorf("native packaging requires a go-installed Wails CLI exactly %s", WailsVersion)
	}
	work, err := os.MkdirTemp(filepath.Dir(request.OutputDir), ".native-package-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	b := &builder{ctx: ctx, root: root, work: work, assets: filepath.Join(work, "build"), wails: wails, request: request, metadata: metadata, stdout: stdout, stderr: stderr}
	if err := b.verifyModules(); err != nil {
		return err
	}
	// Host preparation precedes every target environment. native-assets imports
	// the application's ordinary bootstrap and must be executable on this host.
	if err := b.frontend(); err != nil {
		return err
	}
	if err := b.run(root, nil, "go", "run", "./cmd/native-assets"); err != nil {
		return err
	}
	if err := b.generateAssets(); err != nil {
		return err
	}
	var artifact Artifact
	switch task {
	case "linux":
		artifact, err = b.linux()
	case "darwin":
		artifact, err = b.darwin()
	case "windows":
		artifact, err = b.windows()
	case "android":
		artifact, err = b.android()
	case "ios":
		artifact, err = b.ios()
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result := Result{Schema: Schema, Target: task, Arch: request.Arch, Mode: request.Mode, Destination: request.Destination,
		Experimental: task == "android" || task == "ios", Artifacts: []Artifact{artifact}}
	return publishResult(request.OutputDir, result)
}

func (b *builder) frontend() error {
	if runtime.GOOS == "windows" {
		// npm and pnpm publish .cmd shims on Windows. All words here are fixed;
		// the validated manager is the only selection, never a shell fragment.
		return b.run(b.root, nil, "cmd.exe", "/d", "/c", b.request.Manager, "run", "build")
	}
	return b.run(b.root, nil, b.request.Manager, "run", "build")
}

func (b *builder) verifyModules() error {
	for path, version := range map[string]string{"github.com/wailsapp/wails/v3": WailsVersion, "github.com/goravel/framework": GoravelVersion} {
		data, err := b.output(b.root, nil, "go", "list", "-m", "-json", path)
		if err != nil {
			return err
		}
		var module struct {
			Path, Version string
			Replace       *json.RawMessage
		}
		if err := json.Unmarshal(data, &module); err != nil {
			return err
		}
		if module.Path != path || module.Version != version || module.Replace != nil {
			return fmt.Errorf("native packaging requires %s exactly %s without a replacement", path, version)
		}
	}
	data, err := b.output(b.root, nil, "go", "env", "GOVERSION")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) != GoVersion {
		return fmt.Errorf("native packaging requires the go command exactly %s", GoVersion)
	}
	return nil
}

func hostEnvironment(overrides map[string]string) []string {
	clear := map[string]bool{"GOOS": true, "GOARCH": true, "CGO_ENABLED": true, "CC": true, "CXX": true, "CGO_CFLAGS": true, "CGO_CPPFLAGS": true, "CGO_CXXFLAGS": true, "CGO_LDFLAGS": true, "GOFLAGS": true}
	values := map[string]string{}
	for _, item := range os.Environ() {
		key, value, ok := strings.Cut(item, "=")
		if ok && !clear[strings.ToUpper(key)] {
			values[key] = value
		}
	}
	values["GOTOOLCHAIN"] = "local"
	// Empty environment variables fall back to `go env -w` settings. Disable
	// that file so a persisted GOFLAGS/GOOS/CC cannot change host preparation.
	// Explicitly exported module proxy/private settings remain available.
	values["GOENV"] = "off"
	for key, value := range overrides {
		values[key] = value
	}
	result := make([]string, 0, len(values))
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}

func (b *builder) command(dir string, env map[string]string, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(b.ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, hostEnvironment(env), b.stderr
	return cmd
}
func (b *builder) run(dir string, env map[string]string, name string, args ...string) error {
	fmt.Fprintf(b.stdout, "native: %s\n", filepath.Base(name))
	cmd := b.command(dir, env, name, args...)
	cmd.Stdout = b.stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("native %s failed: %w", filepath.Base(name), err)
	}
	return nil
}
func (b *builder) output(dir string, env map[string]string, name string, args ...string) ([]byte, error) {
	data, err := b.command(dir, env, name, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("native %s failed: %w", filepath.Base(name), err)
	}
	return data, nil
}

func (b *builder) mobileID() string {
	if b.metadata.MobileApplicationID != "" {
		return b.metadata.MobileApplicationID
	}
	digest := sha256.Sum256([]byte(b.metadata.AppID))
	return "app.gorazana.x" + hex.EncodeToString(digest[:12])
}
func (b *builder) filename() string {
	return b.metadata.Name + "-" + b.request.Target + "-" + b.request.Arch + "-" + b.request.Mode
}

func (b *builder) generateAssets() error {
	identifier := "app." + b.metadata.AppID
	if b.request.Target == "android" || b.request.Target == "ios" {
		identifier = b.mobileID()
	}
	args := []string{"generate", "build-assets", "-dir", b.assets, "-name", b.metadata.Name, "-binaryname", b.metadata.Name,
		"-productname", b.metadata.Name, "-productdescription", b.metadata.Description, "-productversion", b.metadata.Version,
		"-productcompany", b.metadata.Company, "-productidentifier", identifier, "-productcomments", "Native application", "-silent"}
	if err := b.run(b.root, nil, b.wails, args...); err != nil {
		return err
	}
	icon := filepath.Join(b.root, filepath.FromSlash(b.metadata.Icon))
	if _, err := regularFile(icon); err != nil {
		return err
	}
	return b.run(b.root, nil, b.wails, "generate", "icons", "-input", icon, "-macfilename", filepath.Join(b.assets, "darwin", "icons.icns"), "-windowsfilename", filepath.Join(b.assets, "windows", "icon.ico"))
}

func (b *builder) compile(output string, env map[string]string, extra ...string) error {
	flags := "-s -w -X github.com/gorazana/native.packagedMode=" + b.request.Mode
	if b.request.Target == "windows" {
		flags += " -H windowsgui"
	}
	args := []string{"build", "-tags", "native,production", "-trimpath", "-buildvcs=false", "-ldflags", flags}
	args = append(args, extra...)
	args = append(args, "-o", output, "./cmd/native")
	return b.run(b.root, env, "go", args...)
}

func (b *builder) collect(source, suffix, format, signing string) (Artifact, error) {
	name := b.filename() + suffix
	if err := copyFile(source, filepath.Join(b.request.OutputDir, name), 0644); err != nil {
		return Artifact{}, err
	}
	return Artifact{Path: name, Format: format, Signing: signing}, nil
}

func regularFile(name string) (os.FileInfo, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("native artifact is not a nonempty regular file: %s", name)
	}
	return info, nil
}
func copyFile(source, destination string, mode os.FileMode) error {
	if _, err := regularFile(source); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}
func writeFile(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	return os.WriteFile(name, data, 0644)
}
func publishResult(output string, result Result) error {
	for _, artifact := range result.Artifacts {
		if !filepath.IsLocal(artifact.Path) || filepath.Base(artifact.Path) != artifact.Path {
			return errors.New("native artifact path must name a relative file")
		}
		if _, err := regularFile(filepath.Join(output, artifact.Path)); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(output, ".artifacts-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0644); err != nil {
		file.Close()
		return err
	}
	_, writeErr := file.Write(append(data, '\n'))
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	// A hard link publishes a complete file atomically and fails if a previous
	// result appeared. It never overwrites another request's success marker.
	return os.Link(file.Name(), filepath.Join(output, "artifacts.json"))
}
