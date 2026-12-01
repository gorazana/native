package packaging

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func linuxRequest(t *testing.T) Request {
	t.Helper()
	return Request{Schema: 1, Manager: "npm", Target: "linux", Arch: "amd64", Mode: "local", Format: "deb", Destination: "desktop", OutputDir: filepath.Join(t.TempDir(), "output")}
}

func TestRequestRejectsUnsupportedCapabilities(t *testing.T) {
	request := linuxRequest(t)
	if err := request.Validate("linux", "linux", "amd64"); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Request){
		func(r *Request) { r.Schema = 2 }, func(r *Request) { r.Manager = "npm;echo unsafe" }, func(r *Request) { r.Target = "other" },
		func(r *Request) { r.Arch = "386" }, func(r *Request) { r.Mode = "unknown" }, func(r *Request) { r.Format = "rpm" },
		func(r *Request) { r.Destination = "device" }, func(r *Request) { r.OutputDir = "relative" },
	} {
		candidate := request
		change(&candidate)
		if err := candidate.Validate("linux", "linux", "amd64"); err == nil {
			t.Fatalf("accepted unsupported request %+v", candidate)
		}
	}
	if err := request.Validate("windows", "linux", "amd64"); err == nil {
		t.Fatal("accepted a mismatched fixed task")
	}
	if err := request.Validate("linux", "linux", "arm64"); err == nil {
		t.Fatal("silently selected cross-compilation")
	}
	request.Target, request.Format, request.Destination = "android", "apk", "debug"
	if err := request.Validate("android", "linux", "amd64"); err != nil {
		t.Fatal(err)
	}
	if err := request.Validate("android", "windows", "amd64"); err == nil {
		t.Fatal("advertised an unsupported Android host")
	}
	request.Target, request.Format, request.Destination, request.Arch = "ios", "app.zip", "simulator", "arm64"
	if err := request.Validate("ios", "darwin", "arm64"); err != nil {
		t.Fatal(err)
	}
	if err := request.Validate("ios", "darwin", "amd64"); err == nil {
		t.Fatal("accepted an unimplemented iOS architecture")
	}
}

func TestPublishedContractAndFixturesFollowWireSchema(t *testing.T) {
	var contract Contract
	if err := readJSON("../../stubs/build/native/contract.json.stub", &contract); err != nil {
		t.Fatal(err)
	}
	if contract.Schema != Schema || contract.Wails != WailsVersion || "go"+contract.Go != GoVersion || contract.Goravel != GoravelVersion || contract.Taskfile != "Taskfile.native.yml" || contract.RequestEnv != RequestEnvironment || contract.ArtifactsFile != "artifacts.json" {
		t.Fatal("published contract drifted from implementation")
	}
	for _, capability := range contract.Targets {
		if capability.Verification != "build" {
			t.Fatal("capability claims an unimplemented verification level")
		}
		for _, host := range capability.Hosts {
			hostOS, hostArch, ok := strings.Cut(host, "/")
			if !ok {
				t.Fatal("capability host must be os/arch")
			}
			for _, arch := range capability.Architectures {
				for _, mode := range capability.Modes {
					for _, format := range capability.Formats {
						for _, destination := range capability.Destinations {
							request := Request{Schema: 1, Manager: "npm", Target: capability.Target, Arch: arch, Mode: mode, Format: format, Destination: destination, OutputDir: t.TempDir()}
							if err := request.Validate(capability.Target, hostOS, hostArch); err != nil {
								t.Fatalf("advertised capability is not implemented: %v", err)
							}
						}
					}
				}
			}
		}
	}
	for _, target := range []string{"linux", "ios"} {
		var request Request
		var result Result
		if err := readJSON("../../testdata/packaging/request-"+target+".json", &request); err != nil {
			t.Fatal(err)
		}
		if err := readJSON("../../testdata/packaging/artifacts-"+target+".json", &result); err != nil {
			t.Fatal(err)
		}
		if request.Target != result.Target || request.Arch != result.Arch || request.Mode != result.Mode || request.Destination != result.Destination || request.Schema != result.Schema {
			t.Fatal("wire fixtures disagree")
		}
	}
}

