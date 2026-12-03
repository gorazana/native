package syncproof

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/gorazana/core/module/manifest"
)

const entityManifest = `{"schema":2,"key":"notes","package":"example.test/notes","version":"0.1.0","core":"^0.8.0","title":"Notes","summary":"Synthetic notes fixture"}`
const entityDeclaration = `{"entities":[{"key":"note","idField":"id","revisionField":"revision","conflictPolicy":"manual"}]}`

func TestNotesManifestUsesCurrentIdentityContracts(t *testing.T) {
	metadata, err := manifest.Decode(bytes.NewReader(notesManifest))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"security.current_identity": true, "security.permission_checker": true}
	for _, requirement := range metadata.Requires {
		if !want[requirement.Capability] || requirement.Range != "^1" || requirement.Optional {
			t.Fatalf("notes fixture changed its required identity capability: %+v", requirement)
		}
		delete(want, requirement.Capability)
	}
	if len(want) != 0 {
		t.Fatalf("notes fixture omitted required identity capabilities: %v", want)
	}
}

func TestLoadEntityReadsNativeDeclarationAndStrictModuleManifest(t *testing.T) {
	for _, policy := range []string{"manual", "server_wins", "last_write_wins"} {
		t.Run(policy, func(t *testing.T) {
			declaration := strings.Replace(entityDeclaration, `"manual"`, `"`+policy+`"`, 1)
			entity, err := LoadEntity(strings.NewReader(entityManifest), strings.NewReader(declaration), "note")
			if err != nil || !entity.valid() || entity.policy != policy {
				t.Fatalf("declared policy was lost: %#v, %v", entity, err)
			}
		})
	}
	for name, input := range map[string]string{
		"schema one":           strings.Replace(entityManifest, `"schema":2`, `"schema":1`, 1),
		"embedded entities":    strings.TrimSuffix(entityManifest, "}") + `,"sync":` + entityDeclaration + "}",
		"duplicate module key": strings.Replace(entityManifest, `"key":"notes"`, `"key":"other","key":"notes"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadEntity(strings.NewReader(input), strings.NewReader(entityDeclaration), "note"); err == nil {
				t.Fatal("invalid core manifest accepted")
			}
		})
	}
}

func TestLoadEntityRejectsInvalidOrAmbiguousDeclarations(t *testing.T) {
	for name, input := range map[string]string{
		"null":                      "null",
		"array":                     "[]",
		"missing entities":          "{}",
		"null entities":             `{"entities":null}`,
		"unknown field":             strings.Replace(entityDeclaration, `{"entities":`, `{"other":true,"entities":`, 1),
		"case mismatch":             strings.Replace(entityDeclaration, `"entities"`, `"Entities"`, 1),
		"duplicate entities field":  strings.Replace(entityDeclaration, `{"entities":`, `{"entities":[],"entities":`, 1),
		"null entity":               `{"entities":[null]}`,
		"unknown entity field":      strings.Replace(entityDeclaration, `"idField":`, `"other":"value","idField":`, 1),
		"case mismatch in entity":   strings.Replace(entityDeclaration, `"key"`, `"Key"`, 1),
		"duplicate entity field":    strings.Replace(entityDeclaration, `"key":"note"`, `"key":"other","key":"note"`, 1),
		"missing policy":            strings.Replace(entityDeclaration, `,"conflictPolicy":"manual"`, "", 1),
		"null field":                strings.Replace(entityDeclaration, `"id"`, "null", 1),
		"invalid key":               strings.Replace(entityDeclaration, `"note"`, `"Note"`, 1),
		"key too long":              strings.Replace(entityDeclaration, `"note"`, `"`+strings.Repeat("n", 65)+`"`, 1),
		"same field":                strings.Replace(entityDeclaration, `"revision"`, `"id"`, 1),
		"path instead of field":     strings.Replace(entityDeclaration, `"id"`, `"meta.id"`, 1),
		"unknown policy":            strings.Replace(entityDeclaration, `"manual"`, `"client_wins"`, 1),
		"duplicate entity":          strings.Replace(entityDeclaration, `}]}`, `},{"key":"note","idField":"id","revisionField":"revision","conflictPolicy":"manual"}]}`, 1),
		"invalid unselected entity": strings.Replace(entityDeclaration, `}]}`, `},{"key":"other","idField":"id","revisionField":"revision","conflictPolicy":"unknown"}]}`, 1),
		"second document":           entityDeclaration + " {}",
		"trailing syntax":           entityDeclaration + " invalid",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadEntity(strings.NewReader(entityManifest), strings.NewReader(input), "note"); err == nil {
				t.Fatal("invalid native sync declaration accepted")
			}
		})
	}
}

func TestLoadEntityRequiresOptInForTheKnownAdapter(t *testing.T) {
	for name, input := range map[string]string{
		"empty declaration":    `{"entities":[]}`,
		"other entity":         strings.Replace(entityDeclaration, `"note"`, `"other"`, 1),
		"other id field":       strings.Replace(entityDeclaration, `"id"`, `"other_id"`, 1),
		"other revision field": strings.Replace(entityDeclaration, `"revision"`, `"other_revision"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadEntity(strings.NewReader(entityManifest), strings.NewReader(input), "note"); !errors.Is(err, ErrNotOptedIn) {
				t.Fatalf("missing adapter opt-in: %v", err)
			}
		})
	}
	if _, err := LoadEntity(strings.NewReader(entityManifest), nil, "note"); !errors.Is(err, ErrNotOptedIn) {
		t.Fatalf("missing sync file accepted: %v", err)
	}
	otherModule := strings.Replace(entityManifest, `"key":"notes"`, `"key":"other"`, 1)
	if _, err := LoadEntity(strings.NewReader(otherModule), strings.NewReader(entityDeclaration), "note"); !errors.Is(err, ErrNotOptedIn) {
		t.Fatalf("foreign module accepted: %v", err)
	}
}
