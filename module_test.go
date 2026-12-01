package native

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"text/template"

	"github.com/gorazana/core/console/moduletools/catalogue"
	"github.com/gorazana/core/module"
	"github.com/gorazana/core/target"
)

func TestDescriptorDeclaresTargetWithoutPreparingOrSelectingIt(t *testing.T) {
	root := isolateSettings(t)
	first, second := Module(), Module()
	if first.Name() != "native" || second.Name() != "native" || len(first.Providers()) != 0 {
		t.Fatal("descriptor is not passive")
	}
	if !(target.Options{}).IsWeb() {
		t.Fatal("zero options stopped being a web application")
	}
	if os.Getenv("APP_KEY") != "" {
		t.Fatal("descriptor initialized settings")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatal("descriptor wrote process state")
	}
	available, ok := target.Lookup("native")
	if !ok || len(available.Modes) != 4 {
		t.Fatal("native target not available")
	}
}

func TestManifestAndTemplatesAgreeAndCompileAsGoSource(t *testing.T) {
	data, err := os.ReadFile("module.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest catalogue.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Validate(); err != nil {
		t.Fatal(err)
	}
	metadata := Module().(module.MetadataProvider).Metadata()
	if metadata.Kind != "target" || metadata.Version != manifest.Version || !reflect.DeepEqual(metadata.Target, manifest.Target) {
		t.Fatal("manifest and descriptor target files drifted")
	}
	values := map[string]string{"AppModule": "example.test/team/example", "AppName": "example", "AppID": "example.test.team.example"}
	for _, file := range manifest.Target.Files {
		source, err := os.ReadFile(file.Source)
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
		if filepath.Ext(file.Destination) == ".go" {
			if _, err := parser.ParseFile(token.NewFileSet(), file.Destination, source, parser.AllErrors); err != nil {
				t.Fatal(err)
			}
			expectedTag := "//go:build native"
			if file.Destination == "cmd/native/main_android.go" {
				expectedTag = "//go:build native && android"
			}
			if file.Destination == "cmd/native/main_ios.go" {
				expectedTag = "//go:build native && ios"
			}
			if file.Destination == "cmd/native-assets/main.go" {
				expectedTag = "//go:build !native"
			}
			firstLine, _, _ := strings.Cut(string(source), "\n")
			if strings.TrimSuffix(firstLine, "\r") != expectedTag {
				t.Fatalf("untagged native app source %s", file.Destination)
			}
		}
	}
}
