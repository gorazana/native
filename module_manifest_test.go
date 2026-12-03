package native

import (
	"os"
	"reflect"
	"testing"

	"github.com/gorazana/core/module/manifest"
)

func TestNativeManifestModesAndCapabilities(t *testing.T) {
	f, err := os.Open("module.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := manifest.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if m.Key != "native" || m.Kind != "target" || m.Target == nil {
		t.Fatal("native manifest does not declare a target")
	}
	want := map[string][]string{
		"local":     {"store.local", "app.embedded", "background", "device"},
		"client":    {"device"},
		"remote-db": {"store.remote", "app.embedded", "background", "device"},
		"synced":    {"store.local", "app.embedded", "background", "sync", "device"},
	}
	got := make(map[string][]string, len(m.Target.Modes))
	for _, mode := range m.Target.Modes {
		got[mode.Name] = mode.Capabilities
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("native mode capabilities = %v, want %v", got, want)
	}
}