func TestStrictRequestJSONAndNoSideEffectsOnInvalidRequest(t *testing.T) {
	request := linuxRequest(t)
	data, _ := json.Marshal(request)
	path := filepath.Join(t.TempDir(), "request.json")
	for _, invalid := range []string{string(data) + " {}", strings.Replace(string(data), `"schema":1`, `"schema":1,"schema":1`, 1), strings.Replace(string(data), `"schema":1`, `"schema":1,"flags":"-unsafe"`, 1), strings.Repeat(" ", 65537),
		strings.Replace(string(data), `"mode":"local"`, `"mode":"local","MODE":"client"`, 1),
		strings.Replace(string(data), `"mode":"local"`, `"MODE":"local"`, 1),
		strings.Replace(string(data), `"schema":1`, `"schema":2,"SCHEMA":1`, 1),
		strings.Replace(string(data), `"schema":1`, `"ſchema":1`, 1),
	} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		var decoded Request
		if err := readJSON(path, &decoded); err == nil {
			t.Fatalf("accepted invalid request %q", invalid[:min(len(invalid), 120)])
		}
		t.Setenv(RequestEnvironment, path)
		if err := Build(context.Background(), "linux", io.Discard, io.Discard); err == nil {
			t.Fatal("invalid request started a build")
		}
		if _, err := os.Stat(request.OutputDir); !os.IsNotExist(err) {
			t.Fatal("invalid request touched staging")
		}
	}
}

func TestOutputMustBeEmptyAndCannotEncloseSource(t *testing.T) {
	root := t.TempDir()
	if err := emptyOutput(root, filepath.Join(root, "app")); err == nil {
		t.Fatal("accepted output containing application source")
	}
	output := filepath.Join(t.TempDir(), "fresh output with spaces")
	if err := emptyOutput(output, root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, "old.deb"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := emptyOutput(output, root); err == nil {
		t.Fatal("accepted stale output")
	}
	content, err := os.ReadFile(filepath.Join(output, "old.deb"))
	if err != nil || string(content) != "old" {
		t.Fatal("deleted previous output")
	}
}

func TestOutputRejectsSymlinkComponentsBeforeCreatingDirectories(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(outside, alias); err != nil {
		t.Fatal(err)
	}
	if err := emptyOutput(filepath.Join(alias, "new-staging"), filepath.Join(root, "app")); err == nil {
		t.Fatal("accepted a symlink staging ancestor")
	}
	if _, err := os.Stat(filepath.Join(outside, "new-staging")); !os.IsNotExist(err) {
		t.Fatal("created staging through a rejected symlink")
	}
}

func TestResultPublicationChecksFilesAndNeverOverwrites(t *testing.T) {
	output := t.TempDir()
	result := Result{Schema: 1, Target: "linux", Arch: "amd64", Mode: "local", Destination: "desktop", Artifacts: []Artifact{{Path: "package.deb", Format: "deb", Signing: "unsigned"}}}
	if err := publishResult(output, result); err == nil {
		t.Fatal("published a missing artifact")
	}
	if _, err := os.Stat(filepath.Join(output, "artifacts.json")); !os.IsNotExist(err) {
		t.Fatal("failed build published a result")
	}
	if err := os.WriteFile(filepath.Join(output, "package.deb"), []byte("package"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := publishResult(output, result); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(output, "artifacts.json"))
	if err != nil {
		t.Fatal(err)
	}
	result.Mode = "client"
	if err := publishResult(output, result); err == nil {
		t.Fatal("overwrote a previous success marker")
	}
	after, _ := os.ReadFile(filepath.Join(output, "artifacts.json"))
	if string(before) != string(after) {
		t.Fatal("replaced an earlier result")
	}
	result.Artifacts[0].Path = "../escape.deb"
	if err := publishResult(t.TempDir(), result); err == nil {
		t.Fatal("accepted an escaping artifact")
	}
}

func TestHostEnvironmentRemovesTargetCompilationState(t *testing.T) {
	for name, value := range map[string]string{"GOOS": "android", "GOARCH": "arm64", "CGO_ENABLED": "1", "CC": "foreign-cc", "CGO_CFLAGS": "-target foreign", "GOFLAGS": "-tags native", "GOTOOLCHAIN": "auto"} {
		t.Setenv(name, value)
	}
	values := map[string]string{}
	for _, entry := range hostEnvironment(nil) {
		key, value, _ := strings.Cut(entry, "=")
		values[strings.ToUpper(key)] = value
	}
	for _, name := range []string{"GOOS", "GOARCH", "CGO_ENABLED", "CC", "CGO_CFLAGS", "GOFLAGS"} {
		if _, ok := values[name]; ok {
			t.Fatalf("host preparation inherited %s", name)
		}
	}
	if values["GOTOOLCHAIN"] != "local" {
		t.Fatal("host toolchain may drift")
	}
	if values["GOENV"] != "off" {
		t.Fatal("host preparation may inherit persisted target/compiler settings")
	}
	values = map[string]string{}
	for _, entry := range hostEnvironment(map[string]string{"GOOS": "android", "GOARCH": "amd64"}) {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
	}
	if values["GOOS"] != "android" || values["GOARCH"] != "amd64" {
		t.Fatal("target compilation lost its explicit environment")
	}
}

func TestHostGoCommandIgnoresPersistedTargetSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "go.env")
	if err := os.WriteFile(file, []byte("GOOS=android\nGOARCH=arm64\nGOFLAGS=-tags=native\nCC=foreign-cc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", file)
	goCommand := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goCommand += ".exe"
	}
	b := builder{ctx: context.Background(), stderr: io.Discard}
	data, err := b.output(t.TempDir(), nil, goCommand, "env", "GOOS", "GOARCH", "GOFLAGS", "CC")
	if err != nil {
		t.Fatal(err)
	}
	values := strings.Split(strings.ReplaceAll(strings.TrimSuffix(string(data), "\n"), "\r\n", "\n"), "\n")
	if len(values) != 4 || values[0] != runtime.GOOS || values[1] != runtime.GOARCH || values[2] != "" || values[3] == "foreign-cc" {
		t.Fatalf("host command inherited persisted target state: %q", data)
	}
}

