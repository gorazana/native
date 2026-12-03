package syncproof

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
)

// Entity opt-in is native-owned proof data, separate from the core manifest.
type syncEntity struct {
	Key            string `json:"key"`
	IDField        string `json:"idField"`
	RevisionField  string `json:"revisionField"`
	ConflictPolicy string `json:"conflictPolicy"`
}

var syncEntityKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var syncFieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func readSyncDeclaration(reader io.Reader) ([]syncEntity, error) {
	input, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read sync declaration: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode sync declaration: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, fmt.Errorf("sync declaration must contain one JSON document")
	}
	fields, err := syncObject(raw, "entities")
	if err != nil {
		return nil, err
	}
	var declarations []json.RawMessage
	if err := json.Unmarshal(fields["entities"], &declarations); err != nil || declarations == nil {
		return nil, fmt.Errorf("sync.entities must be an array")
	}
	entities := make([]syncEntity, 0, len(declarations))
	seen := make(map[string]bool, len(declarations))
	for _, declaration := range declarations {
		if _, err := syncObject(declaration, "key", "idField", "revisionField", "conflictPolicy"); err != nil {
			return nil, err
		}
		var entity syncEntity
		if err := json.Unmarshal(declaration, &entity); err != nil {
			return nil, fmt.Errorf("decode sync entity: %w", err)
		}
		if !syncEntityKey.MatchString(entity.Key) || seen[entity.Key] {
			return nil, fmt.Errorf("sync has an invalid or repeated entity %q", entity.Key)
		}
		seen[entity.Key] = true
		if !syncFieldName.MatchString(entity.IDField) || !syncFieldName.MatchString(entity.RevisionField) || entity.IDField == entity.RevisionField {
			return nil, fmt.Errorf("sync entity %s requires distinct ID and revision field names", entity.Key)
		}
		switch entity.ConflictPolicy {
		case "server_wins", "last_write_wins", "manual":
		default:
			return nil, fmt.Errorf("sync entity %s has unsupported conflict policy %q", entity.Key, entity.ConflictPolicy)
		}
		entities = append(entities, entity)
	}
	return entities, nil
}

// Keep the exact, required fields and reject duplicate or case-insensitive
// aliases before ordinary JSON decoding can silently overwrite an opt-in.
func syncObject(raw []byte, names ...string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, fmt.Errorf("sync declaration requires an object")
	}
	fields := make(map[string]json.RawMessage, len(names))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("decode sync field: %w", err)
		}
		name, ok := token.(string)
		if !ok || !slices.Contains(names, name) {
			return nil, fmt.Errorf("sync has an unknown field %q", name)
		}
		if _, present := fields[name]; present {
			return nil, fmt.Errorf("sync repeats field %q", name)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("decode sync field %s: %w", name, err)
		}
		fields[name] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("decode sync object: %w", err)
	}
	for _, name := range names {
		if _, present := fields[name]; !present {
			return nil, fmt.Errorf("sync field %s is required", name)
		}
	}
	return fields, nil
}
