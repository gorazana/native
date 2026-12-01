// Package native provides settings, process preparation and the in-process
// HTTP adapter. Importing it declares an available target; it does not select
// that target, change paths, initialize settings or import a desktop runtime.
package native

import (
	"bytes"
	_ "embed"
	"github.com/gorazana/core/module"
	"github.com/gorazana/core/target"
)

func init() {
	if err := target.Register(target.Definition{Name: "native", Modes: []target.Mode{target.Local, target.Client, target.RemoteDB, target.Synced}}); err != nil {
		panic(err)
	}
}

//go:embed module.json
var packageManifest []byte

type packageDescriptor struct{ module.Definition }

func (packageDescriptor) PackageManifestData() []byte { return bytes.Clone(packageManifest) }

func Module() module.Module {
	definition := module.Definition{Key: "native", Catalogue: module.CatalogueMetadata{
		Area: "platform", Kind: "target", Version: "0.2.0", Starter: ">=0.4.0", DefaultGroup: "platform",
		Summary: "Run the same application through a configured native desktop entry point.", Vocabulary: "neutral",
		Target: targetFiles(),
		Env: []module.EnvironmentVariable{
			{Name: "NATIVE_SETTINGS"}, {Name: "NATIVE_MODE", Default: []byte(`"local"`)}, {Name: "NATIVE_REMOTE_URL"},
		}, UI: map[string][]string{"react": {}},
	}}
	return packageDescriptor{definition}
}