func TestStableMobileIdentifierIsIndependentOfDesktopGrammar(t *testing.T) {
	b := builder{metadata: Metadata{AppID: "example.test.app-abcdef123456"}}
	first := b.mobileID()
	if !mobileIDPattern.MatchString(first) || strings.Contains(first, "-") {
		t.Fatal("invalid Android installation identifier")
	}
	if first != b.mobileID() {
		t.Fatal("unstable mobile identifier")
	}
	b.metadata.AppID += "0"
	if first == b.mobileID() {
		t.Fatal("different applications collide")
	}
	b.metadata.MobileApplicationID = "com.example.app"
	if b.mobileID() != "com.example.app" {
		t.Fatal("explicit stable installation identifier ignored")
	}
}

func TestSimulatorArchivePreservesBundleAndExecutableMode(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "example.app")
	if err := os.Mkdir(bundle, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "example"), []byte("executable"), 0755); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "example.app.zip")
	if err := zipBundle(bundle, output); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(output)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if len(reader.File) != 1 || reader.File[0].Name != "example.app/example" {
		t.Fatal("archive lost the .app root")
	}
	if runtime.GOOS != "windows" && reader.File[0].Mode().Perm() != 0755 {
		t.Fatal("archive lost executable permissions")
	}
}

func TestMobileMetadataUsesPlatformValidIdentifiersAndMonotonicVersions(t *testing.T) {
	metadata := Metadata{Schema: 1, AppID: "example-app", Name: "example", Version: "1.2.3", Description: "Example app", Company: "Example", Icon: "build/native/icons/application.png", MobileApplicationID: "com.example.my_app"}
	if err := metadata.ValidateFor("android"); err != nil {
		t.Fatal(err)
	}
	if err := metadata.ValidateFor("ios"); err == nil {
		t.Fatal("accepted an Android-only underscore in an iOS bundle identifier")
	}
	metadata.MobileApplicationID = "com.example.myapp"
	if err := metadata.ValidateFor("ios"); err != nil {
		t.Fatal(err)
	}
	previous := 0
	for _, version := range []string{"0.0.0", "0.0.1", "0.1.0", "1.0.0", "1.2.3", "999.999.999"} {
		code, err := androidVersionCode(version)
		if err != nil {
			t.Fatal(err)
		}
		if code <= previous || code > 2100000000 {
			t.Fatalf("invalid/non-increasing Android version code for %s: %d", version, code)
		}
		previous = code
	}
	code, err := androidVersionCode("1.2.3")
	if err != nil || code != 1002004 {
		t.Fatal("Android version-code mapping changed")
	}
	for _, version := range []string{"1.2.1000", "1000.0.0", "01.2.3", "1.2.-3", "1.2", "1.2.3-beta"} {
		if _, err := androidVersionCode(version); err == nil {
			t.Fatalf("accepted unsupported Android version %q", version)
		}
	}
}

func TestPhysicalResourceIsExclusiveAndCleanupPreservesEdits(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "input.syso")
	destination := filepath.Join(root, "native_windows_amd64.syso")
	if err := os.WriteFile(source, []byte("generated resource"), 0644); err != nil {
		t.Fatal(err)
	}
	cleanup, err := stageResource(source, destination)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "generated resource" {
		t.Fatal("Go's archive packer cannot open the staged resource")
	}
	if _, err := stageResource(source, destination); err == nil {
		t.Fatal("overwrote an existing main-package resource")
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("left generated resource after successful cleanup")
	}
	cleanup, err = stageResource(source, destination)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("application edit"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(); err == nil {
		t.Fatal("deleted an edited resource")
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "application edit" {
		t.Fatal("lost application-owned edits")
	}
}
