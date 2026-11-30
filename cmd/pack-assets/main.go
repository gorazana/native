// pack-assets prepares an embed tree. Generated apps use cmd/native-assets so
// their exact active descriptors, rather than directory discovery, select icons.
package main

import (
	"flag"
	"fmt"
	"github.com/gorazana/native"
	"os"
	"strings"
)

func main() {
	public := flag.String("public", "public", "built public directory")
	resources := flag.String("resources", "core/resources", "application resources")
	output := flag.String("out", "internal/nativeassets/data", "generated embed tree")
	root := flag.String("root", ".", "application root")
	active := flag.String("active", "", "comma-separated exact active descriptor names")
	flag.Parse()
	var names []string
	if *active != "" {
		names = strings.Split(*active, ",")
	}
	if err := native.PackAssets(*public, *resources, *output, *root, names); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func pack(public, resources, output string) error {
	return native.PackAssets(public, resources, output, ".", nil)
}
