// Package native provides settings, process preparation and the in-process
// HTTP adapter. Module supplies static target metadata; importing this package
// does not select a target, change paths, initialize settings or import a
// desktop runtime.
package native

import (
	_ "embed"

	"github.com/gorazana/core/module"
)

//go:embed module.json
var packageManifest []byte

func Module() module.Module {
	return module.New(packageManifest)
}
