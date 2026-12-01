package packaging

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"text/template"
)

func TestPublishedMetadataAcceptsCoreApplicationNames(t *testing.T) {
	for _, fixture := range []struct{ name, packaged string }{
		{"MyApp", "myapp"},
		{"1app", "app-1app"},
		{"my-app.v2", "my-app.v2"},
		{"My_App", "my-app"},
		{"CON", "app-con"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			appID := "example.test.team." + fixture.name + "-abcdef0123456789abcd"
			app := publishNativeTemplates(t, map[string]string{
				"AppModule": "example.test/team/" + fixture.name,
				"AppName":   fixture.name, "AppID": appID,
			})
			name := filepath.Join(app, "build", "native", "package.json")
			before, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			var rendered Metadata
			if err := json.Unmarshal(before, &rendered); err != nil {
				t.Fatal(err)
			}
			if rendered.Name != fixture.name || rendered.AppID != appID {
				t.Fatal("published metadata changed Core's application name or identity")
			}
			for _, target := range []string{"linux", "darwin", "windows", "android", "ios"} {
				metadata, err := readMetadata(name, target)
				if err != nil {
					t.Fatalf("%s metadata: %v", target, err)
				}
				if metadata.Name != fixture.packaged || metadata.AppID != appID {
					t.Fatalf("%s resolved name/identity: %+v", target, metadata)
				}
				original, resolved := builder{metadata: rendered}, builder{metadata: metadata}
				if original.mobileID() != resolved.mobileID() {
					t.Fatal("package-name normalization changed mobile installation identity")
				}
			}
			after, err := os.ReadFile(name)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("reading metadata rewrote the published target file")
			}
			startup, err := os.ReadFile(filepath.Join(app, "internal", "nativeinit", "init.go"))
			if err != nil || !strings.Contains(string(startup), `native.Prepare("`+appID+`"`) {
				t.Fatal("runtime storage initialization lost the original AppID")
			}
		})
	}
}

func TestPackageNameIsPortableBoundedAndStable(t *testing.T) {
	for _, fixture := range []struct{ name, packaged string }{
		{"a", "app-a"}, {"My_App.", "my-app"}, {".app", "app-.app"},
		{"CON.txt", "app-con.txt"}, {"LPT9", "app-lpt9"}, {"com0", "com0"},
	} {
		if actual := packageName(fixture.name); actual != fixture.packaged {
			t.Errorf("%q resolved as %q, want %q", fixture.name, actual, fixture.packaged)
		}
	}
	first := packageName(strings.Repeat("a", 100) + "x")
	second := packageName(strings.Repeat("a", 100) + "y")
	if first == second {
		t.Fatal("bounded package names dropped their distinguishing suffix")
	}
	valid := regexp.MustCompile(`^[a-z][a-z0-9.-]{1,79}$`)
	for _, name := range []string{first, second, packageName(".."), packageName("_"), packageName("1app")} {
		if !valid.MatchString(name) || strings.HasSuffix(name, ".") || packageName(name) != name {
			t.Fatalf("resolved name is not portable or stable: %q", name)
		}
	}
}

// Publish the actual declared target files using the released renderer's
// plain text/template contract. No invented package metadata bypasses the
// Native manifest or its template context in this regression.
func publishNativeTemplates(t *testing.T, values map[string]string) string {
	t.Helper()
	data, err := os.ReadFile("../../module.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Target struct {
			Files []struct {
				Source, Destination string
				Template            bool
			}
		}
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	app := t.TempDir()
	for _, file := range manifest.Target.Files {
		source, err := os.ReadFile(filepath.Join("../..", filepath.FromSlash(file.Source)))
		if err != nil {
			t.Fatal(err)
		}
		if file.Template {
			parsed, err := template.New(file.Source).Option("missingkey=error").Parse(string(source))
			if err != nil {
				t.Fatal(err)
			}
			var rendered bytes.Buffer
			if err := parsed.Execute(&rendered, values); err != nil {
				t.Fatal(err)
			}
			source = rendered.Bytes()
		}
		destination := filepath.Join(app, filepath.FromSlash(file.Destination))
		if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, source, 0644); err != nil {
			t.Fatal(err)
		}
	}
	return app
}
