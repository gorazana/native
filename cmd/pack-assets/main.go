// pack-assets prepares an embed tree. Generated apps use cmd/native-assets so
// their exact active descriptors, rather than directory discovery, select icons.
package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/gorazana/native"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

func main() {
	public := flag.String("public", "public", "built public directory")
	resources := flag.String("resources", "core/resources", "application resources")
	output := flag.String("out", "internal/nativeassets/data", "generated embed tree")
	root := flag.String("root", ".", "application root")
	active := flag.String("active", "", "comma-separated exact active descriptor names")
	sources := packageSources{}
	flag.Var(sources, "source", "recognized package source owner=path (repeatable)")
	flag.Parse()
	var names []string
	if *active != "" {
		names = strings.Split(*active, ",")
	}
	if err := native.PackAssets(*public, *resources, *output, *root, names, sources); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func pack(public, resources, output string) error {
	return native.PackAssets(public, resources, output, ".", nil, nil)
}

// packageSources is explicit composition input, never directory discovery.
type packageSources map[string]string

var sourceOwner = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

func (sources packageSources) Set(value string) error {
	owner, directory, ok := strings.Cut(value, "=")
	if !ok || !sourceOwner.MatchString(owner) {
		return errors.New("package source requires a valid owner=path")
	}
	if _, exists := sources[owner]; exists {
		return fmt.Errorf("duplicate package source owner %q", owner)
	}
	if directory == "" || strings.TrimSpace(directory) != directory || strings.ContainsRune(directory, 0) || filepath.Clean(directory) == "." || filepath.ToSlash(filepath.Clean(directory)) != filepath.ToSlash(directory) {
		return errors.New("package source requires a nonempty clean directory path")
	}
	sources[owner] = filepath.Clean(directory)
	return nil
}

func (sources packageSources) String() string {
	values := make([]string, 0, len(sources))
	for owner, directory := range sources {
		values = append(values, owner+"="+directory)
	}
	sort.Strings(values)
	return strings.Join(values, ",")
}
